package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/orchestrator"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
	"github.com/ddtmachado/agent-routing-lab/internal/routing/azure"
	"github.com/ddtmachado/agent-routing-lab/internal/routing/mock"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/adk"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/maf"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/purego"
	"github.com/rs/zerolog"
)

type classifierFunc func(context.Context, string) (routing.Decision, error)

func (f classifierFunc) Classify(ctx context.Context, text string) (routing.Decision, error) {
	return f(ctx, text)
}

type dispatchFunc func(context.Context, contract.Request) (contract.Response, string, error)

func (f dispatchFunc) Dispatch(ctx context.Context, req contract.Request) (contract.Response, string, error) {
	return f(ctx, req)
}

func runners(steps workflow.Steps) []struct {
	name   string
	runner orchestrator.Runner
} {
	return []struct {
		name   string
		runner orchestrator.Runner
	}{
		{"go", purego.Runner{Steps: steps}},
		{"adk", adk.Runner{Steps: steps}},
		{"maf", maf.Runner{Steps: steps}},
	}
}

func configuration(t testing.TB) config.Config {
	t.Helper()

	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func echo(_ context.Context, req contract.Request) (contract.Response, string, error) {
	return contract.Response(req), "JSONRPC", nil
}

func TestRunnerConformance(t *testing.T) {
	c := configuration(t)
	p := routing.NewPolicy(c)
	req := workflow.Request{RequestID: "correlation", Message: "Go errors"}

	for _, tt := range []struct {
		name                 string
		text                 string
		classifierError      error
		dispatchError        error
		malformed, empty     bool
		mismatch, preCancel  bool
		cancelAfterDecision  bool
		cancelAfterDispatch  bool
		waitForTimeout       bool
		missingTarget        bool
		wantErr              error
		wantClass, wantSends int
		wantAgent, reason    string
	}{
		{name: "success", text: "Go errors", wantClass: 1, wantSends: 1, wantAgent: "go"},
		{name: "abstain", text: "unrelated", wantClass: 1, wantSends: 1, wantAgent: "general", reason: "out_of_scope"},
		{name: "low confidence", text: "ambiguous", wantClass: 1, wantSends: 1, wantAgent: "general", reason: "low_confidence"},
		{name: "invalid decision", malformed: true, wantClass: 1, wantErr: routing.ErrClassifierContract},
		{name: "classifier auth", classifierError: routing.ErrClassifierAuth, wantClass: 1, wantErr: routing.ErrClassifierAuth},
		{name: "classifier unavailable", classifierError: routing.ErrClassifierUnavailable, wantClass: 1, wantErr: routing.ErrClassifierUnavailable},
		{name: "classifier timeout", waitForTimeout: true, wantClass: 1, wantErr: context.DeadlineExceeded},
		{name: "pre canceled", preCancel: true, wantErr: context.Canceled},
		{name: "canceled after decision", cancelAfterDecision: true, wantClass: 1, wantErr: context.Canceled},
		{name: "canceled after dispatch", cancelAfterDispatch: true, wantClass: 1, wantSends: 1, wantErr: context.Canceled},
		{name: "missing target", missingTarget: true, wantClass: 1, wantErr: routing.ErrClassifierContract},
		{name: "specialist failed", dispatchError: delegation.ErrAgentFailed, wantClass: 1, wantSends: 1, wantErr: delegation.ErrAgentFailed},
		{name: "ambiguous send", dispatchError: delegation.ErrAgentExecution, wantClass: 1, wantSends: 1, wantErr: delegation.ErrAgentExecution},
		{name: "fallback failed", text: "unrelated", dispatchError: delegation.ErrAgentFailed, wantClass: 1, wantSends: 1, wantErr: delegation.ErrAgentFailed},
		{name: "empty answer", empty: true, wantClass: 1, wantSends: 1, wantErr: delegation.ErrAgentContract},
		{name: "wrong correlation", mismatch: true, wantClass: 1, wantSends: 1, wantErr: delegation.ErrAgentContract},
	} {
		for _, name := range []string{"go", "adk", "maf"} {
			t.Run(name+"/"+tt.name, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				if tt.preCancel {
					cancel()
				}

				classifications, sends := 0, 0
				classifier := classifierFunc(func(ctx context.Context, _ string) (routing.Decision, error) {
					classifications++

					if tt.cancelAfterDecision {
						cancel()
					}

					if tt.waitForTimeout {
						<-ctx.Done()
						return routing.Decision{}, ctx.Err()
					}

					if tt.malformed {
						return routing.Decision{Label: "invented"}, nil
					}

					if tt.classifierError != nil {
						return routing.Decision{}, fmt.Errorf("private classifier cause: %w", tt.classifierError)
					}

					text := tt.text
					if text == "" {
						text = req.Message
					}

					// Cancellation is checked by the shared steps even for a classifier
					// that returns a valid decision after its caller cancels.
					return (mock.Classifier{Criteria: p.Criteria}).Classify(t.Context(), text)
				})
				dispatcher := dispatchFunc(func(ctx context.Context, request contract.Request) (contract.Response, string, error) {
					sends++

					if tt.cancelAfterDispatch {
						cancel()
					}

					if tt.dispatchError != nil {
						return contract.Response{}, "GRPC", fmt.Errorf("private dispatch cause: %w", tt.dispatchError)
					}

					out, transport, err := echo(ctx, request)
					if tt.empty {
						out.Message = ""
					}

					if tt.mismatch {
						out.RequestID = "another-request"
					}

					return out, transport, err
				})

				steps := workflow.Steps{Classifier: classifier, Policy: p, Dispatcher: dispatcher, Timeout: 20 * time.Millisecond}
				if tt.missingTarget {
					steps.Dispatcher = &delegation.Registry{}
				}

				for _, runtime := range runners(steps) {
					if runtime.name != name {
						continue
					}

					out, err := runtime.runner.Run(ctx, req)
					if !errors.Is(err, tt.wantErr) {
						t.Fatalf("error=%v want %v", err, tt.wantErr)
					}

					if err == nil && (out.RequestID != req.RequestID || out.Answer != req.Message || out.AgentID != tt.wantAgent || out.Transport != "JSONRPC" || out.Routing.Backend != "mock" || out.Routing.FallbackReason != tt.reason || out.Routing.Model != "deterministic-keywords-v1") {
						t.Fatalf("result=%+v", out)
					}
				}

				if classifications != tt.wantClass || sends != tt.wantSends {
					t.Fatalf("classifications=%d sends=%d want %d/%d", classifications, sends, tt.wantClass, tt.wantSends)
				}
			})
		}
	}
}

func TestConcurrentRunnerIsolation(t *testing.T) {
	p := routing.NewPolicy(configuration(t))
	steps := workflow.Steps{Classifier: mock.Classifier{Criteria: p.Criteria}, Policy: p, Dispatcher: dispatchFunc(echo), Timeout: time.Second}

	for _, runtime := range runners(steps) {
		t.Run(runtime.name, func(t *testing.T) {
			var wg sync.WaitGroup
			for i := range 20 {
				wg.Go(func() {
					req := workflow.Request{RequestID: fmt.Sprintf("request-%d", i), Message: fmt.Sprintf("Go errors %d", i)}

					out, err := runtime.runner.Run(t.Context(), req)
					if err != nil || out.RequestID != req.RequestID || out.Answer != req.Message {
						t.Errorf("result=%+v error=%v for %+v", out, err, req)
					}
				})
			}

			wg.Wait()
		})
	}
}

type credential struct{}

func (credential) GetToken(context.Context, policy.TokenRequestOptions) (azcore.AccessToken, error) {
	return azcore.AccessToken{Token: "offline-token", ExpiresOn: time.Now().Add(time.Hour)}, nil
}

func TestAzureClassifierAcrossRuntimes(t *testing.T) {
	c := configuration(t)
	c.Routing.Backend = "azure"
	p := routing.NewPolicy(c)

	for _, name := range []string{"go", "adk", "maf"} {
		t.Run(name, func(t *testing.T) {
			calls := 0

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++

				if _, err := w.Write([]byte(`{"model":"offline-decision","answers":{"route":{"type":"choice","choice":"go","probabilities":{"go":1,"architecture":0,"general":0,"out_of_scope":0}}}}`)); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()

			classifier := &azure.Classifier{Endpoint: server.URL, Deployment: "test", Criteria: p.Criteria, Credential: credential{}, Client: server.Client()}

			steps := workflow.Steps{Classifier: classifier, Policy: p, Dispatcher: dispatchFunc(echo), Timeout: time.Second}
			for _, runtime := range runners(steps) {
				if runtime.name != name {
					continue
				}

				out, err := runtime.runner.Run(t.Context(), workflow.Request{RequestID: "azure-test", Message: "Go errors"})
				if err != nil || out.Routing.Backend != "azure" || out.Routing.Model != "offline-decision" {
					t.Fatalf("result=%+v error=%v", out, err)
				}
			}

			if calls != 1 {
				t.Fatalf("inference attempts=%d", calls)
			}
		})
	}
}

func BenchmarkRuntimes(b *testing.B) {
	c := configuration(b)
	p := routing.NewPolicy(c)
	steps := workflow.Steps{Classifier: mock.Classifier{Criteria: p.Criteria}, Policy: p, Dispatcher: dispatchFunc(echo), Timeout: c.Routing.Timeout}
	req := workflow.Request{RequestID: "benchmark", Message: "Go errors"}

	for _, runtime := range runners(steps) {
		b.Run(runtime.name, func(b *testing.B) {
			logger := zerolog.Nop()
			ctx := requestlog.With(b.Context(), &logger)

			b.ReportAllocs()

			for b.Loop() {
				out, err := runtime.runner.Run(ctx, req)
				if err != nil {
					b.Fatal(err)
				}

				if out.RequestID != req.RequestID || out.AgentID != "go" || out.Answer != req.Message || out.Transport != "JSONRPC" || out.Routing.Backend != "mock" || out.Routing.FallbackReason != "" {
					b.Fatalf("unexpected result: %+v", out)
				}
			}
		})
	}
}
