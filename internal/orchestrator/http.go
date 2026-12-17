// Package orchestrator hosts the single-hop workflow behind REST.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
	"github.com/ddtmachado/agent-routing-lab/internal/workflow"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
)

// Response is a final text answer with actual routing and binding metadata.
type Response struct {
	RequestID string           `json:"request_id"`
	AgentID   string           `json:"agent_id"`
	Transport string           `json:"transport"`
	Answer    string           `json:"answer"`
	Routing   routing.Metadata `json:"routing"`
}

// Runner is the execution subset required by REST ingress.
type Runner interface {
	Run(context.Context, workflow.Request) (workflow.Result, error)
}

// Service owns immutable startup dependencies and an ingress concurrency bound.
type Service struct {
	Config config.Config
	Runner Runner
	slots  chan struct{}
}

// New creates the REST handler without starting a listener.
func New(c config.Config, runner Runner) *Service {
	return &Service{Config: c, Runner: runner, slots: make(chan struct{}, c.Server.MaxInFlight)}
}

// Handler exposes only readiness and POST /v1/messages.
func (s *Service) Handler() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	m.HandleFunc("POST /v1/messages", s.messages)

	return m
}

func (s *Service) messages(w http.ResponseWriter, r *http.Request) {
	id := uuid.NewString()
	w.Header().Set("X-Request-ID", id)
	w.Header().Set("Content-Type", "application/json")

	logger := log.With().Str("request_id", id).Logger()

	ctx, cancel := context.WithTimeout(requestlog.With(r.Context(), &logger), s.Config.Server.Timeout)
	defer cancel()

	start := time.Now()
	defer func() { logger.Info().Int64("duration_ms", time.Since(start).Milliseconds()).Msg("request finished") }()

	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		writeError(w, id, "overloaded", http.StatusServiceUnavailable)
		return
	}

	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		writeError(w, id, "unsupported_media_type", http.StatusUnsupportedMediaType)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, s.Config.Server.MaxBody)

	data, err := io.ReadAll(r.Body)
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			writeError(w, id, "request_too_large", 413)
		} else {
			writeError(w, id, "invalid_request", 400)
		}

		return
	}

	var input struct {
		Message string `json:"message"`
	}

	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()

	if !utf8.Valid(data) || dec.Decode(&input) != nil || strings.TrimSpace(input.Message) == "" {
		writeError(w, id, "invalid_request", 400)
		return
	}

	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, id, "invalid_request", 400)
		return
	}

	result, err := s.Runner.Run(ctx, workflow.Request{RequestID: id, Message: input.Message})
	if err == nil {
		err = ctx.Err()
	}

	if err != nil {
		code, status := httpError(errors.Join(err, ctx.Err()))

		logger.Warn().Str("code", code).Msg("request failed")
		writeError(w, id, code, status)

		return
	}

	response := Response{RequestID: result.RequestID, AgentID: result.AgentID, Transport: result.Transport, Answer: result.Answer, Routing: result.Routing}
	if err := json.NewEncoder(w).Encode(response); err != nil {
		logger.Warn().Str("code", "client_write").Msg("response write failed")
	}
}

func httpError(err error) (string, int) {
	for _, mapping := range []struct {
		err    error
		code   string
		status int
	}{
		{context.DeadlineExceeded, "deadline_exceeded", http.StatusGatewayTimeout},
		{context.Canceled, "request_canceled", http.StatusRequestTimeout},
		{routing.ErrClassifierContract, "classifier_contract", http.StatusBadGateway},
		{routing.ErrClassifierAuth, "classifier_auth", http.StatusBadGateway},
		{routing.ErrClassifierUnavailable, "classifier_unavailable", http.StatusBadGateway},
		{delegation.ErrDiscoveryFailed, "discovery_failed", http.StatusBadGateway},
		{delegation.ErrInvalidAgentCard, "invalid_agent_card", http.StatusBadGateway},
		{delegation.ErrUnsupportedBinding, "unsupported_binding", http.StatusBadGateway},
		{delegation.ErrUnsupportedAgentAuth, "unsupported_agent_auth", http.StatusBadGateway},
		{delegation.ErrUnsupportedExtension, "unsupported_extension", http.StatusBadGateway},
		{delegation.ErrUntrustedDestination, "untrusted_destination", http.StatusBadGateway},
		{delegation.ErrAgentExecution, "agent_execution", http.StatusBadGateway},
		{delegation.ErrAgentContract, "agent_contract", http.StatusBadGateway},
		{delegation.ErrAgentFailed, "agent_failed", http.StatusBadGateway},
		{delegation.ErrAgentCanceled, "agent_canceled", http.StatusBadGateway},
		{delegation.ErrAgentRejected, "agent_rejected", http.StatusBadGateway},
		{delegation.ErrAgentInputRequired, "agent_input_required", http.StatusBadGateway},
		{delegation.ErrAgentAuthRequired, "agent_auth_required", http.StatusBadGateway},
		{delegation.ErrTaskIncomplete, "task_incomplete", http.StatusGatewayTimeout},
		{delegation.ErrUnsupportedOutput, "unsupported_output", http.StatusBadGateway},
	} {
		if errors.Is(err, mapping.err) {
			return mapping.code, mapping.status
		}
	}

	return "internal_error", http.StatusInternalServerError
}

type publicError struct {
	Code string `json:"code"`
}
type errorResponse struct {
	RequestID string      `json:"request_id"`
	Error     publicError `json:"error"`
}

func writeError(w http.ResponseWriter, id, code string, status int) {
	w.WriteHeader(status)
	// No request, classifier or specialist data is included in public error details.
	if err := json.NewEncoder(w).Encode(errorResponse{RequestID: id, Error: publicError{Code: code}}); err != nil {
		log.Warn().Str("request_id", id).Str("code", "client_write").Msg("error response write failed")
	}
}
