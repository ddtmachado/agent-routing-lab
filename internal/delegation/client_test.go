package delegation_test

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
	"github.com/ddtmachado/agent-routing-lab/internal/delegation"
	"github.com/ddtmachado/agent-routing-lab/internal/demo"
)

type fakeClient struct {
	initial               a2a.SendMessageResult
	next                  *a2a.Task
	sendErr               error
	sends, polls, cancels int
}

func (f *fakeClient) SendMessage(context.Context, *a2a.SendMessageRequest) (a2a.SendMessageResult, error) { //nolint:ireturn // Implements the official A2A method signature.
	f.sends++
	return f.initial, f.sendErr
}
func (f *fakeClient) GetTask(context.Context, *a2a.GetTaskRequest) (*a2a.Task, error) {
	f.polls++
	return f.next, nil
}
func (f *fakeClient) CancelTask(context.Context, *a2a.CancelTaskRequest) (*a2a.Task, error) {
	f.cancels++
	return nil, errors.New("cancellation not acknowledged")
}
func task(state a2a.TaskState) *a2a.Task {
	return &a2a.Task{ID: "task", Status: a2a.TaskStatus{State: state}, Artifacts: []*a2a.Artifact{{Parts: a2a.ContentParts{responsePart("first second")}}}}
}

func responsePart(text string) *a2a.Part {
	p := a2a.NewDataPart(contract.Response{RequestID: "request-id", AgentID: "go", Message: text})
	p.MediaType = contract.JSONMediaType

	return p
}

func agentRequest(text string) contract.Request {
	return contract.Request{RequestID: "request-id", AgentID: "go", Message: text}
}

func TestTaskLifecycleAndNormalization(t *testing.T) {
	tests := []struct {
		name           string
		initial        a2a.SendMessageResult
		next           *a2a.Task
		sendErr        error
		want           string
		wantErr        error
		polls, cancels int
	}{
		{"direct", a2a.NewMessage(a2a.MessageRoleAgent, responsePart("answer")), nil, nil, "answer", nil, 0, 0},
		{"complete", task(a2a.TaskStateCompleted), nil, nil, "first second", nil, 0, 0},
		{"poll complete", task(a2a.TaskStateWorking), task(a2a.TaskStateCompleted), nil, "first second", nil, 1, 0},
		{"failed", task(a2a.TaskStateFailed), nil, nil, "", delegation.ErrAgentFailed, 0, 0},
		{"canceled", task(a2a.TaskStateCanceled), nil, nil, "", delegation.ErrAgentCanceled, 0, 0},
		{"rejected", task(a2a.TaskStateRejected), nil, nil, "", delegation.ErrAgentRejected, 0, 0},
		{"input", task(a2a.TaskStateInputRequired), nil, nil, "", delegation.ErrAgentInputRequired, 0, 0},
		{"auth", task(a2a.TaskStateAuthRequired), nil, nil, "", delegation.ErrAgentAuthRequired, 0, 0},
		{"unknown", task(a2a.TaskState("future")), nil, nil, "", delegation.ErrAgentContract, 0, 0},
		{"limit", task(a2a.TaskStateWorking), task(a2a.TaskStateWorking), nil, "", delegation.ErrTaskIncomplete, 2, 1},
		{"ambiguous send", nil, nil, errors.New("lost after dispatch"), "", delegation.ErrAgentExecution, 0, 0},
		{"invalid contract", a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewDataPart(map[string]string{"x": "y"})), nil, nil, "", delegation.ErrAgentContract, 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeClient{initial: tt.initial, next: tt.next, sendErr: tt.sendErr}
			r := &delegation.Remote{Client: f, Transport: "JSONRPC", Config: config.Agent{ID: "go", Timeout: time.Second, PollInterval: time.Millisecond, MaxPolls: 2}}

			response, err := r.Invoke(context.Background(), agentRequest("request"))
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error=%v want %v", err, tt.wantErr)
			}

			if tt.sendErr != nil && !errors.Is(err, tt.sendErr) {
				t.Fatalf("lost send cause: %v", err)
			}

			if response.Message != tt.want || f.sends != 1 || f.polls != tt.polls || f.cancels != tt.cancels {
				t.Fatalf("text=%q sends=%d polls=%d cancels=%d", response.Message, f.sends, f.polls, f.cancels)
			}
		})
	}
}

func TestExecutionErrorPreservesCause(t *testing.T) {
	cause := &url.Error{Op: "Post", URL: "http://agent", Err: errors.New("connection lost")}
	client := &fakeClient{sendErr: cause}
	remote := &delegation.Remote{Client: client, Transport: "JSONRPC", Config: config.Agent{ID: "go", Timeout: time.Second}}

	_, err := remote.Invoke(t.Context(), agentRequest("request"))
	err = fmt.Errorf("invoke specialist: %w", err)

	var got *url.Error
	if !errors.Is(err, delegation.ErrAgentExecution) || !errors.As(err, &got) || got != cause {
		t.Fatalf("classification or cause lost: %v", err)
	}
}

func TestTaskDeadlineAndCancellation(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "cancel"}[cancelled], func(t *testing.T) {
			f := &fakeClient{initial: task(a2a.TaskStateWorking), next: task(a2a.TaskStateWorking)}
			r := &delegation.Remote{Client: f, Transport: "JSONRPC", Config: config.Agent{ID: "go", Timeout: 5 * time.Millisecond, PollInterval: time.Second, MaxPolls: 10}}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if cancelled {
				r.Config.Timeout = time.Second

				stop := time.AfterFunc(time.Millisecond, cancel)
				defer stop.Stop()
			}

			_, err := r.Invoke(ctx, agentRequest("request"))

			want := context.DeadlineExceeded
			if cancelled {
				want = context.Canceled
			}

			if !errors.Is(err, want) || f.cancels != 1 || f.sends != 1 {
				t.Fatalf("error=%v cancels=%d sends=%d", err, f.cancels, f.sends)
			}
		})
	}
}

func TestAlreadyCanceledNeverDispatches(t *testing.T) {
	f := &fakeClient{}
	r := &delegation.Remote{Client: f, Config: config.Agent{Timeout: time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := r.Invoke(ctx, agentRequest("message")); !errors.Is(err, context.Canceled) || f.sends != 0 {
		t.Fatalf("err=%v sends=%d", err, f.sends)
	}
}

func TestCardValidationAndPreference(t *testing.T) {
	ac := config.Agent{Destinations: []string{"grpc://127.0.0.1:9081", "http://127.0.0.1:8081/invoke"}}

	tests := []struct {
		name    string
		change  func(*a2a.AgentCard)
		want    string
		wantErr error
	}{
		{"prefer gRPC", func(*a2a.AgentCard) {}, "GRPC", nil},
		{"JSON only", func(c *a2a.AgentCard) { c.SupportedInterfaces = c.SupportedInterfaces[:1] }, "JSONRPC", nil},
		{"gRPC lacks protobuf modes", func(c *a2a.AgentCard) {
			c.DefaultInputModes = []string{contract.JSONMediaType}
			c.DefaultOutputModes = []string{contract.JSONMediaType}
		}, "JSONRPC", nil},
		{"skill requires JSON", func(c *a2a.AgentCard) {
			c.Skills[0].InputModes = []string{contract.JSONMediaType}
			c.Skills[0].OutputModes = []string{contract.JSONMediaType}
		}, "JSONRPC", nil},
		{"untrusted destination", func(c *a2a.AgentCard) { c.SupportedInterfaces[0].URL = "http://127.0.0.1:9999/invoke" }, "", delegation.ErrUntrustedDestination},
		{"protocol", func(c *a2a.AgentCard) {
			for _, i := range c.SupportedInterfaces {
				i.ProtocolVersion = "0.3"
			}
		}, "", delegation.ErrUnsupportedBinding},
		{"capability", func(c *a2a.AgentCard) { c.DefaultOutputModes = []string{"image/png"} }, "", delegation.ErrInvalidAgentCard},
		{"auth", func(c *a2a.AgentCard) { c.SecurityRequirements = a2a.SecurityRequirementsOptions{{"unknown": nil}} }, "", delegation.ErrUnsupportedAgentAuth},
		{"extension", func(c *a2a.AgentCard) { c.Capabilities.Extensions = []a2a.AgentExtension{{Required: true}} }, "", delegation.ErrUnsupportedExtension},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := demo.Card("go", ac.Destinations[1], ac.Destinations[0])
			tt.change(c)

			got, err := delegation.Select(c, ac, true)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error=%v want %v", err, tt.wantErr)
			}

			if tt.want == "" {
				return
			}

			if err != nil || string(got.ProtocolBinding) != tt.want {
				t.Fatalf("result=%v error=%v", got, err)
			}
		})
	}
}
