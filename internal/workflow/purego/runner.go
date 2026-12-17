// Package purego executes the bounded workflow without an agent framework.
package purego

import (
	"context"

	"github.com/ddtmachado/agent-routing-lab/internal/workflow"
)

// Runner sequences the shared application steps directly.
type Runner struct{ Steps workflow.Steps }

func (r Runner) Run(ctx context.Context, req workflow.Request) (workflow.Result, error) {
	selected, err := r.Steps.Decide(ctx, req)
	if err != nil {
		return workflow.Result{}, err
	}

	return r.Steps.Delegate(ctx, selected)
}
