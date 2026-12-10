package ui_test

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestApprovalPagingWithZeroTranscriptRows(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.approval("bash", `{"command":"echo preview"}`)
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 80, Height: 1})
	view := d.model.View()
	if strings.TrimSpace(ansi.Strip(view.Content)) != "[y] allow once · [n] deny" || view.Cursor != nil {
		t.Fatalf("one-row approval view = %q, cursor = %+v", view.Content, view.Cursor)
	}
	d.key(tea.KeyPgDown, 0)
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 80, Height: 2})
	d.shows("? bash · needs approval", "[y] allow once · [n] deny")
}
