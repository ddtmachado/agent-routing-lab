package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	a2agrpc "github.com/a2aproject/a2a-go/v2/a2agrpc/v1"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/demo"
	"github.com/ddtmachado/agent-routing-lab/internal/orchestrator"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
	"github.com/ddtmachado/agent-routing-lab/internal/routing/mock"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/adk"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/maf"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow/purego"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type fixture struct {
	c                    config.Config
	registry             *delegation.Registry
	jsonCalls, grpcCalls atomic.Int32
	ambiguous            atomic.Bool
	block                atomic.Bool
	cancelObserved       chan struct{}
}

func newService(c config.Config, classifier routing.Classifier, registry *delegation.Registry) *orchestrator.Service {
	steps := workflow.Steps{Classifier: classifier, Policy: routing.NewPolicy(c), Dispatcher: registry, Timeout: c.Routing.Timeout, Runtime: c.Orchestration.Runtime}

	switch c.Orchestration.Runtime {
	case "adk":
		return orchestrator.New(c, adk.Runner{Steps: steps})
	case "maf":
		return orchestrator.New(c, maf.Runner{Steps: steps})
	default:
		return orchestrator.New(c, purego.Runner{Steps: steps})
	}
}

func setup(t *testing.T) *fixture {
	t.Helper()

	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	f := &fixture{c: c, cancelObserved: make(chan struct{})}
	for i := range f.c.Agents {
		ac := &f.c.Agents[i]

		h, err := demo.Handler(ac.ID)
		if err != nil {
			t.Fatal(err)
		}

		hs := httptest.NewUnstartedServer(nil)
		jsonURL := "http://" + hs.Listener.Addr().String() + "/invoke"
		grpcURL := ""

		if ac.ID == "go" {
			l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}

			grpcURL = "grpc://" + l.Addr().String()
			gs := grpc.NewServer(grpc.UnaryInterceptor(func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
				if strings.HasSuffix(info.FullMethod, "/SendMessage") {
					f.grpcCalls.Add(1)

					if f.block.Load() {
						<-ctx.Done()
						close(f.cancelObserved)

						return nil, status.FromContextError(ctx.Err()).Err()
					}

					out, err := next(ctx, req)

					if f.ambiguous.Load() {
						return nil, status.Error(codes.Unavailable, "reply lost after dispatch")
					}

					return out, err
				}

				return next(ctx, req)
			}))

			a2agrpc.NewHandler(h).RegisterWith(gs)
			go func() {
				if err := gs.Serve(l); err != nil {
					t.Error(err)
				}
			}()

			t.Cleanup(gs.Stop)
		}

		mux := demo.Mux(h, demo.Card(ac.ID, jsonURL, grpcURL))
		role := ac.ID
		hs.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if role == "go" && r.Method == "POST" {
				f.jsonCalls.Add(1)
			}

			mux.ServeHTTP(w, r)
		})
		hs.Start()
		t.Cleanup(hs.Close)
		ac.Card = hs.URL + "/.well-known/agent-card.json"

		ac.Destinations = []string{jsonURL}
		if grpcURL != "" {
			ac.Destinations = append(ac.Destinations, grpcURL)
		}

		ac.Timeout = 3 * time.Second
	}

	f.registry, err = delegation.New(context.Background(), f.c)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if err := f.registry.Close(); err != nil {
			t.Error(err)
		}
	})

	return f
}

func TestGRPCDeadlinePropagatesWithoutReplay(t *testing.T) {
	f := setup(t)

	remote := f.registry.Agents["go"]
	if _, err := remote.Invoke(context.Background(), contract.Request{RequestID: "warm", AgentID: "go", Message: "warm connection"}); err != nil {
		t.Fatal(err)
	}

	f.block.Store(true)

	remote.Config.Timeout = 30 * time.Millisecond

	_, err := remote.Invoke(context.Background(), contract.Request{RequestID: "canceled", AgentID: "go", Message: "canceled request"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error=%v", err)
	}

	select {
	case <-f.cancelObserved:
	case <-time.After(time.Second):
		t.Fatal("server did not observe cancellation")
	}

	if f.grpcCalls.Load() != 2 || f.jsonCalls.Load() != 0 {
		t.Fatal("unexpected duplicate dispatch")
	}
}

func request(t *testing.T, h http.Handler, body string) (*httptest.ResponseRecorder, orchestrator.Response) {
	t.Helper()

	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	var out orchestrator.Response
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}

	return w, out
}

func TestRuntimeRESTConformance(t *testing.T) {
	for _, runtime := range []string{"go", "adk", "maf"} {
		t.Run(runtime, func(t *testing.T) {
			t.Setenv("LAB_ORCHESTRATION_RUNTIME", runtime)

			for _, test := range []struct {
				name string
				run  func(*testing.T)
			}{
				{"roles-and-transports", endToEndThreeRolesAndOneDispatch},
				{"redacted-correlated-logs", requestLogsKeepCorrelationAndExcludeSensitiveData},
				{"ambiguous-send-no-replay", ambiguousGRPCFailureNeverReplayed},
				{"fallback-and-classifier-errors", policyNeverDispatchesOnClassifierErrorsAndFallbackNeverRecurses},
				{"input-bounds", restInputBounds},
				{"maximum-body", maximumRESTBodyLeavesRoomForA2AEncoding},
				{"socket", restOverSocket},
				{"concurrent-requests", concurrentRequestsReuseClients},
			} {
				t.Run(test.name, test.run)
			}
		})
	}
}

func endToEndThreeRolesAndOneDispatch(t *testing.T) {
	f := setup(t)
	p := routing.NewPolicy(f.c)
	s := newService(f.c, mock.Classifier{Criteria: p.Criteria}, f.registry)

	for _, tt := range []struct{ text, id, transport, reason string }{
		{"Go error handling", "go", "GRPC", ""},
		{"Explain architecture", "architecture", "JSONRPC", ""},
		{"Tell me a recipe", "general", "JSONRPC", "out_of_scope"},
		{"ambiguous Go request", "general", "JSONRPC", "low_confidence"},
	} {
		t.Run(tt.id+tt.reason, func(t *testing.T) {
			b, _ := json.Marshal(map[string]string{"message": tt.text})

			w, out := request(t, s.Handler(), string(b))
			if w.Code != 200 || out.AgentID != tt.id || out.Transport != tt.transport || out.Routing.FallbackReason != tt.reason || !strings.Contains(out.Answer, "Curated") || out.RequestID == "" || out.Routing.Backend != "mock" {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
		})
	}

	if f.grpcCalls.Load() != 1 || f.jsonCalls.Load() != 0 {
		t.Fatalf("dual binding calls: grpc=%d json=%d", f.grpcCalls.Load(), f.jsonCalls.Load())
	}
}

func requestLogsKeepCorrelationAndExcludeSensitiveData(t *testing.T) {
	f := setup(t)

	p := routing.NewPolicy(f.c)
	for _, tt := range []struct {
		name       string
		classifier routing.Classifier
		status     int
		code       string
	}{
		{"success", mock.Classifier{Criteria: p.Criteria}, http.StatusOK, ""},
		{"failure", classifierFunc(func(context.Context, string) (routing.Decision, error) {
			return routing.Decision{}, fmt.Errorf("%w: DO_NOT_LOG upstream body", routing.ErrClassifierContract)
		}), http.StatusBadGateway, "classifier_contract"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var output bytes.Buffer

			previous := log.Logger
			log.Logger = zerolog.New(zerolog.SyncWriter(&output)).With().Timestamp().Logger()

			t.Cleanup(func() { log.Logger = previous })

			s := newService(f.c, tt.classifier, f.registry)

			w, _ := request(t, s.Handler(), `{"message":"Go DO_NOT_LOG user body"}`)
			if w.Code != tt.status {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}

			if strings.Contains(output.String(), "DO_NOT_LOG") {
				t.Fatal("sensitive content appeared in logs")
			}

			if strings.Contains(w.Body.String(), "DO_NOT_LOG") {
				t.Fatal("sensitive content appeared in response")
			}

			events := make(map[string]bool)

			decoder := json.NewDecoder(&output)
			for decoder.More() {
				var event struct {
					Level      string `json:"level"`
					Time       string `json:"time"`
					Message    string `json:"message"`
					RequestID  string `json:"request_id"`
					DurationMS *int64 `json:"duration_ms"`
					Phase      string `json:"phase"`
					AgentID    string `json:"agent_id"`
					Transport  string `json:"transport"`
					Code       string `json:"code"`
				}
				if err := decoder.Decode(&event); err != nil {
					t.Fatal(err)
				}

				if event.RequestID == "" || event.RequestID != w.Header().Get("X-Request-ID") || event.Time == "" {
					t.Fatalf("missing timestamp or request correlation: %+v", event)
				}

				if event.Message == "request failed" {
					if event.Level != "warn" || event.Code != tt.code {
						t.Fatalf("unexpected error log: %+v", event)
					}
				} else if event.Level != "info" || event.DurationMS == nil || *event.DurationMS < 0 {
					t.Fatalf("missing phase/request duration: %+v", event)
				}

				if event.Phase == "delegation" && (event.AgentID != "go" || event.Transport != "GRPC") {
					t.Fatalf("missing delegation metadata: %+v", event)
				}

				events[event.Message+":"+event.Phase] = true
			}

			if !events["request finished:"] || !events["phase finished:decision"] {
				t.Fatal("missing request or decision log")
			}

			if tt.code == "" && !events["phase finished:delegation"] {
				t.Fatal("missing delegation log")
			}

			if tt.code != "" && !events["request failed:"] {
				t.Fatal("missing safe failure log")
			}
		})
	}
}

func ambiguousGRPCFailureNeverReplayed(t *testing.T) {
	f := setup(t)
	f.ambiguous.Store(true)
	p := routing.NewPolicy(f.c)
	s := newService(f.c, mock.Classifier{Criteria: p.Criteria}, f.registry)

	w, _ := request(t, s.Handler(), `{"message":"Go errors"}`)
	if w.Code != 502 || !strings.Contains(w.Body.String(), "agent_execution") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}

	if f.grpcCalls.Load() != 1 || f.jsonCalls.Load() != 0 {
		t.Fatalf("ambiguous failure replayed: grpc=%d json=%d", f.grpcCalls.Load(), f.jsonCalls.Load())
	}
}

type classifierFunc func(context.Context, string) (routing.Decision, error)

func (fn classifierFunc) Classify(ctx context.Context, s string) (routing.Decision, error) {
	return fn(ctx, s)
}

type countingClient struct {
	calls atomic.Int32
	fail  bool
}

func (c *countingClient) SendMessage(_ context.Context, input *a2a.SendMessageRequest) (a2a.SendMessageResult, error) { //nolint:ireturn // Implements the official A2A method signature.
	c.calls.Add(1)

	if c.fail {
		return nil, errors.New("upstream failure")
	}

	request, binding, err := contract.DecodeRequest(input.Message.Parts, "general")
	if err != nil {
		return nil, err
	}

	part, err := contract.EncodeResponse(contract.Response{RequestID: request.RequestID, AgentID: request.AgentID, Message: "fallback"}, binding)
	if err != nil {
		return nil, err
	}

	return a2a.NewMessage(a2a.MessageRoleAgent, part), nil
}
func (c *countingClient) GetTask(context.Context, *a2a.GetTaskRequest) (*a2a.Task, error) {
	return nil, errors.New("unexpected poll")
}
func (c *countingClient) CancelTask(context.Context, *a2a.CancelTaskRequest) (*a2a.Task, error) {
	return nil, errors.New("unexpected cancel")
}

func policyNeverDispatchesOnClassifierErrorsAndFallbackNeverRecurses(t *testing.T) {
	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	p := routing.NewPolicy(c)

	d, err := (mock.Classifier{Criteria: p.Criteria}).Classify(context.Background(), "unrelated")
	if err != nil {
		t.Fatal(err)
	}

	low, err := (mock.Classifier{Criteria: p.Criteria}).Classify(context.Background(), "ambiguous")
	if err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name          string
		decision      routing.Decision
		err           error
		fail          bool
		calls, status int
	}{
		{"out of scope", d, nil, false, 1, 200},
		{"low confidence", low, nil, false, 1, 200},
		{"fallback failure", d, nil, true, 1, 502},
		{"malformed", routing.Decision{Label: "invented"}, nil, false, 0, 502},
		{"infrastructure", routing.Decision{}, fmt.Errorf("%w: secret body", routing.ErrClassifierUnavailable), false, 0, 502},
		{"deadline", routing.Decision{}, context.DeadlineExceeded, false, 0, 504},
	} {
		t.Run(tt.name, func(t *testing.T) {
			client := &countingClient{fail: tt.fail}
			reg := &delegation.Registry{Agents: map[string]*delegation.Remote{"general": {Client: client, Config: c.Agents[2], Transport: "JSONRPC"}}}
			s := newService(c, classifierFunc(func(context.Context, string) (routing.Decision, error) { return tt.decision, tt.err }), reg)

			w, _ := request(t, s.Handler(), `{"message":"test"}`)
			if w.Code != tt.status || int(client.calls.Load()) != tt.calls || strings.Contains(w.Body.String(), "secret") {
				t.Fatalf("status=%d calls=%d body=%s", w.Code, client.calls.Load(), w.Body.String())
			}
		})
	}
}

func restInputBounds(t *testing.T) {
	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	s := newService(c, classifierFunc(func(context.Context, string) (routing.Decision, error) {
		t.Fatal("invalid input reached inference")
		return routing.Decision{}, nil
	}), nil)
	for _, body := range []string{`{}`, `{"message":""}`, `{"message":" "}`, `{"message":4}`, `{"message":"x","url":"http://evil"}`, `{"message":"x"} {}`, `{`, string([]byte{0xff})} {
		w, _ := request(t, s.Handler(), body)
		if w.Code != 400 {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	}

	w, _ := request(t, s.Handler(), `{"message":"`+strings.Repeat("x", int(c.Server.MaxBody))+`"}`)
	if w.Code != 413 {
		t.Fatalf("status=%d", w.Code)
	}
}

func maximumRESTBodyLeavesRoomForA2AEncoding(t *testing.T) {
	f := setup(t)
	f.c.Server.MaxBody = 65536
	p := routing.NewPolicy(f.c)
	s := newService(f.c, mock.Classifier{Criteria: p.Criteria}, f.registry)

	for _, prefix := range []string{"Go errors ", "Explain architecture "} {
		body := `{"message":"` + prefix + strings.Repeat("<", 65536-len(prefix)-14) + `"}`
		if len(body) != 65536 {
			t.Fatalf("fixture bytes=%d", len(body))
		}

		w, _ := request(t, s.Handler(), body)
		if w.Code != 200 {
			t.Fatalf("maximum body rejected: %d %s", w.Code, w.Body.String())
		}
	}
}

func BenchmarkBothTransports(b *testing.B) {
	h, err := demo.Handler("go")
	if err != nil {
		b.Fatal(err)
	}

	l, err := (&net.ListenConfig{}).Listen(b.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		b.Fatal(err)
	}

	gs := grpc.NewServer()

	a2agrpc.NewHandler(h).RegisterWith(gs)
	go func() {
		if err := gs.Serve(l); err != nil {
			b.Error(err)
		}
	}()

	defer gs.Stop()

	hs := httptest.NewUnstartedServer(nil)
	jsonURL := "http://" + hs.Listener.Addr().String() + "/invoke"
	grpcURL := "grpc://" + l.Addr().String()
	hs.Config.Handler = demo.Mux(h, demo.Card("go", jsonURL, grpcURL))

	hs.Start()
	defer hs.Close()

	for _, binding := range []string{"GRPC", "JSONRPC"} {
		b.Run(binding, func(b *testing.B) {
			cardServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				card := demo.Card("go", jsonURL, grpcURL)
				if binding == "JSONRPC" {
					card.SupportedInterfaces = card.SupportedInterfaces[:1]
				}

				if err := json.NewEncoder(w).Encode(card); err != nil {
					b.Error(err)
				}
			}))
			defer cardServer.Close()

			ac := config.Agent{ID: "go", Card: cardServer.URL, Destinations: []string{jsonURL, grpcURL}, Timeout: time.Second, PollInterval: time.Millisecond, MaxPolls: 100}

			reg, err := delegation.New(context.Background(), config.Config{Development: true, Agents: []config.Agent{ac}})
			if err != nil {
				b.Fatal(err)
			}

			defer func() {
				if err := reg.Close(); err != nil {
					b.Error(err)
				}
			}()

			b.ResetTimer()

			for i := 0; i < b.N; i++ {
				if _, err := reg.Agents["go"].Invoke(context.Background(), contract.Request{RequestID: "benchmark", AgentID: "go", Message: "identical Go work"}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func restOverSocket(t *testing.T) {
	f := setup(t)
	p := routing.NewPolicy(f.c)

	hs := httptest.NewServer(newService(f.c, mock.Classifier{Criteria: p.Criteria}, f.registry).Handler())
	defer hs.Close()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+"/v1/messages", bytes.NewBufferString(`{"message":"What is A2A?"}`))
	if err != nil {
		t.Fatal(err)
	}

	req.Header.Set("Content-Type", "application/json")

	res, err := hs.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}

	defer func() {
		if err := res.Body.Close(); err != nil {
			t.Error(err)
		}
	}()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}

	if res.StatusCode != 200 || !bytes.Contains(body, []byte(`"agent_id":"architecture"`)) {
		t.Fatalf("%d %s", res.StatusCode, body)
	}
}

func concurrentRequestsReuseClients(t *testing.T) {
	f := setup(t)
	p := routing.NewPolicy(f.c)

	hs := httptest.NewServer(newService(f.c, mock.Classifier{Criteria: p.Criteria}, f.registry).Handler())
	defer hs.Close()

	errs := make(chan error, 12)

	var wg sync.WaitGroup

	for i := range 12 {
		text, want, binding := "Go errors", "go", "GRPC"
		if i%2 != 0 {
			text, want, binding = "Explain architecture", "architecture", "JSONRPC"
		}

		wg.Go(func() {
			body, _ := json.Marshal(map[string]string{"message": text})

			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, hs.URL+"/v1/messages", bytes.NewReader(body))
			if err != nil {
				errs <- err
				return
			}

			req.Header.Set("Content-Type", "application/json")

			res, err := hs.Client().Do(req)
			if err != nil {
				errs <- err
				return
			}

			defer func() {
				if err := res.Body.Close(); err != nil {
					t.Error(err)
				}
			}()

			var out orchestrator.Response
			if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
				errs <- err
				return
			}

			if res.StatusCode != 200 || out.AgentID != want || out.Transport != binding || out.Answer == "" {
				errs <- errors.New("concurrent request did not reach its selected agent/binding")
			}
		})
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Error(err)
	}

	if f.grpcCalls.Load() != 6 || f.jsonCalls.Load() != 0 {
		t.Fatalf("dispatches: grpc=%d json=%d", f.grpcCalls.Load(), f.jsonCalls.Load())
	}
}
