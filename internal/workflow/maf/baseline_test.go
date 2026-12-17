package maf_test

import (
	"context"
	"errors"
	"testing"

	"github.com/microsoft/agent-framework-go/workflow"
	"github.com/microsoft/agent-framework-go/workflow/inproc"
)

func TestReleasedWorkflowBaseline(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "canceled"}[canceled], func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			if canceled {
				cancel()
			}

			node := workflow.NewExecutor("echo", func(ctx *workflow.Context, text string) (string, error) {
				return text, ctx.Err()
			}).Bind()

			graph, err := workflow.NewBuilder(node).WithOutputFrom(node).Build()
			if err != nil {
				t.Fatal(err)
			}

			run, err := inproc.Lockstep.Run(ctx, graph, "typed output")
			if run != nil {
				defer func() {
					if err := run.Close(t.Context()); err != nil {
						t.Error(err)
					}
				}()
			}

			// The runtime may return a nil error on cancellation with no output.
			err = errors.Join(err, ctx.Err())
			if canceled {
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled run: %v", err)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			outputs := 0

			for event := range run.NewEvents() {
				switch event := event.(type) {
				case workflow.ErrorEvent:
					t.Fatal(event.Error)
				case workflow.ExecutorFailedEvent:
					t.Fatal(event.Error)
				case workflow.OutputEvent:
					outputs++

					if event.Output != "typed output" {
						t.Fatalf("output: %v", event.Output)
					}
				}
			}

			if outputs != 1 {
				t.Fatalf("outputs: %d", outputs)
			}
		})
	}
}
