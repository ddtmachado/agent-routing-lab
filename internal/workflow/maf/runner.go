// Package maf schedules the explicit workflow through Microsoft Agent Framework.
package maf

import (
	"context"
	"errors"
	"time"

	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow"
	mafworkflow "github.com/microsoft/agent-framework-go/workflow"
	"github.com/microsoft/agent-framework-go/workflow/inproc"
)

// Runner uses an isolated two-node in-process workflow for each request.
type Runner struct{ Steps workflow.Steps }

func (r Runner) Run(ctx context.Context, req workflow.Request) (result workflow.Result, err error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}

	decide := mafworkflow.NewExecutor("decide", func(ic *mafworkflow.Context, req workflow.Request) (workflow.Selection, error) {
		return r.Steps.Decide(ic, req)
	})
	decide.AutoYieldOutputHandlerResultObject = new(false)
	delegate := mafworkflow.NewExecutor("delegate", func(ic *mafworkflow.Context, selected workflow.Selection) (workflow.Result, error) {
		return r.Steps.Delegate(ic, selected)
	})
	delegate.AutoSendMessageHandlerResultObject = new(false)
	start, end := decide.Bind(), delegate.Bind()

	graph, err := mafworkflow.NewBuilder(start).AddEdge(start, end).WithOutputFrom(end).Build()
	if err != nil {
		return result, err
	}

	run, err := inproc.Lockstep.Run(ctx, graph, req, inproc.WithSessionID(req.RequestID))
	if run != nil {
		defer func() {
			// Cleanup must still run after caller cancellation, but is bounded.
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
			defer cancel()

			err = errors.Join(err, run.Close(cleanup))
		}()
	}

	if err != nil {
		return result, err
	}

	if err := ctx.Err(); err != nil {
		return result, err
	}

	finals := 0

	for event := range run.NewEvents() {
		switch event := event.(type) {
		case mafworkflow.ErrorEvent:
			return result, event.Error
		case mafworkflow.ExecutorFailedEvent:
			return result, event.Error
		case mafworkflow.OutputEvent:
			output, ok := event.Output.(workflow.Result)
			if !ok {
				return result, delegation.ErrAgentContract
			}

			result = output
			finals++
		}
	}

	if finals != 1 || result.Answer == "" || result.RequestID != req.RequestID {
		return result, delegation.ErrAgentContract
	}

	return result, ctx.Err()
}
