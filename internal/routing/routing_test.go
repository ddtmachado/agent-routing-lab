package routing_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
	"github.com/ddtmachado/agent-routing-lab/internal/routing/azure"
	"github.com/ddtmachado/agent-routing-lab/internal/routing/mock"
)

func testPolicy(t *testing.T) routing.Policy {
	t.Helper()

	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	return routing.NewPolicy(c)
}

func TestPolicyContractAndFallback(t *testing.T) {
	p := testPolicy(t)

	tests := []struct {
		name, label  string
		prob         map[string]float64
		want, reason string
		bad          bool
	}{
		{"selected", "go", map[string]float64{"go": .9, "architecture": .05, "general": .025, "out_of_scope": .025}, "go", "", false},
		{"out of scope", "out_of_scope", map[string]float64{"go": .1, "architecture": .1, "general": .1, "out_of_scope": .7}, "general", "out_of_scope", false},
		{"low confidence", "go", map[string]float64{"go": .4, "architecture": .3, "general": .2, "out_of_scope": .1}, "general", "low_confidence", false},
		{"unknown", "invented", map[string]float64{"invented": 1}, "", "", true},
		{"NaN", "go", map[string]float64{"go": math.NaN(), "architecture": 0, "general": 0, "out_of_scope": 0}, "", "", true},
		{"infinity", "go", map[string]float64{"go": math.Inf(1), "architecture": 0, "general": 0, "out_of_scope": 0}, "", "", true},
		{"negative", "go", map[string]float64{"go": 1.1, "architecture": -.1, "general": 0, "out_of_scope": 0}, "", "", true},
		{"missing", "go", map[string]float64{"go": 1}, "", "", true},
		{"wrong winner", "go", map[string]float64{"go": .1, "architecture": .8, "general": .05, "out_of_scope": .05}, "", "", true},
		{"bad total", "go", map[string]float64{"go": .9, "architecture": .9, "general": .9, "out_of_scope": .9}, "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, m, err := p.Select(routing.Decision{Label: tt.label, Probabilities: tt.prob})
			if (err != nil) != tt.bad {
				t.Fatalf("error=%v", err)
			}

			if tt.bad && !errors.Is(err, routing.ErrClassifierContract) {
				t.Fatalf("expected classifier contract error: %v", err)
			}

			if id != tt.want || m.FallbackReason != tt.reason {
				t.Fatalf("id=%s reason=%s", id, m.FallbackReason)
			}
		})
	}
}

type testCredential struct{ err error }

func (c testCredential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	if c.err != nil {
		return azcore.AccessToken{}, c.err
	}

	return azcore.AccessToken{Token: "test-only", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

func TestAzureWireContract(t *testing.T) {
	p := testPolicy(t)
	for _, tt := range []struct {
		name, body string
		status     int
		wantErr    error
	}{
		{"choice", `{"model":"microsoft-decision-1.1","answers":{"route":{"type":"choice","choice":"go","confidence":0.9,"probabilities":{"go":0.9,"architecture":0.05,"general":0.025,"out_of_scope":0.025}}}}`, 200, nil},
		{"missing", `{"answers":{}}`, 200, routing.ErrClassifierContract},
		{"null score", `{"model":"test","answers":{"route":{"type":"choice","choice":"go","probabilities":{"go":1,"architecture":null,"general":0,"out_of_scope":0}}}}`, 200, routing.ErrClassifierContract},
		{"malformed", `{`, 200, routing.ErrClassifierContract},
		{"wrong type", `{"model":"test","answers":{"route":{"type":"noul"}}}`, 200, routing.ErrClassifierContract},
		{"unknown", `{"model":"test","answers":{"route":{"type":"choice","choice":"invented","probabilities":{"invented":1}}}}`, 200, routing.ErrClassifierContract},
		{"auth HTTP", `{}`, 401, routing.ErrClassifierUnavailable},
		{"upstream HTTP", `{}`, 503, routing.ErrClassifierUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0

			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++

				if r.URL.Path != "/providers/microsoft/v1/systemone" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-only" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
				}

				var body struct {
					Model, State string
					Questions    map[string]struct {
						Type, Instructions string
						Criteria           map[string]string
					}
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}

				if body.Model != "deployment" || body.State != "Go errors" || body.Questions["route"].Type != "choice" || len(body.Questions["route"].Criteria) != 4 {
					t.Error("wrong choice contract")
				}

				w.WriteHeader(tt.status)

				if _, err := w.Write([]byte(tt.body)); err != nil {
					t.Error(err)
				}
			}))
			defer s.Close()

			a := &azure.Classifier{Endpoint: s.URL, Deployment: "deployment", Instructions: "select one", Criteria: p.Criteria, Credential: testCredential{}, Client: s.Client()}

			d, err := a.Classify(context.Background(), "Go errors")
			if err == nil {
				_, _, err = p.Select(d)
			}

			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error=%v want %v", err, tt.wantErr)
			}

			if tt.name == "malformed" {
				if _, ok := errors.AsType[*json.SyntaxError](err); !ok {
					t.Fatalf("lost JSON syntax cause: %v", err)
				}
			}

			if calls != 1 {
				t.Fatalf("attempts=%d", calls)
			}
		})
	}
}

func TestAzureAuthenticationDoesNotCallInference(t *testing.T) {
	cause := errors.New("auth unavailable")
	a := &azure.Classifier{Credential: testCredential{err: cause}}
	_, err := a.Classify(context.Background(), "Go errors")

	if !errors.Is(err, routing.ErrClassifierAuth) || !errors.Is(err, cause) {
		t.Fatalf("error=%v", err)
	}
}

func TestAzureLiveOptIn(t *testing.T) {
	if os.Getenv("LAB_AZURE_SMOKE") != "1" {
		t.Skip("paid Azure smoke is explicitly opt-in")
	}

	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	c.Routing.Backend = "azure"
	c.Routing.Endpoint = os.Getenv("LAB_ROUTING_ENDPOINT")

	c.Routing.Deployment = os.Getenv("LAB_ROUTING_DEPLOYMENT")
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}

	p := routing.NewPolicy(c)

	a, err := azure.New(c, p)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	d, err := a.Classify(ctx, "Explain idiomatic Go error handling")
	if err != nil {
		t.Fatal(err)
	}

	id, _, err := p.Select(d)
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("live Decision contract accepted: agent=%s model=%s", id, d.Model)
}

func TestOfflineFixtureEvaluation(t *testing.T) {
	p := testPolicy(t)
	m := mock.Classifier{Criteria: p.Criteria}
	fixtures := []struct{ text, want string }{
		{"Go error handling", "go"}, {"Golang interfaces", "go"}, {"Explain goroutines", "go"}, {"How do channels work?", "go"},
		{"Explain architecture", "architecture"}, {"What is A2A?", "architecture"}, {"Compare gRPC and REST", "architecture"},
		{"Write a cake recipe", "general"}, {"Hello there", "general"}, {"ambiguous Go architecture question", "general"},
	}
	correct, covered := 0, 0
	start := time.Now()

	for _, f := range fixtures {
		d, err := m.Classify(context.Background(), f.text)
		if err != nil {
			t.Fatal(err)
		}

		id, meta, err := p.Select(d)
		if err != nil {
			t.Fatal(err)
		}

		if id == f.want {
			correct++
		}

		if meta.FallbackReason == "" {
			covered++
		}
	}

	t.Logf("mock fixtures=%d accuracy=%.3f coverage=%.3f total_us=%d (not model quality or a performance promise)", len(fixtures), float64(correct)/float64(len(fixtures)), float64(covered)/float64(len(fixtures)), time.Since(start).Microseconds())

	if correct != len(fixtures) {
		t.Fatalf("correct=%d/%d", correct, len(fixtures))
	}
}
