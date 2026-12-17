// Package config loads immutable, validated startup settings.
package config

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config is the complete startup contract. Files are relative to the YAML file.
type Config struct {
	Development   bool
	Server        Server
	Routing       Routing
	Orchestration Orchestration
	Agents        []Agent
}

// Orchestration selects workflow scheduling independently of classification.
type Orchestration struct {
	Runtime string
}

// Server bounds the unauthenticated learning API.
type Server struct {
	Listen      string
	Timeout     time.Duration
	MaxBody     int64  `mapstructure:"max_body"`
	MaxInFlight int    `mapstructure:"max_in_flight"`
	TLSCert     string `mapstructure:"tls_cert"`
	TLSKey      string `mapstructure:"tls_key"`
}

// Routing selects either the explicit offline mock or Azure Decision.
type Routing struct {
	Backend      string
	PromptFile   string `mapstructure:"prompt_file"`
	Instructions string `mapstructure:"-"`
	Fallback     string
	Threshold    float64
	Endpoint     string
	Deployment   string
	Timeout      time.Duration
}

// Agent is a trusted discovery source and exact destination allowlist.
type Agent struct {
	ID           string
	Description  string
	Card         string
	Destinations []string
	Timeout      time.Duration
	PollInterval time.Duration `mapstructure:"poll_interval"`
	MaxPolls     int           `mapstructure:"max_polls"`
	BearerEnv    string        `mapstructure:"bearer_env"`
}

// Load applies defaults < YAML < explicitly bound environment variables.
func Load(path string) (Config, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetDefault("development", true)
	v.SetDefault("server.listen", "127.0.0.1:8080")
	v.SetDefault("server.timeout", "15s")
	v.SetDefault("server.max_body", 16384)
	v.SetDefault("server.max_in_flight", 32)
	v.SetDefault("routing.backend", "mock")
	v.SetDefault("routing.threshold", 0.65)
	v.SetDefault("routing.timeout", "5s")
	v.SetDefault("orchestration.runtime", "go")

	for _, k := range []string{"development", "server.listen", "server.timeout", "server.max_body", "server.max_in_flight", "server.tls_cert", "server.tls_key", "orchestration.runtime", "routing.backend", "routing.prompt_file", "routing.fallback", "routing.threshold", "routing.endpoint", "routing.deployment", "routing.timeout"} {
		if err := v.BindEnv(k, "LAB_"+strings.ToUpper(strings.ReplaceAll(k, ".", "_"))); err != nil {
			return Config{}, err
		}
	}

	if err := v.ReadInConfig(); err != nil {
		return Config{}, fmt.Errorf("read configuration: %w", err)
	}

	var c Config
	if err := v.UnmarshalExact(&c); err != nil {
		return c, fmt.Errorf("decode configuration: %w", err)
	}

	if !filepath.IsAbs(c.Routing.PromptFile) {
		c.Routing.PromptFile = filepath.Join(filepath.Dir(path), c.Routing.PromptFile)
	}

	b, err := os.ReadFile(c.Routing.PromptFile)
	if err != nil {
		return c, fmt.Errorf("read routing prompt: %w", err)
	}

	c.Routing.Instructions = string(b)
	for _, p := range []*string{&c.Server.TLSCert, &c.Server.TLSKey} {
		if *p != "" && !filepath.IsAbs(*p) {
			*p = filepath.Join(filepath.Dir(path), *p)
		}
	}

	return c, c.Validate()
}

var identifier = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,47}$`)

// Validate rejects unsafe or inconsistent configuration before any dispatch.
func (c Config) Validate() error {
	if c.Orchestration.Runtime != "go" && c.Orchestration.Runtime != "adk" && c.Orchestration.Runtime != "maf" {
		return fmt.Errorf("orchestration.runtime must be go, adk or maf")
	}

	if !duration(c.Server.Timeout, time.Second, time.Minute) || c.Server.MaxBody < 128 || c.Server.MaxBody > 65536 || c.Server.MaxInFlight < 1 || c.Server.MaxInFlight > 256 {
		return fmt.Errorf("server bounds: timeout 1s..1m, max_body 128..65536, max_in_flight 1..256")
	}

	host, port, err := net.SplitHostPort(c.Server.Listen)
	if err != nil || !validPort(port) {
		return fmt.Errorf("server.listen must be host:port with port 1..65535")
	}

	if (!c.Development || !loopback(host)) && (c.Server.TLSCert == "" || c.Server.TLSKey == "") {
		return fmt.Errorf("TLS required outside explicit loopback development")
	}

	if (c.Server.TLSCert == "") != (c.Server.TLSKey == "") {
		return fmt.Errorf("both server TLS files required")
	}

	if !probability(c.Routing.Threshold) || !duration(c.Routing.Timeout, time.Millisecond, time.Minute) {
		return fmt.Errorf("invalid routing threshold or timeout")
	}

	if strings.TrimSpace(c.Routing.Instructions) == "" || len(c.Routing.Instructions) > 32768 {
		return fmt.Errorf("routing prompt must contain 1..32768 bytes")
	}

	if c.Routing.Backend != "mock" && c.Routing.Backend != "azure" {
		return fmt.Errorf("routing.backend must be mock or azure")
	}

	if c.Routing.Backend == "azure" {
		u, err := url.Parse(c.Routing.Endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return fmt.Errorf("azure endpoint must be an HTTPS resource origin")
		}

		if strings.TrimSpace(c.Routing.Deployment) == "" {
			return fmt.Errorf("azure deployment required")
		}
	}

	if len(c.Agents) < 3 || len(c.Agents) > 16 {
		return fmt.Errorf("configure 3..16 agents including fallback")
	}

	seen := map[string]bool{}
	for _, a := range c.Agents {
		if !identifier.MatchString(a.ID) || a.ID == "out_of_scope" || seen[a.ID] || strings.TrimSpace(a.Description) == "" {
			return fmt.Errorf("invalid or duplicate agent ID/description %q", a.ID)
		}

		seen[a.ID] = true
		if err := URL(a.Card, c.Development, false); err != nil {
			return fmt.Errorf("agent %s card: %w", a.ID, err)
		}

		if len(a.Destinations) == 0 || len(a.Destinations) > 8 {
			return fmt.Errorf("agent %s requires 1..8 allowed destinations", a.ID)
		}

		for _, d := range a.Destinations {
			if err := URL(d, c.Development, true); err != nil {
				return fmt.Errorf("agent %s destination: %w", a.ID, err)
			}

			if a.BearerEnv != "" && !strings.HasPrefix(d, "https://") && !strings.HasPrefix(d, "grpcs://") {
				return fmt.Errorf("agent %s credentials require TLS", a.ID)
			}
		}

		if a.BearerEnv != "" && (os.Getenv(a.BearerEnv) == "" || !strings.HasPrefix(a.Card, "https://")) {
			return fmt.Errorf("agent %s bearer_env must name a set variable and card must use TLS", a.ID)
		}

		if !duration(a.Timeout, time.Millisecond, time.Minute) || !duration(a.PollInterval, time.Millisecond, time.Second) || a.MaxPolls < 1 || a.MaxPolls > 100 {
			return fmt.Errorf("agent %s: timeout 1ms..1m, poll_interval 1ms..1s, max_polls 1..100", a.ID)
		}
	}

	if !seen[c.Routing.Fallback] {
		return fmt.Errorf("routing fallback must name a configured agent")
	}

	if c.Routing.Backend == "mock" && (!seen["go"] || !seen["architecture"]) {
		return fmt.Errorf("mock requires go and architecture agent IDs")
	}

	return nil
}

// URL validates an HTTP URL or an explicit grpc(s) destination.
func URL(raw string, development, grpc bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("invalid destination URL")
	}

	if u.Port() != "" && !validPort(u.Port()) {
		return fmt.Errorf("destination port must be 1..65535")
	}

	secure := u.Scheme == "https" || (grpc && u.Scheme == "grpcs")

	plain := u.Scheme == "http" || (grpc && u.Scheme == "grpc")
	if !secure && (!plain || !development || !loopback(u.Hostname())) {
		return fmt.Errorf("TLS required unless explicit loopback development")
	}

	if (u.Scheme == "grpc" || u.Scheme == "grpcs") && u.Path != "" {
		return fmt.Errorf("gRPC destination must not have a path")
	}

	if (u.Scheme == "grpc" || u.Scheme == "grpcs") && u.Port() == "" {
		return fmt.Errorf("gRPC destination requires a port")
	}

	return nil
}

func validPort(s string) bool                 { v, err := strconv.Atoi(s); return err == nil && v > 0 && v <= 65535 }
func loopback(host string) bool               { ip := net.ParseIP(host); return ip != nil && ip.IsLoopback() }
func duration(d, min, max time.Duration) bool { return d >= min && d <= max }
func probability(p float64) bool              { return !math.IsNaN(p) && !math.IsInf(p, 0) && p >= 0 && p <= 1 }
