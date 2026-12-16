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
	d.hides("Skills")
	d.model, _ = d.model.Update(runCommand(t, lookup))
	d.shows("› /fold")
	d.hides("Skills", "/alpha", "/beta")
	for range 8 {
		d.key(tea.KeyDown, 0)
	}
	d.shows("Skills", "› /alpha")
	d.hides("/beta")
	d.key(tea.KeyUp, 0)
	d.shows("› /stats")
	d.hides("Skills")
	d.key(tea.KeyDown, 0)
	d.key(tea.KeyDown, 0)
	d.shows("› /beta")

	d.model, lookup = d.model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	d.shows("Skills", "› /alpha")
	d.hides("/beta", "/new")
	broaderLookup := d.key(tea.KeyBackspace, 0)
	d.shows("› /fold")
	d.hides("/alpha", "/beta")

	entries = []skill.Entry{{Name: "amber"}}
	narrowerResult := runCommand(t, lookup)
	entries = []skill.Entry{{Name: "alpha"}, {Name: "bravo"}}
	d.model, _ = d.model.Update(runCommand(t, broaderLookup))
	for range 9 {
		d.key(tea.KeyDown, 0)
	}
	d.shows("/alpha", "› /bravo")
	d.model, _ = d.model.Update(narrowerResult)
	d.shows("/alpha", "› /bravo")
	d.hides("/amber", "/beta")
	d.key(tea.KeyTab, 0)
	d.shows("› /bravo ")
	d.hides("Skills")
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
	for range 9 {
		d.key(tea.KeyDown, 0)
	}
	d.shows("› /alpha")
	d.model, _ = d.model.Update(runCommand(t, lookup))
	d.shows("skill lookup failed", "/aardvark", "› /alpha")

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
	checkRow("/new", column, "Start a new session")
	for range 9 {
		d.key(tea.KeyDown, 0)
	}
	checkRow("/alpha", column, "Project guide")
	checkRow("/beta", 0, "")
	d.key(tea.KeyDown, 0)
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
			return []skill.Entry{{Name: "zip"}, {Name: "new", Description: "Duplicate"}, {Name: "beta"}, {Name: "alpha"}}, nil
		},
	})
	initial := d.model.View().Cursor.Y
	d.typeText("/")
	d.shows("› /fold", "Choose a model", "Start a new session")
	d.hides("Duplicate", "/zip")
	if got := d.model.View().Cursor.Y; got != initial {
		t.Errorf("cursor row with menu = %d, want %d", got, initial)
	}
	for range 10 {
		d.key(tea.KeyDown, 0)
	}
	var menu []string
	for row := range strings.SplitSeq(ansi.Strip(d.model.View().Content), "\n") {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(row), "› "))
		if len(fields) > 0 && fields[0] != "/" && (strings.HasPrefix(fields[0], "/") || fields[0] == "Skills") {
			menu = append(menu, fields[0])
		}
	}
	if got, want := strings.Join(menu, " "), "/resume /stats Skills /alpha /beta /zip"; got != want {
		t.Errorf("completion rows = %q, want %q", got, want)
	}
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 40, Height: 3})
	d.shows("› /zip", "test-model")
	d.hides("Skills", "/alpha", "/beta")
	if got := d.model.View().Cursor.Y; got != 1 {
		t.Errorf("cursor row with one completion = %d, want 1", got)
	}
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 40, Height: 5})
	d.shows("/alpha", "/beta", "› /zip", "test-model")
	d.key(tea.KeyEnter, 0)
	d.shows("› /zip ")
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

func TestForkCompletion(t *testing.T) {
	t.Parallel()
	d, a := openSessionUI(t)
	d.typeText("/fo")
	d.shows("/fold", "/fork", "Fork before a user message")
	d.typeText("rk")
	d.hides("/fold")
	if got := strings.Count(d.model.View().Content, "/fork"); got != 2 {
		t.Errorf("exact draft and one completion should show /fork twice, got %d", got)
	}
	d.key(tea.KeyDown, 0)
	if cmd := d.key(tea.KeyEnter, 0); cmd != nil {
		t.Fatal("Enter on a navigated completion submitted it")
	}
	d.shows("› /fork ")
	d.runSessionCommand(d.key(tea.KeyEnter, 0))
	d.shows("No user messages to fork before.")
	if len(a.inputs) != 0 {
		t.Fatalf("fork was sent to the model: %+v", a.inputs)
	}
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
	d.typeText("/c")
	d.shows("› /current")
	release <- struct{}{}
	d.finishSessionCommand(oldResult)
	d.shows("› /current")
	d.hides("/old")

	d.key(tea.KeyBackspace, 0)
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
	d.typeText("/f")
	d.shows("/fresh-guide")
	d.model, _ = d.model.Update(oldResult)
	d.shows("/fresh-guide")
	d.hides("/original-guide")
}
