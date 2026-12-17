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
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/requestlog"
	"github.com/ddtmachado/agent-routing-lab/internal/routing"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

const maxResponse = 1 << 20

var (
	// ErrDiscoveryFailed indicates that an Agent Card could not be retrieved.
	ErrDiscoveryFailed = errors.New("agent discovery failed")
	// ErrInvalidAgentCard indicates an invalid or incompatible Agent Card.
	ErrInvalidAgentCard = errors.New("invalid agent card")
	// ErrUnsupportedBinding indicates that no compatible binding is available.
	ErrUnsupportedBinding = errors.New("unsupported binding")
	// ErrUnsupportedAgentAuth indicates unsupported authentication requirements.
	ErrUnsupportedAgentAuth = errors.New("unsupported agent authentication")
	// ErrUnsupportedExtension indicates an unsupported required extension.
	ErrUnsupportedExtension = errors.New("unsupported extension")
	// ErrUntrustedDestination indicates a destination outside the configured policy.
	ErrUntrustedDestination = errors.New("untrusted destination")
	// ErrAgentExecution indicates a failed send or poll with no execution retry.
	ErrAgentExecution = errors.New("agent execution failed")
	// ErrAgentContract indicates an invalid agent response or task state.
	ErrAgentContract = errors.New("agent contract violated")
	// ErrAgentFailed indicates a failed remote task.
	ErrAgentFailed = errors.New("agent task failed")
	// ErrAgentCanceled indicates a canceled remote task.
	ErrAgentCanceled = errors.New("agent task canceled")
	// ErrAgentRejected indicates a rejected remote task.
	ErrAgentRejected = errors.New("agent task rejected")
	// ErrAgentInputRequired indicates a remote task requiring more input.
	ErrAgentInputRequired = errors.New("agent input required")
	// ErrAgentAuthRequired indicates a remote task requiring authentication.
	ErrAgentAuthRequired = errors.New("agent authentication required")
	// ErrTaskIncomplete indicates that the polling budget was exhausted.
	ErrTaskIncomplete = errors.New("task incomplete")
	// ErrUnsupportedOutput indicates an invalid or unsupported final answer.
	ErrUnsupportedOutput = errors.New("unsupported output")
)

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

// Dispatch resolves one policy-selected ID without exposing the registry map.
func (r *Registry) Dispatch(ctx context.Context, req contract.Request) (contract.Response, string, error) {
	remote, ok := r.Agents[req.AgentID]
	if !ok {
		return contract.Response{}, "", routing.ErrClassifierContract
	}

	response, err := remote.Invoke(ctx, req)

	return response, remote.Transport, err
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
		return fmt.Errorf("%w: %w", ErrDiscoveryFailed, err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			requestlog.From(ctx).Warn().Str("code", "discovery_close").Msg("card response close failed")
		}
	}()

	if res.StatusCode != 200 {
		return fmt.Errorf("%w: card HTTP status %d", ErrDiscoveryFailed, res.StatusCode)
	}

	var card a2a.AgentCard

	cardData, err := io.ReadAll(res.Body)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDiscoveryFailed, err)
	}

	if err := json.Unmarshal(cardData, &card); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidAgentCard, err)
	}

	iface, err := Select(&card, ac, dev)
	if err != nil {
		return err
	}

	media, err := contract.MediaType(iface.ProtocolBinding)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnsupportedBinding, err)
	}

	options := []a2aclient.FactoryOption{a2aclient.WithDefaultsDisabled(), a2aclient.WithConfig(a2aclient.Config{AcceptedOutputModes: []string{media}})}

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
		return fmt.Errorf("%w: %w", ErrUnsupportedBinding, err)
	}

	r.clients = append(r.clients, client)
	r.Agents[ac.ID] = &Remote{Client: client, Config: ac, Transport: string(iface.ProtocolBinding)}

	return nil
}

// Select prefers advertised compatible gRPC, never a failed execution fallback.
func Select(card *a2a.AgentCard, ac config.Agent, dev bool) (*a2a.AgentInterface, error) {
	if card.Name == "" || len(card.SupportedInterfaces) == 0 || len(card.SupportedInterfaces) > 8 || !contractModes(card.DefaultInputModes) || !contractModes(card.DefaultOutputModes) {
		return nil, ErrInvalidAgentCard
	}

	if !authSupported(card.SecurityRequirements, card.SecuritySchemes, ac.BearerEnv != "") {
		return nil, ErrUnsupportedAgentAuth
	}

	for _, s := range card.Skills {
		if !authSupported(s.SecurityRequirements, card.SecuritySchemes, ac.BearerEnv != "") {
			return nil, ErrUnsupportedAgentAuth
		}

		if (len(s.InputModes) > 0 && !contractModes(s.InputModes)) || (len(s.OutputModes) > 0 && !contractModes(s.OutputModes)) {
			return nil, ErrInvalidAgentCard
		}
	}

	for _, ext := range card.Capabilities.Extensions {
		if ext.Required {
			return nil, ErrUnsupportedExtension
		}
	}

	var selected *a2a.AgentInterface

	for _, i := range card.SupportedInterfaces {
		if i == nil || !slices.Contains(ac.Destinations, i.URL) {
			return nil, ErrUntrustedDestination
		}

		if err := config.URL(i.URL, dev, true); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrUntrustedDestination, err)
		}

		if i.ProtocolVersion != a2a.Version {
			continue
		}

		media, err := contract.MediaType(i.ProtocolBinding)
		if err != nil || !slices.Contains(card.DefaultInputModes, media) || !slices.Contains(card.DefaultOutputModes, media) {
			continue
		}

		supported := true

		for _, skill := range card.Skills {
			if (len(skill.InputModes) > 0 && !slices.Contains(skill.InputModes, media)) || (len(skill.OutputModes) > 0 && !slices.Contains(skill.OutputModes, media)) {
				supported = false
			}
		}

		if !supported {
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
		return nil, ErrUnsupportedBinding
	}

	return selected, nil
}

func contractModes(modes []string) bool {
	return slices.Contains(modes, contract.JSONMediaType) || slices.Contains(modes, contract.ProtobufMediaType)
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
func (r *Remote) Invoke(ctx context.Context, request contract.Request) (contract.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, r.Config.Timeout)
	defer cancel()

	if err := ctx.Err(); err != nil {
		return contract.Response{}, err
	}

	binding := a2a.TransportProtocol(r.Transport)

	part, err := contract.EncodeRequest(request, binding)
	if err != nil || request.AgentID != r.Config.ID {
		return contract.Response{}, ErrAgentContract
	}

	media, err := contract.MediaType(binding)
	if err != nil {
		return contract.Response{}, ErrAgentContract
	}

	res, err := r.Client.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, part), Config: &a2a.SendMessageConfig{AcceptedOutputModes: []string{media}, ReturnImmediately: true}})
	if err != nil {
		if ctx.Err() != nil {
			return contract.Response{}, ctx.Err()
		}

		return contract.Response{}, fmt.Errorf("%w: %w", ErrAgentExecution, err)
	}

	if err := ctx.Err(); err != nil {
		if task, ok := res.(*a2a.Task); ok && task != nil && task.ID != "" {
			r.cancel(ctx, task.ID)
		}

		return contract.Response{}, err
	}

	if m, ok := res.(*a2a.Message); ok {
		parts, err := messageParts(m)
		return decodeResponse(parts, request, binding, err)
	}

	task, ok := res.(*a2a.Task)
	if !ok || task == nil || task.ID == "" {
		return contract.Response{}, ErrAgentContract
	}

	id := task.ID
	for polls := 0; ; polls++ {
		if task == nil || task.ID != id {
			return contract.Response{}, ErrAgentContract
		}

		switch task.Status.State {
		case a2a.TaskStateCompleted:
			parts, err := taskParts(task)
			return decodeResponse(parts, request, binding, err)
		case a2a.TaskStateFailed:
			return contract.Response{}, ErrAgentFailed
		case a2a.TaskStateCanceled:
			return contract.Response{}, ErrAgentCanceled
		case a2a.TaskStateRejected:
			return contract.Response{}, ErrAgentRejected
		case a2a.TaskStateInputRequired:
			return contract.Response{}, ErrAgentInputRequired
		case a2a.TaskStateAuthRequired:
			return contract.Response{}, ErrAgentAuthRequired
		case a2a.TaskStateSubmitted, a2a.TaskStateWorking:
		default:
			return contract.Response{}, ErrAgentContract
		}

		if polls >= r.Config.MaxPolls {
			r.cancel(ctx, id)
			return contract.Response{}, ErrTaskIncomplete
		}

		select {
		case <-ctx.Done():
			r.cancel(ctx, id)
			return contract.Response{}, ctx.Err()
		case <-time.After(r.Config.PollInterval):
		}

		task, err = r.Client.GetTask(ctx, &a2a.GetTaskRequest{ID: id})
		if err != nil {
			r.cancel(ctx, id)

			if ctx.Err() != nil {
				return contract.Response{}, ctx.Err()
			}

			return contract.Response{}, fmt.Errorf("%w: %w", ErrAgentExecution, err)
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

func decodeResponse(parts a2a.ContentParts, request contract.Request, binding a2a.TransportProtocol, err error) (contract.Response, error) {
	if err != nil {
		return contract.Response{}, err
	}

	response, err := contract.DecodeResponse(parts, request, binding)
	if err != nil {
		return contract.Response{}, fmt.Errorf("%w: %w", ErrAgentContract, err)
	}

	return response, nil
}

func messageParts(m *a2a.Message) (a2a.ContentParts, error) {
	if m == nil || m.Role != a2a.MessageRoleAgent {
		return nil, ErrUnsupportedOutput
	}

	return m.Parts, nil
}
func taskParts(t *a2a.Task) (a2a.ContentParts, error) {
	var parts a2a.ContentParts

	for _, a := range t.Artifacts {
		if a == nil {
			return nil, ErrUnsupportedOutput
		}

		parts = append(parts, a.Parts...)
	}

	if len(parts) == 0 && t.Status.Message != nil {
		return messageParts(t.Status.Message)
	}

	return parts, nil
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
