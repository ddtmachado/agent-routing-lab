// Package delegation validates trusted Agent Cards and sends exactly one invocation.
package delegation

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	a2agrpc "github.com/a2aproject/a2a-go/v2/a2agrpc/v1"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/fault"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

const maxResponse = 1 << 20

// TaskClient is the execution subset required for bounded task handling.
type TaskClient interface {
	SendMessage(context.Context, *a2a.SendMessageRequest) (a2a.SendMessageResult, error)
	GetTask(context.Context, *a2a.GetTaskRequest) (*a2a.Task, error)
	CancelTask(context.Context, *a2a.CancelTaskRequest) (*a2a.Task, error)
}

// Remote holds one fixed chosen binding and safely reusable official client.
type Remote struct {
	Client    TaskClient
	Config    config.Agent
	Transport string
}

// Registry is immutable after startup and owns its clients.
type Registry struct {
	Agents     map[string]*Remote
	clients    []*a2aclient.Client
	transports []*http.Transport
}

// New discovers only configured card URLs and validates every advertised target.
func New(ctx context.Context, c config.Config) (*Registry, error) {
	r := &Registry{Agents: map[string]*Remote{}}
	for _, ac := range c.Agents {
		if err := r.add(ctx, ac, c.Development); err != nil {
			closeErr := r.Close()
			return nil, errors.Join(fmt.Errorf("agent %s: %w", ac.ID, err), closeErr)
		}
	}

	return r, nil
}

func (r *Registry) add(ctx context.Context, ac config.Agent, dev bool) error {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	r.transports = append(r.transports, tr)
	token := os.Getenv(ac.BearerEnv)
	hc := &http.Client{Timeout: ac.Timeout, Transport: boundedTransport{tr, token}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	ctx, cancel := context.WithTimeout(ctx, ac.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ac.Card, nil)
	if err != nil {
		return err
	}

	res, err := hc.Do(req)
	if err != nil {
		return fault.New("discovery_failed", err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			requestlog.From(ctx).Warn().Str("code", "discovery_close").Msg("card response close failed")
		}
	}()

	if res.StatusCode != 200 {
		return fault.New("discovery_failed", fmt.Errorf("card HTTP status %d", res.StatusCode))
	}

	var card a2a.AgentCard

	cardData, err := io.ReadAll(res.Body)
	if err != nil {
		return fault.New("discovery_failed", err)
	}

	if err := json.Unmarshal(cardData, &card); err != nil {
		return fault.New("invalid_agent_card", err)
	}

	iface, err := Select(&card, ac, dev)
	if err != nil {
		return err
	}

	options := []a2aclient.FactoryOption{a2aclient.WithDefaultsDisabled(), a2aclient.WithConfig(a2aclient.Config{AcceptedOutputModes: []string{"text/plain"}})}

	chosen := *iface
	if chosen.ProtocolBinding == a2a.TransportProtocolGRPC {
		u, _ := url.Parse(chosen.URL)

		tc := credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
		if u.Scheme == "grpc" {
			tc = insecure.NewCredentials()
		}

		opts := []grpc.DialOption{grpc.WithTransportCredentials(tc), grpc.WithDisableRetry(), grpc.WithDisableServiceConfig(), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxResponse), grpc.MaxCallSendMsgSize(maxResponse))}
		if token != "" {
			opts = append(opts, grpc.WithPerRPCCredentials(bearer(token)))
		}

		options = append(options, a2agrpc.WithGRPCTransport(opts...))
		chosen.URL = u.Host
	} else {
		options = append(options, a2aclient.WithJSONRPCTransport(hc))
	}
	// Give the factory just one validated interface, not a failover candidate list.
	client, err := a2aclient.NewFromEndpoints(ctx, []*a2a.AgentInterface{&chosen}, options...)
	if err != nil {
		return fault.New("unsupported_binding", err)
	}

	r.clients = append(r.clients, client)
	r.Agents[ac.ID] = &Remote{Client: client, Config: ac, Transport: string(iface.ProtocolBinding)}

	return nil
}

// Select prefers advertised compatible gRPC, never a failed execution fallback.
func Select(card *a2a.AgentCard, ac config.Agent, dev bool) (*a2a.AgentInterface, error) {
	if card.Name == "" || len(card.SupportedInterfaces) == 0 || len(card.SupportedInterfaces) > 8 || !slices.Contains(card.DefaultInputModes, "text/plain") || !slices.Contains(card.DefaultOutputModes, "text/plain") {
		return nil, fault.New("invalid_agent_card", nil)
	}

	if !authSupported(card.SecurityRequirements, card.SecuritySchemes, ac.BearerEnv != "") {
		return nil, fault.New("unsupported_agent_auth", nil)
	}

	for _, s := range card.Skills {
		if !authSupported(s.SecurityRequirements, card.SecuritySchemes, ac.BearerEnv != "") {
			return nil, fault.New("unsupported_agent_auth", nil)
		}

		if (len(s.InputModes) > 0 && !slices.Contains(s.InputModes, "text/plain")) || (len(s.OutputModes) > 0 && !slices.Contains(s.OutputModes, "text/plain")) {
			return nil, fault.New("invalid_agent_card", nil)
		}
	}

	for _, ext := range card.Capabilities.Extensions {
		if ext.Required {
			return nil, fault.New("unsupported_extension", nil)
		}
	}

	var selected *a2a.AgentInterface

	for _, i := range card.SupportedInterfaces {
		if i == nil || !slices.Contains(ac.Destinations, i.URL) {
			return nil, fault.New("untrusted_destination", nil)
		}

		if err := config.URL(i.URL, dev, true); err != nil {
			return nil, fault.New("untrusted_destination", err)
		}

		if i.ProtocolVersion != a2a.Version {
			continue
		}

		u, _ := url.Parse(i.URL)
		if i.ProtocolBinding == a2a.TransportProtocolGRPC && (u.Scheme == "grpc" || u.Scheme == "grpcs") {
			selected = i
			continue
		}

		if selected == nil && i.ProtocolBinding == a2a.TransportProtocolJSONRPC && (u.Scheme == "http" || u.Scheme == "https") {
			selected = i
		}
	}

	if selected == nil {
		return nil, fault.New("unsupported_binding", nil)
	}

	return selected, nil
}

func authSupported(reqs a2a.SecurityRequirementsOptions, schemes a2a.NamedSecuritySchemes, hasToken bool) bool {
	if len(reqs) == 0 {
		return true
	}

	for _, req := range reqs {
		ok := true

		for name, scopes := range req {
			scheme, yes := schemes[name].(a2a.HTTPAuthSecurityScheme)
			if !yes || !strings.EqualFold(scheme.Scheme, "bearer") || !hasToken || len(scopes) != 0 {
				ok = false
			}
		}

		if ok {
			return true
		}
	}

	return false
}

// Invoke sends once; subsequent calls can only poll or best-effort cancel that task.
func (r *Remote) Invoke(ctx context.Context, text string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.Config.Timeout)
	defer cancel()

	if err := ctx.Err(); err != nil {
		return "", err
	}

	res, err := r.Client.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart(text)), Config: &a2a.SendMessageConfig{AcceptedOutputModes: []string{"text/plain"}, ReturnImmediately: true}})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}

		return "", fault.New("agent_execution", err)
	}

	if err := ctx.Err(); err != nil {
		if task, ok := res.(*a2a.Task); ok && task != nil && task.ID != "" {
			r.cancel(ctx, task.ID)
		}

		return "", err
	}

	if m, ok := res.(*a2a.Message); ok {
		return messageText(m)
	}

	task, ok := res.(*a2a.Task)
	if !ok || task == nil || task.ID == "" {
		return "", fault.New("agent_contract", nil)
	}

	id := task.ID
	for polls := 0; ; polls++ {
		if task == nil || task.ID != id {
			return "", fault.New("agent_contract", nil)
		}

		switch task.Status.State {
		case a2a.TaskStateCompleted:
			return taskText(task)
		case a2a.TaskStateFailed, a2a.TaskStateCanceled, a2a.TaskStateRejected, a2a.TaskStateInputRequired, a2a.TaskStateAuthRequired:
			return "", fault.New("agent_"+strings.ToLower(strings.TrimPrefix(string(task.Status.State), "TASK_STATE_")), nil)
		case a2a.TaskStateSubmitted, a2a.TaskStateWorking:
		default:
			return "", fault.New("agent_contract", nil)
		}

		if polls >= r.Config.MaxPolls {
			r.cancel(ctx, id)
			return "", fault.New("task_incomplete", nil)
		}

		select {
		case <-ctx.Done():
			r.cancel(ctx, id)
			return "", ctx.Err()
		case <-time.After(r.Config.PollInterval):
		}

		task, err = r.Client.GetTask(ctx, &a2a.GetTaskRequest{ID: id})
		if err != nil {
			r.cancel(ctx, id)

			if ctx.Err() != nil {
				return "", ctx.Err()
			}

			return "", fault.New("agent_execution", err)
		}
	}
}

func (r *Remote) cancel(parent context.Context, id a2a.TaskID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 500*time.Millisecond)
	defer cancel()

	_, err := r.Client.CancelTask(ctx, &a2a.CancelTaskRequest{ID: id})
	// Acknowledgement is not proof remote work stopped.
	requestlog.From(parent).Info().Bool("acknowledged", err == nil).Msg("remote cancellation attempted")
}

func messageText(m *a2a.Message) (string, error) {
	if m == nil || m.Role != a2a.MessageRoleAgent {
		return "", fault.New("unsupported_output", nil)
	}

	return partsText(m.Parts)
}
func taskText(t *a2a.Task) (string, error) {
	var parts a2a.ContentParts

	for _, a := range t.Artifacts {
		if a == nil {
			return "", fault.New("unsupported_output", nil)
		}

		parts = append(parts, a.Parts...)
	}

	if len(parts) == 0 && t.Status.Message != nil {
		return messageText(t.Status.Message)
	}

	return partsText(parts)
}
func partsText(parts a2a.ContentParts) (string, error) {
	var b strings.Builder

	for _, p := range parts {
		if p == nil {
			return "", fault.New("unsupported_output", nil)
		}

		text, ok := p.Content.(a2a.Text)
		if !ok || (p.MediaType != "" && p.MediaType != "text/plain") || b.Len()+len(text) > maxResponse {
			return "", fault.New("unsupported_output", nil)
		}

		b.WriteString(string(text))
	}

	if strings.TrimSpace(b.String()) == "" {
		return "", fault.New("unsupported_output", nil)
	}

	return b.String(), nil
}

// Close releases all connections on startup failure or shutdown.
func (r *Registry) Close() error {
	var errs []error

	for _, c := range r.clients {
		if err := c.Destroy(); err != nil {
			errs = append(errs, err)
		}
	}

	for _, tr := range r.transports {
		tr.CloseIdleConnections()
	}

	return errors.Join(errs...)
}

type boundedTransport struct {
	base  http.RoundTripper
	token string
}

func (t boundedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	if t.token != "" {
		req.Header.Set("Authorization", "Bearer "+t.token)
	}

	res, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}

	data, readErr := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))

	closeErr := res.Body.Close()
	if readErr != nil || closeErr != nil {
		return nil, errors.Join(readErr, closeErr)
	}

	if len(data) > maxResponse {
		return nil, fmt.Errorf("upstream response exceeds limit")
	}

	res.Body = io.NopCloser(bytes.NewReader(data))

	return res, nil
}

type bearer string

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + string(b)}, nil
}
func (bearer) RequireTransportSecurity() bool { return true }
