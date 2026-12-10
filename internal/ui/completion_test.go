package ui_test

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/ui"
)

func TestCompletionSelectionSurvivesResize(t *testing.T) {
	t.Parallel()
	d := openUIWithFooter(t, ui.FooterInfo{
		Model: "test-model",
		SkillNames: func() ([]string, error) {
			return []string{"zip", "new", "alpha", "beta"}, nil
		},
	})
	initial := d.model.View().Cursor.Y
	d.typeText("/")
	d.shows("/alpha", "/new")
	d.hides("/zip")
	if got := d.model.View().Cursor.Y; got != initial {
		t.Errorf("cursor row with menu = %d, want %d", got, initial)
	}
	for range 7 {
		d.key(tea.KeyDown, 0)
	}
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 40, Height: 5})
	d.shows("/zip", "idle", "test-model")
	d.hides("/alpha")
	d.key(tea.KeyEnter, 0)
	d.shows("› /zip")
	if len(d.agent.inputs) != 0 {
		t.Fatal("completion submitted the draft")
	}
}

func TestCompletionDismissalSurvivesCursorMovement(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("/re")
	d.shows("/reload", "/resume")
	d.key(tea.KeyEscape, 0)
	d.key(tea.KeyLeft, 0)
	d.key(tea.KeyRight, 0)
	d.hides("/reload", "/resume")
	d.typeText("s")
	d.shows("/resume")
	d.hides("/reload")
	d.key(tea.KeyEnter, tea.ModAlt)
	d.typeText("second line")
	d.key(tea.KeyUp, 0)
	d.typeText("X")
	d.shows("› /resX", "second line")
	d.hides("/resume")
}
