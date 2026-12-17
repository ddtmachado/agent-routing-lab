// Package orchestrator hosts the single-hop explicit ADK workflow behind REST.
package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// Response is a final text answer with actual routing and binding metadata.
type Response struct {
	RequestID string           `json:"request_id"`
	AgentID   string           `json:"agent_id"`
	Transport string           `json:"transport"`
	Answer    string           `json:"answer"`
	Routing   routing.Metadata `json:"routing"`
}

// Service owns immutable startup dependencies and an ingress concurrency bound.
type Service struct {
	Config     config.Config
	Classifier routing.Classifier
	Policy     routing.Policy
	Registry   *delegation.Registry
	slots      chan struct{}
}

// New creates the REST handler without starting a listener.
func New(c config.Config, classifier routing.Classifier, registry *delegation.Registry) *Service {
	return &Service{Config: c, Classifier: classifier, Policy: routing.NewPolicy(c), Registry: registry, slots: make(chan struct{}, c.Server.MaxInFlight)}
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

	result, err := s.run(ctx, id, input.Message)
	if err == nil {
		err = ctx.Err()
	}

	if err != nil {
		code, status := httpError(errors.Join(err, ctx.Err()))

		logger.Warn().Str("code", code).Msg("request failed")
		writeError(w, id, code, status)

		return
	}

	if err := json.NewEncoder(w).Encode(result); err != nil {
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

func (s *Service) run(ctx context.Context, id, text string) (Response, error) {
	result := Response{RequestID: id}

	workflow, err := agent.New(agent.Config{Name: "explicit_router", Description: "One typed decision and one A2A dispatch",
		Run: func(ic agent.InvocationContext) iter.Seq2[*session.Event, error] {
			return func(yield func(*session.Event, error) bool) {
				log := requestlog.From(ic)
				start := time.Now()
				d, err := routing.Timed(ic, s.Classifier, ic.UserContent().Parts[0].Text, s.Config.Routing.Timeout)

				log.Info().Str("phase", "decision").Int64("duration_ms", time.Since(start).Milliseconds()).Msg("phase finished")

				if err != nil {
					yield(nil, err)
					return
				}

				target, meta, err := s.Policy.Select(d)
				if err != nil {
					yield(nil, err)
					return
				}

				remote, ok := s.Registry.Agents[target]
				if !ok {
					yield(nil, routing.ErrClassifierContract)
					return
				}

				result.AgentID, result.Transport, result.Routing = target, remote.Transport, meta
				start = time.Now()
				response, err := remote.Invoke(ic, contract.Request{RequestID: id, AgentID: target, Message: ic.UserContent().Parts[0].Text})
				result.Answer = response.Message

				log.Info().Str("phase", "delegation").Str("agent_id", target).Str("transport", remote.Transport).Int64("duration_ms", time.Since(start).Milliseconds()).Msg("phase finished")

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

	r, err := runner.New(runner.Config{AppName: "routing_lab", Agent: workflow, SessionService: session.InMemoryService(), AutoCreateSession: true})
	if err != nil {
		return result, err
	}

	final := false

	for event, err := range r.Run(ctx, "request", id, genai.NewContentFromText(text, genai.RoleUser), agent.RunConfig{}) {
		if err != nil {
			return result, err
		}

		if event != nil && !event.Partial && event.Content != nil {
			final = true
		}
	}

	if !final || result.Answer == "" {
		return result, delegation.ErrAgentContract
	}

	return result, nil
}
