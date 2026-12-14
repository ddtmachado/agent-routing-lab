package delegation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/ddtmachado/agent-routing-lab/internal/config"
	"github.com/ddtmachado/agent-routing-lab/internal/demo"
	"github.com/ddtmachado/agent-routing-lab/internal/fault"
)

type fakeClient struct {
	initial               a2a.SendMessageResult
	next                  *a2a.Task
	sendErr               error
	sends, polls, cancels int
}

func (f *fakeClient) SendMessage(context.Context, *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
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
	return &a2a.Task{ID: "task", Status: a2a.TaskStatus{State: state}, Artifacts: []*a2a.Artifact{{Parts: a2a.ContentParts{a2a.NewTextPart("first"), a2a.NewTextPart(" second")}}}}
}

func TestTaskLifecycleAndNormalization(t *testing.T) {
	tests := []struct {
		name           string
		initial        a2a.SendMessageResult
		next           *a2a.Task
		sendErr        error
		want, code     string
		polls, cancels int
	}{
		{"direct", a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("answer")), nil, nil, "answer", "", 0, 0},
		{"complete", task(a2a.TaskStateCompleted), nil, nil, "first second", "", 0, 0},
		{"poll complete", task(a2a.TaskStateWorking), task(a2a.TaskStateCompleted), nil, "first second", "", 1, 0},
		{"failed", task(a2a.TaskStateFailed), nil, nil, "", "agent_failed", 0, 0},
		{"canceled", task(a2a.TaskStateCanceled), nil, nil, "", "agent_canceled", 0, 0},
		{"rejected", task(a2a.TaskStateRejected), nil, nil, "", "agent_rejected", 0, 0},
		{"input", task(a2a.TaskStateInputRequired), nil, nil, "", "agent_input_required", 0, 0},
		{"auth", task(a2a.TaskStateAuthRequired), nil, nil, "", "agent_auth_required", 0, 0},
		{"unknown", task(a2a.TaskState("future")), nil, nil, "", "agent_contract", 0, 0},
		{"limit", task(a2a.TaskStateWorking), task(a2a.TaskStateWorking), nil, "", "task_incomplete", 2, 1},
		{"ambiguous send", nil, nil, errors.New("lost after dispatch"), "", "agent_execution", 0, 0},
		{"nontext", a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewDataPart(map[string]string{"x": "y"})), nil, nil, "", "unsupported_output", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeClient{initial: tt.initial, next: tt.next, sendErr: tt.sendErr}
			r := &Remote{Client: f, Config: config.Agent{Timeout: time.Second, PollInterval: time.Millisecond, MaxPolls: 2}}
			text, err := r.Invoke(context.Background(), "request")
			if tt.code != "" {
				var e *fault.Error
				if !errors.As(err, &e) || e.Code != tt.code {
					t.Fatalf("error=%v want %s", err, tt.code)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if text != tt.want || f.sends != 1 || f.polls != tt.polls || f.cancels != tt.cancels {
				t.Fatalf("text=%q sends=%d polls=%d cancels=%d", text, f.sends, f.polls, f.cancels)
			}
		})
	}
}

func TestTaskDeadlineAndCancellation(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "deadline", true: "cancel"}[cancelled], func(t *testing.T) {
			f := &fakeClient{initial: task(a2a.TaskStateWorking), next: task(a2a.TaskStateWorking)}
			r := &Remote{Client: f, Config: config.Agent{Timeout: 5 * time.Millisecond, PollInterval: time.Second, MaxPolls: 10}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if cancelled {
				r.Config.Timeout = time.Second
				stop := time.AfterFunc(time.Millisecond, cancel)
				defer stop.Stop()
			}
			_, err := r.Invoke(ctx, "request")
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
	r := &Remote{Client: f, Config: config.Agent{Timeout: time.Second}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Invoke(ctx, "message"); !errors.Is(err, context.Canceled) || f.sends != 0 {
		t.Fatalf("err=%v sends=%d", err, f.sends)
	}
}

func TestFinalOutputContracts(t *testing.T) {
	final := task(a2a.TaskStateCompleted)
	final.Artifacts = nil
	final.Status.Message = a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("final status"))
	text, err := taskText(final)
	if err != nil || text != "final status" {
		t.Fatalf("text=%q error=%v", text, err)
	}
	for _, m := range []*a2a.Message{
		nil,
		a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("not an agent")),
		a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(" ")),
		a2a.NewMessage(a2a.MessageRoleAgent, &a2a.Part{Content: a2a.Text("text"), MediaType: "image/png"}),
	} {
		if _, err := messageText(m); err == nil {
			t.Fatal("expected unsupported final output")
		}
	}
	final.Status.Message = nil
	final.History = []*a2a.Message{a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("old history"))}
	if _, err := taskText(final); err == nil {
		t.Fatal("history is not a final answer")
	}
}

func TestBearerRequirements(t *testing.T) {
	schemes := a2a.NamedSecuritySchemes{"token": a2a.HTTPAuthSecurityScheme{Scheme: "Bearer"}}
	reqs := a2a.SecurityRequirementsOptions{{"token": nil}}
	if authSupported(reqs, schemes, false) || !authSupported(reqs, schemes, true) {
		t.Fatal("bearer credential requirement not enforced")
	}
	if authSupported(a2a.SecurityRequirementsOptions{{"token": {"scope"}}}, schemes, true) {
		t.Fatal("scoped OAuth is not plain bearer")
	}
}

func TestCardValidationAndPreference(t *testing.T) {
	ac := config.Agent{Destinations: []string{"grpc://127.0.0.1:9081", "http://127.0.0.1:8081/invoke"}}
	tests := []struct {
		name   string
		change func(*a2a.AgentCard)
		want   string
	}{
		{"prefer gRPC", func(*a2a.AgentCard) {}, "GRPC"},
		{"JSON only", func(c *a2a.AgentCard) { c.SupportedInterfaces = c.SupportedInterfaces[:1] }, "JSONRPC"},
		{"untrusted destination", func(c *a2a.AgentCard) { c.SupportedInterfaces[0].URL = "http://127.0.0.1:9999/invoke" }, ""},
		{"protocol", func(c *a2a.AgentCard) {
			for _, i := range c.SupportedInterfaces {
				i.ProtocolVersion = "0.3"
			}
		}, ""},
		{"capability", func(c *a2a.AgentCard) { c.DefaultOutputModes = []string{"image/png"} }, ""},
		{"auth", func(c *a2a.AgentCard) { c.SecurityRequirements = a2a.SecurityRequirementsOptions{{"unknown": nil}} }, ""},
		{"extension", func(c *a2a.AgentCard) { c.Capabilities.Extensions = []a2a.AgentExtension{{Required: true}} }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := demo.Card("go", ac.Destinations[1], ac.Destinations[0])
			tt.change(c)
			got, err := Select(c, ac, true)
			if tt.want == "" {
				if err == nil {
					t.Fatal("expected rejection")
				}
				return
			}
			if err != nil || string(got.ProtocolBinding) != tt.want {
				t.Fatalf("result=%v error=%v", got, err)
			}
		})
	}
}
