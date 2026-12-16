package delegation

import (
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

func TestFinalOutputContracts(t *testing.T) {
	final := &a2a.Task{ID: "task", Status: a2a.TaskStatus{
		State:   a2a.TaskStateCompleted,
		Message: a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart("final status")),
	}}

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
