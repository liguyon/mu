package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

const alternateID = "org/模型 +?#  Q4"

func TestStartupModelPicker(t *testing.T) {
	t.Parallel()
	a := &startupTestAgent{}
	activations := 0
	var readied, checked string
	m := newStartupModel(t.Context(), "", "", Startup{
		Models: []ModelEntry{{ID: "first", Status: "unloaded"}, {ID: alternateID, Status: "loaded"}},
		Catalog: func(context.Context) ([]ModelEntry, error) {
			return []ModelEntry{{ID: "refreshed", Status: "loaded"}, {ID: alternateID, Status: "loading"}}, nil
		},
		WaitReady: func(_ context.Context, id string) error { readied = id; return nil },
		Check: func(_ context.Context, id string) (PreparedStartup, error) {
			checked = id
			return testPreparedStartup(a, &activations), nil
		},
	})
	checkStartupView(t, m, "› first · unloaded", alternateID+" · loaded")
	if cmd := m.update(firstStartupMessage(m.Init())); cmd != nil {
		t.Fatal("startup scheduled readiness without a selection")
	}
	m.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	checkStartupView(t, m, "Choose a model with /model")
	fetch := issueModelCommand(t, m, "/model")
	m.update(fetch())
	checkStartupView(t, m, "› refreshed · loaded")
	m.update(tea.KeyPressMsg{Code: tea.KeyDown})
	ready := m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	checkStartupView(t, m, loadingModel, alternateID)
	check := m.update(ready())
	checkStartupView(t, m, checkingModel, alternateID)
	m.update(m.update(check())())
	if readied != alternateID || checked != alternateID || activations != 1 {
		t.Fatalf("readied %q, checked %q, activations %d", readied, checked, activations)
	}
}

func TestModelPickerRefreshAndDraft(t *testing.T) {
	t.Parallel()
	m, a := newModelTest(t)
	calls := 0
	m.catalog = func(context.Context) ([]ModelEntry, error) {
		calls++
		if calls == 1 {
			return []ModelEntry{{ID: "first", Status: "unloaded"}, {ID: "current", Status: "loaded"}}, nil
		}
		return []ModelEntry{
			{ID: "one", Status: "loaded"},
			{ID: "two", Status: "loaded"},
			{ID: "three", Status: "loaded"},
			{ID: "漢字\x1b\n\t" + strings.Repeat("語", 32), Status: "loading"},
		}, nil
	}
	m.update(issueModelCommand(t, m, "/model")())
	checkStartupView(t, m, "› current · loaded · active")
	if cmd := m.update(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil || len(a.switches) != 0 {
		t.Fatal("the active ID scheduled a switch")
	}
	fetch := issueModelCommand(t, m, "/model")
	m.update(tea.PasteMsg{Content: "draft"})
	m.update(tea.KeyPressMsg{Code: tea.KeyLeft})
	m.update(fetch())
	m.update(tea.WindowSizeMsg{Width: 22, Height: 3})
	for range 3 {
		m.update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	view := m.View()
	checkStartupView(t, m, `› 漢字\x1b\n\t`)
	if view.Cursor != nil || strings.Contains(view.Content, "one ·") || !strings.Contains(view.Content, "…") {
		t.Fatalf("unexpected compact picker: %q, cursor %v", view.Content, view.Cursor)
	}
	for row := range strings.SplitSeq(view.Content, "\n") {
		if ansi.StringWidth(row) > 22 {
			t.Errorf("picker row exceeds the terminal width: %q", row)
		}
	}
	m.update(tea.PasteMsg{Content: "ignored"})
	m.update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if string(m.input.text) != "draft" || m.input.cursor != 4 || m.View().Cursor == nil || calls != 2 {
		t.Fatalf("restored draft %q at %d, catalog calls %d", m.input.text, m.input.cursor, calls)
	}
}

func TestDirectModelSwitchCarriesDraft(t *testing.T) {
	t.Parallel()
	m, a := newModelTest(t)
	before := &core.User{Text: "previous conversation"}
	m.transcript.replaceSession([]core.Event{before}, "")
	m.footer.metrics = agent.Metrics{UsedContext: new(1234)}
	m.update(issueModelCommand(t, m, "/model "+strings.ToUpper(alternateID))())
	checkStartupView(t, m, "Unknown model ID", "current alias")
	if len(a.switches) != 0 || !m.isEditing() || len(m.input.text) != 0 {
		t.Fatal("unknown ID changed the interaction or left the slash command in the composer")
	}

	switchCmd := m.update(issueModelCommand(t, m, "/model "+alternateID)())
	checkStartupView(t, m, "Preparing model · "+alternateID, "previous conversation", "current alias")
	m.update(tea.PasteMsg{Content: "new draft"})
	m.update(tea.KeyPressMsg{Code: tea.KeyLeft})
	m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	checkStartupView(t, m, "Model preparation is underway · "+alternateID)
	if len(a.inputs) != 0 || m.input.cursor != 8 {
		t.Fatalf("draft entered during switch: submissions %v, cursor %d", a.inputs, m.input.cursor)
	}
	a.err = errors.New("former writer cleanup failed")
	m.update(switchCmd())
	checkStartupView(t, m, "target alias", "former writer cleanup failed", "new draft")
	if strings.Contains(m.View().Content, "previous conversation") || m.footer.info.ModelID != alternateID ||
		m.footer.metrics.PromptCap != 24000 || m.footer.metrics.UsedContext != nil || m.input.cursor != 8 {
		t.Fatalf("incorrect committed switch: %q", m.View().Content)
	}
	m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(a.inputs) != 1 || a.inputs[0].Text != "new draft" || len(a.switches) != 1 || a.switches[0] != alternateID {
		t.Fatalf("switches %v, inputs %v", a.switches, a.inputs)
	}
}

func TestDiscardedModelCatalogResults(t *testing.T) {
	t.Parallel()
	m, a := newModelTest(t)
	first := issueModelCommand(t, m, "/model")
	m.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd := m.update(first()); cmd != nil || !m.isEditing() {
		t.Fatal("dismissed catalog result reopened the picker")
	}
	second := issueModelCommand(t, m, "/model "+alternateID)
	third := issueModelCommand(t, m, "/model current")
	if cmd := m.update(second()); cmd != nil {
		t.Fatal("replaced catalog result scheduled a switch")
	}
	m.update(third())
	m.catalog = func(context.Context) ([]ModelEntry, error) { return nil, errors.New("router unavailable") }
	m.update(issueModelCommand(t, m, "/model")())
	checkStartupView(t, m, "router unavailable")
	last := issueModelCommand(t, m, "/model "+alternateID)
	m.update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	if cmd := m.update(last()); cmd != nil || len(a.switches) != 0 {
		t.Fatal("catalog result scheduled a switch after quit")
	}
}

func TestModelSwitchFailureAndCancellation(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"failure", "cancel", "quit", "cancel after commit"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, a := newModelTest(t)
			a.err = errors.New("target preparation failed")
			a.outcome = agent.SessionOutcome{}
			m.transcript.replaceSession([]core.Event{&core.User{Text: "old conversation"}}, "")
			switchCmd := m.update(issueModelCommand(t, m, "/model "+alternateID)())
			switch name {
			case "cancel":
				m.update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
			case "cancel after commit":
				result, ok := switchCmd().(modelSwitchResult)
				if !ok {
					t.Fatal("switch command did not return a switch result")
				}
				m.update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
				result.outcome = testSwitchOutcome()
				m.update(result)
				checkStartupView(t, m, "target alias")
				return
			case "quit":
				a.outcome = testSwitchOutcome()
				late := switchCmd()
				m.update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
				m.update(late)
				checkStartupView(t, m, "current alias", "old conversation")
				return
			}
			m.update(tea.PasteMsg{Content: "keep me"})
			m.update(switchCmd())
			status := "target preparation failed"
			if name == "cancel" {
				status = "Model preparation canceled"
				if !errors.Is(a.ctxErr, context.Canceled) {
					t.Fatalf("switch context error = %v", a.ctxErr)
				}
			}
			checkStartupView(t, m, status, "current alias", "old conversation", "keep me")
		})
	}
}

func TestStartupAlternateModelDiscardsReplacedCheck(t *testing.T) {
	t.Parallel()
	a := &startupTestAgent{}
	activations := 0
	m := newStartupModel(t.Context(), "", "first", Startup{
		Catalog: func(context.Context) ([]ModelEntry, error) {
			return []ModelEntry{{ID: alternateID, Status: "loaded"}}, nil
		},
		WaitReady: func(context.Context, string) error { return nil },
		Check: func(ctx context.Context, id string) (PreparedStartup, error) {
			if id == "first" && ctx.Err() == nil {
				return PreparedStartup{}, errors.New("first model failed")
			}
			return testPreparedStartup(a, &activations), nil
		},
	})
	check := m.update(m.update(beginStartup{})())
	m.update(check())
	checkStartupView(t, m, "first model failed", retryModel)
	retry := m.update(m.update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})())
	ready := m.update(issueModelCommand(t, m, "/model "+alternateID)())
	if cmd := m.update(retry()); cmd != nil || activations != 0 {
		t.Fatal("replaced startup check activated the original candidate")
	}
	m.update(m.update(m.update(ready())())())
	if activations != 1 || m.startup != nil {
		t.Fatal("alternate startup candidate did not activate")
	}
}

func issueModelCommand(t *testing.T, m *model, command string) tea.Cmd {
	t.Helper()
	m.update(tea.PasteMsg{Content: command})
	cmd := m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("%q did not schedule a catalog lookup", command)
	}
	return cmd
}

type modelTestAgent struct {
	startupTestAgent
	err      error
	ctxErr   error
	switches []string
	outcome  agent.SessionOutcome
}

func (a *modelTestAgent) SwitchModel(ctx context.Context, id string) (agent.SessionOutcome, error) {
	a.ctxErr = ctx.Err()
	a.switches = append(a.switches, id)
	return a.outcome, a.err
}

func newModelTest(t *testing.T) (*model, *modelTestAgent) {
	t.Helper()
	a := &modelTestAgent{outcome: testSwitchOutcome()}
	m := newModel(t.Context(), a, FooterInfo{Model: "current alias", ModelID: "current"}, nil)
	m.catalog = func(context.Context) ([]ModelEntry, error) {
		return []ModelEntry{{ID: alternateID, Status: "unloaded"}, {ID: "current", Status: "loaded"}}, nil
	}
	return m, a
}

func testSwitchOutcome() agent.SessionOutcome {
	return agent.SessionOutcome{Committed: true, View: agent.SessionView{
		ModelID: alternateID, Model: "target alias", Wq: 24576, PromptCap: 24000, FoldTrigger: 22000,
	}}
}
