package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
)

func TestHTTPErrorMapping(t *testing.T) {
	for _, tt := range []struct {
		err    error
		code   string
		status int
	}{
		{context.DeadlineExceeded, "deadline_exceeded", 504},
		{context.Canceled, "request_canceled", 408},
		{routing.ErrClassifierContract, "classifier_contract", 502},
		{routing.ErrClassifierAuth, "classifier_auth", 502},
		{routing.ErrClassifierUnavailable, "classifier_unavailable", 502},
		{delegation.ErrDiscoveryFailed, "discovery_failed", 502},
		{delegation.ErrInvalidAgentCard, "invalid_agent_card", 502},
		{delegation.ErrUnsupportedBinding, "unsupported_binding", 502},
		{delegation.ErrUnsupportedAgentAuth, "unsupported_agent_auth", 502},
		{delegation.ErrUnsupportedExtension, "unsupported_extension", 502},
		{delegation.ErrUntrustedDestination, "untrusted_destination", 502},
		{delegation.ErrAgentExecution, "agent_execution", 502},
		{delegation.ErrAgentContract, "agent_contract", 502},
		{delegation.ErrAgentFailed, "agent_failed", 502},
		{delegation.ErrAgentCanceled, "agent_canceled", 502},
		{delegation.ErrAgentRejected, "agent_rejected", 502},
		{delegation.ErrAgentInputRequired, "agent_input_required", 502},
		{delegation.ErrAgentAuthRequired, "agent_auth_required", 502},
		{delegation.ErrTaskIncomplete, "task_incomplete", 504},
		{delegation.ErrUnsupportedOutput, "unsupported_output", 502},
		{errors.New("private upstream body"), "internal_error", 500},
		{errors.New(routing.ErrClassifierAuth.Error()), "internal_error", 500},
		{errors.Join(routing.ErrClassifierUnavailable, context.DeadlineExceeded), "deadline_exceeded", 504},
		{errors.Join(delegation.ErrAgentExecution, context.Canceled), "request_canceled", 408},
	} {
		t.Run(tt.err.Error(), func(t *testing.T) {
			for _, err := range []error{tt.err, fmt.Errorf("private context: %w", tt.err)} {
				code, status := httpError(err)
				if code != tt.code || status != tt.status {
					t.Fatalf("code=%s status=%d want %s %d", code, status, tt.code, tt.status)
				}
			}
		})
	}
}

func TestRESTMediaAndConcurrencyBounds(t *testing.T) {
	c, err := config.Load(filepath.Join("..", "..", "configs", "offline.yaml"))
	if err != nil {
		t.Fatal(err)
	}

	c.Server.MaxInFlight = 1
	s := New(c, nil, nil)
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"x"}`))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status=%d", w.Code)
	}

	s.slots <- struct{}{}

	r = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/messages", strings.NewReader(`{"message":"x"}`))
	r.Header.Set("Content-Type", "application/json")

	w = httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	<-s.slots

	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "overloaded") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
}
