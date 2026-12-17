// Package adk schedules the explicit workflow through Google ADK.
package adk

import (
	"context"
	"iter"

	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// Runner creates an isolated ADK agent and session for every request.
type Runner struct{ Steps workflow.Steps }

func (r Runner) Run(ctx context.Context, req workflow.Request) (workflow.Result, error) {
	var result workflow.Result

	if err := ctx.Err(); err != nil {
		return result, err
	}

	a, err := agent.New(agent.Config{Name: "explicit_router", Description: "One typed decision and one A2A dispatch",
		Run: func(ic agent.InvocationContext) iter.Seq2[*session.Event, error] {
			return func(yield func(*session.Event, error) bool) {
				selected, err := r.Steps.Decide(ic, req)
				if err != nil {
					yield(nil, err)
					return
				}

				result, err = r.Steps.Delegate(ic, selected)
				if err != nil {
					yield(nil, err)
					return
				}

				yield(&session.Event{LLMResponse: model.LLMResponse{Content: genai.NewContentFromText(result.Answer, genai.RoleModel)}}, nil)
			}
		}})
	if err != nil {
		return result, err
	}

	engine, err := runner.New(runner.Config{AppName: "routing_lab", Agent: a, SessionService: session.InMemoryService(), AutoCreateSession: true})
	if err != nil {
		return result, err
	}

	finals := 0

	for event, err := range engine.Run(ctx, "request", req.RequestID, genai.NewContentFromText(req.Message, genai.RoleUser), agent.RunConfig{}) {
		if err != nil {
			return result, err
		}

		if event != nil && !event.Partial && event.Content != nil {
			finals++
		}
	}

	if err := ctx.Err(); err != nil {
		return result, err
	}

	if finals != 1 || result.Answer == "" {
		return result, delegation.ErrAgentContract
	}

	return result, nil
}
