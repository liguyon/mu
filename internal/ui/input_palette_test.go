package ui_test

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
)

func TestInputPaletteRefreshesCachedRows(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	const width = 8
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: width, Height: 20})
	d.typeText("12345界")
	d.key(tea.KeyEnter, tea.ModAlt)
	d.key(tea.KeyEnter, tea.ModAlt)
	d.typeText("last")
	d.key(tea.KeyEnter, 0)
	d.event(agent.Done{Reason: agent.ModelFinished})

	for _, theme := range []struct {
		background color.Color
		sgr        string
	}{
		{nil, "48;5;236"},
		{color.White, "48;5;254"},
		{color.Black, "48;5;236"},
	} {
		if theme.background != nil {
			d.model, _ = d.model.Update(tea.BackgroundColorMsg{Color: theme.background})
		}
		view := d.model.View()
		if view.Cursor == nil {
			t.Fatal("expected a prompt cursor")
		}
		rows := strings.Split(view.Content, "\n")
		for i, want := range []string{"› 12345", "  界", "", "  last", " ›"} {
			row := rows[i]
			if i == 4 {
				row = rows[view.Cursor.Y]
			}
			if strings.TrimRight(ansi.Strip(row), " ") != want || ansi.StringWidth(row) != width || !strings.Contains(row, theme.sgr) {
				t.Errorf("want full-width row %q with background %s, got %q", want, theme.sgr, row)
			}
		}
	}
}
