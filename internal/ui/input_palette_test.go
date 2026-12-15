package ui_test

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/ui"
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
	d.event(agent.UserRecorded{Display: "12345界\n\nlast"})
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
			const startupRows = 2 // Tool report and its separator.
			row := rows[startupRows+i]
			if i == 4 {
				row = rows[view.Cursor.Y]
			}
			if strings.TrimRight(ansi.Strip(row), " ") != want || ansi.StringWidth(row) != width || !strings.Contains(row, theme.sgr) {
				t.Errorf("want full-width row %q with background %s, got %q", want, theme.sgr, row)
			}
		}
	}
}

func TestPalettesPreserveLayout(t *testing.T) {
	t.Parallel()
	d := openUIWithFooter(t, ui.FooterInfo{Model: "test-model", PromptCap: 32768, FoldTrigger: 18432})
	d.typeText("earlier prompt")
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: "earlier prompt"})
	d.event(agent.Trace{Kind: "info", Text: "earlier trace"})
	d.event(agent.Done{Reason: agent.ModelFinished})
	d.typeText("/re")
	d.key(tea.KeyDown, 0)

	d.model, _ = d.model.Update(tea.BackgroundColorMsg{Color: color.Black})
	dark := d.model.View()
	d.model, _ = d.model.Update(tea.BackgroundColorMsg{Color: color.White})
	light := d.model.View()

	plain := ansi.Strip(dark.Content)
	if plain != ansi.Strip(light.Content) || dark.Cursor == nil || light.Cursor == nil ||
		dark.Cursor.X != light.Cursor.X || dark.Cursor.Y != light.Cursor.Y {
		t.Errorf("palette changed layout\ndark: %+v\nlight: %+v", dark, light)
	}
	if !strings.Contains(plain, "› /resume") {
		t.Errorf("selected completion has no plain-text marker in %q", plain)
	}
	if !strings.Contains(dark.Content, "38;5;3m") && !strings.Contains(dark.Content, "\x1b[33m") {
		t.Errorf("dark footer lacks fold tick color in %q", dark.Content)
	}
	if !strings.Contains(light.Content, "38;5;94") {
		t.Errorf("light footer lacks fold tick color in %q", light.Content)
	}
}
