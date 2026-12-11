package ui_test

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
)

func TestOneRowApprovalRequiresInspection(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	reply := d.approvalWithOptions("bash", `{"command":"echo preview\necho next"}`, true)
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 80, Height: 1})
	view := d.model.View()
	if !strings.Contains(view.Content, "[Enter] inspect") || strings.Contains(view.Content, "\n") || view.Cursor != nil {
		t.Fatalf("one-row approval view = %q, cursor = %+v", view.Content, view.Cursor)
	}
	d.hides("[y]", "[a]")
	d.key(tea.KeyPgDown, 0)
	d.typeText("ya")
	d.key(tea.KeyEnter, 0)
	d.shows("echo preview")
	d.key(tea.KeyPgDown, 0)
	d.shows("echo next")
	d.key(tea.KeyPgUp, 0)
	d.shows("echo preview")
	d.typeText("ya")
	select {
	case answer := <-reply:
		t.Fatalf("approval before reaching the decision view: %+v", answer)
	default:
	}
	d.key(tea.KeyEnter, 0)
	d.shows("[y] allow once", "[a] always", "[n] deny")
	d.typeText("y")
	checkReply(t, reply, agent.Answer{Allow: true})
}

func TestOneRowApprovalCanDenyWithoutInspection(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	reply := d.approval("bash", `{"command":"echo preview"}`)
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 4, Height: 1})
	d.typeText("n")
	d.typeText("界界x")
	view := d.model.View()
	if view.Cursor == nil || view.Cursor.Y != 0 || view.Cursor.X < 0 || view.Cursor.X >= 4 ||
		!strings.Contains(ansi.Strip(view.Content), "x") {
		t.Fatalf("one-row denial view = %q, cursor = %+v", view.Content, view.Cursor)
	}
	d.key(tea.KeyEnter, 0)
	checkReply(t, reply, agent.Answer{Reason: "界界x"})
}
