package delegation

import (
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/ddtmachado/agent-routing-lab/internal/contract"
)

func TestFinalOutputContracts(t *testing.T) {
	final := &a2a.Task{ID: "task", Status: a2a.TaskStatus{
		State:   a2a.TaskStateCompleted,
		Message: a2a.NewMessage(a2a.MessageRoleAgent, &a2a.Part{Content: a2a.Data{Value: contract.Response{RequestID: "id", AgentID: "go", Message: "final status"}}, MediaType: contract.JSONMediaType}),
	}}

	request := contract.Request{RequestID: "id", AgentID: "go", Message: "request"}
	parts, err := taskParts(final)

	response, decodeErr := decodeResponse(parts, request, a2a.TransportProtocolJSONRPC, err)
	if decodeErr != nil || response.Message != "final status" {
		t.Fatalf("response=%+v error=%v", response, decodeErr)
	}

	for _, m := range []*a2a.Message{
		nil,
		a2a.NewMessage(a2a.MessageRoleUser, a2a.NewTextPart("not an agent")),
		a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(" ")),
		a2a.NewMessage(a2a.MessageRoleAgent, &a2a.Part{Content: a2a.Text("text"), MediaType: "image/png"}),
	} {
		parts, err := messageParts(m)
		if _, err := decodeResponse(parts, request, a2a.TransportProtocolJSONRPC, err); err == nil {
			t.Fatal("expected unsupported final output")
		}
	}

	final.Status.Message = nil

	final.History = []*a2a.Message{a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("old history"))}

	parts, err = taskParts(final)
	if _, err := decodeResponse(parts, request, a2a.TransportProtocolJSONRPC, err); err == nil {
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
