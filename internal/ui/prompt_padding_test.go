package ui_test

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestPromptVerticalPadding(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	const width = 32
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: width, Height: 20})
	d.typeText("first")
	d.key(tea.KeyEnter, tea.ModAlt)
	d.typeText("second")

	view := d.model.View()
	rows := strings.Split(view.Content, "\n")
	if len(rows) != 20 || view.Cursor == nil || view.Cursor.X != 7 || view.Cursor.Y < 2 || view.Cursor.Y+1 >= len(rows) {
		t.Fatalf("got %d rows and cursor %+v", len(rows), view.Cursor)
	}
	for i, want := range []string{"", " › first", " second", ""} {
		row := rows[view.Cursor.Y-2+i]
		if strings.TrimRight(ansi.Strip(row), " ") != want || ansi.StringWidth(row) != width || !strings.Contains(row, "48;5;236") {
			t.Errorf("want full-width prompt row %q with dark background, got %q", want, row)
		}
	}

	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: width, Height: 3})
	view = d.model.View()
	rows = strings.Split(view.Content, "\n")
	if len(rows) != 3 || view.Cursor == nil || view.Cursor.X != 7 || view.Cursor.Y != 2 || strings.TrimSpace(ansi.Strip(rows[2])) != "second" {
		t.Fatalf("compact view = %q, cursor = %+v", view.Content, view.Cursor)
	}
}
