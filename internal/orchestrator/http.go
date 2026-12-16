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
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/fault"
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
		code, status := "internal_error", 500

		var f *fault.Error
		switch {
		case errors.Is(err, context.DeadlineExceeded), ctx.Err() == context.DeadlineExceeded:
			code, status = "deadline_exceeded", 504
		case errors.Is(err, context.Canceled), ctx.Err() == context.Canceled:
			code, status = "request_canceled", 408
		case errors.As(err, &f):
			code, status = f.Code, 502
			if code == "task_incomplete" {
				status = 504
			}
		}

		logger.Warn().Str("code", code).Msg("request failed")
		writeError(w, id, code, status)

		return
	}

	if err := json.NewEncoder(w).Encode(result); err != nil {
		logger.Warn().Str("code", "client_write").Msg("response write failed")
	}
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
					yield(nil, fault.New("classifier_contract", nil))
					return
				}

				result.AgentID, result.Transport, result.Routing = target, remote.Transport, meta
				start = time.Now()
				result.Answer, err = remote.Invoke(ic, ic.UserContent().Parts[0].Text)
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
		return result, fault.New("agent_contract", nil)
	}

	return result, nil
}
