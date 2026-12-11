package ui_test

import (
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/skill"
	"github.com/liguyon/mu/internal/ui"
)

type testSkills struct {
	entries func() ([]skill.Entry, error)
	body    func(string) (string, string, error)
}

func (s testSkills) SkillEntries() ([]skill.Entry, error)          { return s.entries() }
func (s testSkills) SkillBody(name string) (string, string, error) { return s.body(name) }

func TestCompletionMatchesWhileLookupIsPending(t *testing.T) {
	t.Parallel()
	entries := []skill.Entry{{Name: "alpha"}, {Name: "beta"}}
	d := openUIWithSkills(t, ui.FooterInfo{}, testSkills{
		entries: func() ([]skill.Entry, error) { return entries, nil },
	})
	var lookup tea.Cmd
	d.model, lookup = d.model.Update(tea.PasteMsg{Content: "/"})
	d.shows("/new")
	d.model, _ = d.model.Update(runCommand(t, lookup))
	d.shows("› /alpha", "/beta")
	d.key(tea.KeyDown, 0)
	d.shows("› /beta")

	d.model, lookup = d.model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	d.shows("› /alpha")
	d.hides("/beta", "/new")
	broaderLookup := d.key(tea.KeyBackspace, 0)
	d.shows("› /alpha", "/beta", "/new")

	entries = []skill.Entry{{Name: "amber"}}
	narrowerResult := runCommand(t, lookup)
	entries = []skill.Entry{{Name: "alpha"}, {Name: "bravo"}}
	d.model, _ = d.model.Update(runCommand(t, broaderLookup))
	d.shows("› /alpha", "/bravo")
	d.model, _ = d.model.Update(narrowerResult)
	d.shows("› /alpha", "/bravo")
	d.hides("/amber", "/beta")
}

func TestCompletionRefreshPreservesSelection(t *testing.T) {
	t.Parallel()
	entries := []skill.Entry{{Name: "alpha"}, {Name: "amber"}}
	var lookupErr error
	d := openUIWithSkills(t, ui.FooterInfo{}, testSkills{
		entries: func() ([]skill.Entry, error) { return entries, lookupErr },
	})
	d.typeText("/")
	var lookup tea.Cmd
	d.model, lookup = d.model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	d.key(tea.KeyDown, 0)
	d.shows("› /amber")
	entries = []skill.Entry{{Name: "aardvark"}, {Name: "alpha"}, {Name: "amber"}}
	d.model, _ = d.model.Update(runCommand(t, lookup))
	d.shows("/aardvark", "› /amber")

	lookupErr = errors.New("skill lookup failed")
	entries = nil
	lookup = d.key(tea.KeyBackspace, 0)
	d.key(tea.KeyDown, 0)
	d.shows("› /alpha")
	d.model, _ = d.model.Update(runCommand(t, lookup))
	d.shows("skill lookup failed", "/aardvark", "› /alpha", "/amber")

	lookupErr = nil
	entries = []skill.Entry{{Name: "aardvark"}}
	d.model, lookup = d.model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	d.key(tea.KeyDown, 0)
	d.shows("› /alpha")
	d.model, _ = d.model.Update(runCommand(t, lookup))
	d.shows("› /aardvark")
	d.hides("/alpha", "/amber")
}

func TestCompletionDescriptionsAlign(t *testing.T) {
	t.Parallel()
	const widest = "/z漢漢漢"
	d := openUIWithSkills(t, ui.FooterInfo{}, testSkills{
		entries: func() ([]skill.Entry, error) {
			return []skill.Entry{
				{Name: "alpha", Description: "Project guide"},
				{Name: "beta"},
				{Name: "z漢漢漢", Description: "Wide name"},
			}, nil
		},
	})
	checkRow := func(label string, column int, wantDescription string) {
		t.Helper()
		view := ansi.Strip(d.model.View().Content)
		for row := range strings.SplitSeq(view, "\n") {
			labelStart := strings.TrimPrefix(strings.TrimLeft(row, " "), "› ")
			name, description, _ := strings.Cut(labelStart, " ")
			if name != label {
				continue
			}
			description = strings.TrimSpace(description)
			if wantDescription == "" {
				if description != "" {
					t.Errorf("row %q has an unexpected description", row)
				}
				return
			}
			before, _, _ := strings.Cut(labelStart, description)
			if description == "" || !strings.Contains(description, wantDescription) || ansi.StringWidth(before) != column {
				t.Errorf("row %q should contain description %q at offset %d from the name column", row, wantDescription, column)
			}
			return
		}
		t.Errorf("missing completion row %q", label)
	}

	d.typeText("/")
	d.hides(widest)
	column := ansi.StringWidth(widest) + 3
	checkRow("/alpha", column, "Project guide")
	checkRow("/beta", 0, "")
	checkRow("/new", column, "Start a new session")
	for range 7 {
		d.key(tea.KeyDown, 0)
	}
	checkRow(widest, column, "Wide name")
	d.typeText("a")
	checkRow("/alpha", ansi.StringWidth("/alpha")+3, "Project guide")
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 10, Height: 40})
	checkRow("/alpha", 0, "")
}

func TestCompletionSelectionSurvivesResize(t *testing.T) {
	t.Parallel()
	d := openUIWithSkills(t, ui.FooterInfo{Model: "test-model"}, testSkills{
		entries: func() ([]skill.Entry, error) {
			return []skill.Entry{{Name: "zip"}, {Name: "new"}, {Name: "alpha"}, {Name: "beta"}}, nil
		},
	})
	initial := d.model.View().Cursor.Y
	d.typeText("/")
	d.shows("› /alpha", "/new")
	d.hides("/zip")
	if got := d.model.View().Cursor.Y; got != initial {
		t.Errorf("cursor row with menu = %d, want %d", got, initial)
	}
	for range 7 {
		d.key(tea.KeyDown, 0)
	}
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 40, Height: 5})
	d.shows("› /zip", "idle", "test-model")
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

func TestLateCompletionKeepsCurrentMenu(t *testing.T) {
	t.Parallel()
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	var calls atomic.Int32
	d := openUIWithSkills(t, ui.FooterInfo{}, testSkills{
		entries: func() ([]skill.Entry, error) {
			if calls.Add(1) == 1 {
				close(started)
				<-release
				return []skill.Entry{{Name: "old"}}, nil
			}
			return []skill.Entry{{Name: "current"}}, nil
		},
	})
	var lookup tea.Cmd
	d.model, lookup = d.model.Update(tea.PasteMsg{Content: "/"})
	oldResult := make(chan tea.Msg, 1)
	go func() { oldResult <- lookup() }()
	awaitSignal(t, started, "completion lookup")

	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 42, Height: 12})
	d.key(tea.KeyLeft, 0)
	d.key(tea.KeyDelete, 0)
	d.hides("› /")
	d.typeText("/")
	d.shows("› /current")
	release <- struct{}{}
	d.finishSessionCommand(oldResult)
	d.shows("› /current")
	d.hides("/old")

	d.key(tea.KeyBackspace, 0)
	d.model, lookup = d.model.Update(tea.PasteMsg{Content: "/"})
	d.key(tea.KeyEscape, 0)
	d.model, _ = d.model.Update(runCommand(t, lookup))
	d.hides("/current")
}

func TestSessionChangeDiscardsPreviousSkillLookup(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	source := testSkills{entries: func() ([]skill.Entry, error) {
		return []skill.Entry{{Name: a.current.ID + "-guide"}}, nil
	}}
	d.model = ui.New(a, ui.FooterInfo{}, source)
	var lookup tea.Cmd
	d.model, lookup = d.model.Update(tea.PasteMsg{Content: "/"})
	oldResult := runCommand(t, lookup)

	d.key('c', tea.ModCtrl)
	d.model, _ = d.model.Update(tea.PasteMsg{Content: "/new "})
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.typeText("/")
	d.shows("/fresh-guide")
	d.model, _ = d.model.Update(oldResult)
	d.shows("/fresh-guide")
	d.hides("/original-guide")
}
