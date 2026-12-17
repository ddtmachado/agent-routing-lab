package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
)

func TestLoadValidationAndPrecedence(t *testing.T) {
	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	if c.Routing.Backend != "mock" || c.Server.MaxBody != 16384 {
		t.Fatalf("unexpected config: %+v", c)
	}

	t.Setenv("LAB_ROUTING_THRESHOLD", "0.8")

	c, err = config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	if c.Routing.Threshold != 0.8 {
		t.Fatal("environment did not override YAML")
	}

	tests := []struct {
		name   string
		change func(*config.Config)
	}{
		{"duplicate", func(c *config.Config) { c.Agents[1].ID = c.Agents[0].ID }},
		{"fallback", func(c *config.Config) { c.Routing.Fallback = "missing" }},
		{"prompt", func(c *config.Config) { c.Routing.Instructions = " " }},
		{"threshold", func(c *config.Config) { c.Routing.Threshold = 1.1 }},
		{"timeout", func(c *config.Config) { c.Server.Timeout = 61 * time.Second }},
		{"body bound", func(c *config.Config) { c.Server.MaxBody = 65537 }},
		{"listen port", func(c *config.Config) { c.Server.Listen = "127.0.0.1:70000" }},
		{"public plaintext", func(c *config.Config) { c.Server.Listen = "0.0.0.0:8080" }},
		{"untrusted HTTP", func(c *config.Config) { c.Agents[0].Card = "http://example.com/card" }},
		{"negative polls", func(c *config.Config) { c.Agents[0].MaxPolls = -1 }},
		{"mock roles", func(c *config.Config) { c.Agents[0].ID = "renamed" }},
		{"runtime", func(c *config.Config) { c.Orchestration.Runtime = "unknown" }},
		{"credential leak", func(c *config.Config) { c.Agents[0].Destinations = []string{"https://user:pass@example.com"} }},
		{"azure origin", func(c *config.Config) {
			c.Routing.Backend = "azure"
			c.Routing.Endpoint = "https://example.com/path"
			c.Routing.Deployment = "decision"
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			copy := c
			copy.Agents = append([]config.Agent(nil), c.Agents...)
			tt.change(&copy)

			if copy.Validate() == nil {
				t.Fatal("expected invalid configuration")
			}
		})
	}
}

func TestRuntimeSelection(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	prompt, err := filepath.Abs(filepath.Join("..", "..", "prompts", "router.txt"))
	if err != nil {
		t.Fatal(err)
	}

	text := strings.ReplaceAll(string(base), "../prompts/router.txt", filepath.ToSlash(prompt))
	text = strings.Replace(text, "orchestration:\n  runtime: go\n", "", 1)

	path := filepath.Join(t.TempDir(), "without-runtime.yaml")
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}

	c, err := config.Load(path)
	if err != nil || c.Orchestration.Runtime != "go" {
		t.Fatalf("omitted runtime=%q error=%v", c.Orchestration.Runtime, err)
	}

	for _, runtime := range []string{"go", "adk", "maf", "unknown"} {
		t.Run(runtime, func(t *testing.T) {
			t.Setenv("LAB_ORCHESTRATION_RUNTIME", runtime)

			c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
			if runtime == "unknown" {
				if err == nil {
					t.Fatal("invalid runtime accepted")
				}

				return
			}

			if err != nil || c.Orchestration.Runtime != runtime || c.Routing.Backend != "mock" {
				t.Fatalf("runtime=%q backend=%q error=%v", c.Orchestration.Runtime, c.Routing.Backend, err)
			}
		})
	}
}

func TestUnknownFieldsAndMissingPrompt(t *testing.T) {
	base, err := os.ReadFile(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"unknown_field: true\n" + string(base), strings.Replace(string(base), "backend: mock", "backend: mock\n  surprise: true", 1), strings.Replace(string(base), "../prompts/router.txt", "missing.txt", 1)} {
		p := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(p, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}

		if _, err := config.Load(p); err == nil {
			t.Fatal("expected startup failure")
		}
	}
}

func TestURLTrustBounds(t *testing.T) {
	for _, tt := range []struct {
		url           string
		dev, grpc, ok bool
	}{
		{"http://127.0.0.1:8081/invoke", true, false, true},
		{"http://127.0.0.1:8081/invoke", false, false, false},
		{"grpc://127.0.0.1:9081", true, true, true},
		{"grpcs://agent.example:443", false, true, true},
		{"https://agent.example/invoke", false, false, true},
		{"http://localhost:80", true, false, false},
		{"https://agent.example/invoke?target=x", true, false, false},
		{"grpc://127.0.0.1", true, true, false},
		{"https://agent.example:70000", false, false, false},
		{"file:///secret", true, false, false},
	} {
		t.Run(tt.url, func(t *testing.T) {
			if got := config.URL(tt.url, tt.dev, tt.grpc) == nil; got != tt.ok {
				t.Fatalf("valid=%v want %v", got, tt.ok)
			}
		})
	}
}
