package demo_test

import (
	"context"
	"iter"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	a2agrpc "github.com/a2aproject/a2a-go/v2/a2agrpc/v1"
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/demo"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestReleasedBaselineBothBindings(t *testing.T) {
	h, err := demo.Handler("go")
	if err != nil {
		t.Fatal(err)
	}

	hs := httptest.NewServer(demo.Mux(h, demo.Card("go", "unused", "")))
	defer hs.Close()

	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	gs := grpc.NewServer()

	a2agrpc.NewHandler(h).RegisterWith(gs)
	go func() {
		if err := gs.Serve(l); err != nil {
			t.Error(err)
		}
	}()

	defer gs.Stop()

	for _, binding := range []a2a.TransportProtocol{a2a.TransportProtocolGRPC, a2a.TransportProtocolJSONRPC} {
		t.Run(string(binding), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()

			card := demo.Card("go", hs.URL+"/invoke", l.Addr().String())

			c, err := a2aclient.NewFromCard(ctx, card, a2aclient.WithDefaultsDisabled(),
				a2aclient.WithJSONRPCTransport(hs.Client()),
				a2agrpc.WithGRPCTransport(grpc.WithTransportCredentials(insecure.NewCredentials()), grpc.WithDisableRetry()),
				a2aclient.WithConfig(a2aclient.Config{PreferredTransports: []a2a.TransportProtocol{binding}}))
			if err != nil {
				t.Fatal(err)
			}

			defer func() {
				if err := c.Destroy(); err != nil {
					t.Error(err)
				}
			}()

			calls := 0
			request := contract.Request{RequestID: "baseline", AgentID: "go", Message: "Go errors"}

			part, err := contract.EncodeRequest(request, binding)
			if err != nil {
				t.Fatal(err)
			}

			a, err := agent.New(agent.Config{Name: "explicit_router", Run: func(ic agent.InvocationContext) iter.Seq2[*session.Event, error] {
				return func(yield func(*session.Event, error) bool) {
					calls++

					res, err := c.SendMessage(ic, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, part)})
					if err != nil {
						yield(nil, err)
						return
					}

					task, ok := res.(*a2a.Task)
					if !ok || task.Status.State != a2a.TaskStateCompleted || len(task.Artifacts) == 0 {
						t.Errorf("unexpected result: %+v", res)
						return
					}

					response, err := contract.DecodeResponse(task.Artifacts[0].Parts, request, binding)
					if err != nil || response.Message == "" {
						t.Errorf("invalid application response: %+v, %v", response, err)
					}
				}
			}})
			if err != nil {
				t.Fatal(err)
			}

			r, err := runner.New(runner.Config{AppName: "spike", Agent: a, SessionService: session.InMemoryService(), AutoCreateSession: true})
			if err != nil {
				t.Fatal(err)
			}

			for _, err := range r.Run(ctx, "test", "test", genai.NewContentFromText("Go errors", genai.RoleUser), agent.RunConfig{}) {
				if err != nil {
					t.Fatal(err)
				}
			}

			if calls != 1 {
				t.Fatalf("dispatches = %d", calls)
			}

			for _, invalid := range []contract.Request{
				{RequestID: "wrong-agent", AgentID: "general", Message: "Go errors"},
				{AgentID: "go", Message: "Go errors"},
			} {
				var invalidPart *a2a.Part
				if invalid.RequestID == "" {
					invalidPart = a2a.NewDataPart(invalid)

					invalidPart.MediaType = contract.JSONMediaType
					if binding == a2a.TransportProtocolGRPC {
						invalidPart = a2a.NewRawPart(nil)
						invalidPart.MediaType = contract.ProtobufMediaType
					}
				} else {
					invalidPart, err = contract.EncodeRequest(invalid, binding)
					if err != nil {
						t.Fatal(err)
					}
				}

				if _, err := c.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, invalidPart)}); err == nil {
					t.Fatal("server accepted an invalid application request")
				}
			}
		})
	}
}
