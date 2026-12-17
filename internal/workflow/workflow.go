// Package workflow defines the framework-neutral single-hop application steps.
package workflow

import (
	"context"
	"time"

	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
)

// Request contains ingress correlation and text without SDK or HTTP types.
type Request struct {
	RequestID string
	Message   string
}

// Result contains a validated answer and actual selection metadata.
type Result struct {
	RequestID string
	AgentID   string
	Transport string
	Answer    string
	Routing   routing.Metadata
}

// Selection carries a policy-approved target to the single delegation step.
type Selection struct {
	Request Request
	AgentID string
	Routing routing.Metadata
}

// Dispatcher is the trusted execution subset needed by the application.
type Dispatcher interface {
	Dispatch(context.Context, contract.Request) (contract.Response, string, error)
}

// Steps shares policy and execution semantics, not framework scheduling.
type Steps struct {
	Classifier routing.Classifier
	Policy     routing.Policy
	Dispatcher Dispatcher
	Timeout    time.Duration
	Runtime    string
}

// Decide classifies once and applies the finite routing policy.
func (s Steps) Decide(ctx context.Context, req Request) (Selection, error) {
	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}

	start := time.Now()
	d, err := routing.Timed(ctx, s.Classifier, req.Message, s.Timeout)
	requestlog.From(ctx).Info().Str("runtime", s.Runtime).Str("phase", "decision").Int64("duration_ms", time.Since(start).Milliseconds()).Msg("phase finished")

	if err != nil {
		return Selection{}, err
	}

	if err := ctx.Err(); err != nil {
		return Selection{}, err
	}

	target, meta, err := s.Policy.Select(d)

	return Selection{Request: req, AgentID: target, Routing: meta}, err
}

// Delegate sends to exactly the selected target, with no retry or rerouting.
func (s Steps) Delegate(ctx context.Context, selected Selection) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	start := time.Now()
	req := contract.Request{RequestID: selected.Request.RequestID, AgentID: selected.AgentID, Message: selected.Request.Message}
	response, transport, err := s.Dispatcher.Dispatch(ctx, req)
	requestlog.From(ctx).Info().Str("runtime", s.Runtime).Str("phase", "delegation").Str("agent_id", selected.AgentID).Str("transport", transport).Int64("duration_ms", time.Since(start).Milliseconds()).Msg("phase finished")

	if err != nil {
		return Result{}, err
	}

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	if response.RequestID != req.RequestID || response.AgentID != req.AgentID || response.Message == "" {
		return Result{}, delegation.ErrAgentContract
	}

	return Result{RequestID: req.RequestID, AgentID: req.AgentID, Transport: transport, Answer: response.Message, Routing: selected.Routing}, nil
}
