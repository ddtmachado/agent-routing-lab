// Package demo provides deliberately curated, model-free ADK specialist agents.
package demo

import (
	"context"
	"fmt"
	"iter"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/plugin"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/server/adka2a/v2"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

var answers = map[string]string{
	"go":           "Curated Go help: pass context.Context explicitly, check errors, keep interfaces small, and use gofmt and table-driven tests. This demo does not generate an answer to arbitrary Go questions.",
	"architecture": "Curated architecture explanation: REST is the public boundary; an explicit ADK workflow selects one agent; A2A defines agent messages and tasks, while gRPC and JSON-RPC are transport bindings. This is a fixed educational response.",
	"general":      "Curated general-purpose fallback: I provide general lab help, including requests outside specialist scope or below the routing threshold. I cannot intelligently answer arbitrary questions. Choose Go help or architecture explanation.",
}

// Handler constructs an actual ADK executor behind the official A2A handler.
func Handler(role string) (a2asrv.RequestHandler, error) { //nolint:ireturn // The SDK exposes its handler only through this interface.
	answer, ok := answers[role]
	if !ok {
		return nil, fmt.Errorf("unknown sample role %q", role)
	}

	a, err := agent.New(agent.Config{Name: role, Description: "Curated offline " + role,
		Run: func(ctx agent.InvocationContext) iter.Seq2[*session.Event, error] {
			return func(yield func(*session.Event, error) bool) {
				if err := ctx.Err(); err != nil {
					yield(nil, err)
					return
				}

				yield(&session.Event{LLMResponse: model.LLMResponse{
					Content: genai.NewContentFromText(answer, genai.RoleModel),
				}}, nil)
			}
		}})
	if err != nil {
		return nil, err
	}
	// A session service per execution prevents cross-request conversation retention.
	executor := adka2a.NewExecutor(adka2a.ExecutorConfig{
		RunnerProvider: func(_ context.Context, _ *a2asrv.ExecutorContext, p *plugin.Plugin) (adka2a.RunnerConfig, adka2a.Runner, error) {
			s := session.InMemoryService()
			r, err := runner.New(runner.Config{AppName: role, Agent: a, SessionService: s, AutoCreateSession: true, PluginConfig: runner.PluginConfig{Plugins: []*plugin.Plugin{p}}})

			return adka2a.RunnerConfig{AppName: role, Agent: a, SessionService: s}, singleRun{r}, err
		},
	})

	return a2asrv.NewHandler(executor), nil
}

// The executor intentionally exposes the non-variadic subset of Runner.Run.
type singleRun struct{ r *runner.Runner }

func (s singleRun) Run(ctx context.Context, user, id string, msg *genai.Content, cfg agent.RunConfig) iter.Seq2[*session.Event, error] {
	return s.r.Run(ctx, user, id, msg, cfg)
}

// Card declares only the bindings actually served.
func Card(role, jsonURL, grpcTarget string) *a2a.AgentCard {
	c := &a2a.AgentCard{Name: role, Description: "Curated offline " + role, Version: "0.1.0",
		DefaultInputModes: []string{"text/plain"}, DefaultOutputModes: []string{"text/plain"},
		Skills:              []a2a.AgentSkill{{ID: role, Name: role, Description: "Fixed educational response", Tags: []string{role}}},
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(jsonURL, a2a.TransportProtocolJSONRPC)}}
	if grpcTarget != "" {
		c.SupportedInterfaces = append(c.SupportedInterfaces, a2a.NewAgentInterface(grpcTarget, a2a.TransportProtocolGRPC))
	}

	return c
}

// Mux exposes discovery and JSON-RPC without a private protocol implementation.
func Mux(h a2asrv.RequestHandler, c *a2a.AgentCard) *http.ServeMux {
	m := http.NewServeMux()
	m.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(c))
	m.Handle("/invoke", a2asrv.NewJSONRPCHandler(h))

	return m
}
