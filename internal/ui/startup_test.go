package ui

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

const startupTestID = "org/model +?#&:Q4"

type startupTestAgent struct {
	events <-chan agent.Event
	inputs []agent.Input
	reads  int
}

func (a *startupTestAgent) Events() <-chan agent.Event {
	a.reads++
	return a.events
}

func (a *startupTestAgent) Submit(input agent.Input) error {
	a.inputs = append(a.inputs, input)
	return nil
}

func (*startupTestAgent) Interrupt() {}

func TestStartupPreservesDraftUntilExplicitSubmit(t *testing.T) {
	t.Parallel()
	a := &startupTestAgent{events: make(chan agent.Event, 1)}
	activations := 0
	m := newStartupModel(t.Context(), "", startupTestID, Startup{
		WaitReady: func(context.Context, string) error { return nil },
		Check: func(context.Context, string) (PreparedStartup, error) {
			return testPreparedStartup(a, &activations), nil
		},
	})
	init := m.Init()
	checkStartupView(t, m, "Loading model", startupTestID)
	readiness := m.update(firstStartupMessage(init))
	m.update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m.update(tea.PasteMsg{Content: " draft\non two lines"})
	m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	checkStartupView(t, m, "Model preparation is underway")

	check := m.update(readiness())
	checkStartupView(t, m, "Checking model", startupTestID)
	m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	result := check()
	if a.reads != 0 || activations != 0 || len(a.inputs) != 0 {
		t.Fatal("startup touched the agent before activation")
	}
	eventRead := m.update(result)
	checkStartupView(t, m, "test-model", "diagnostic from the model check")
	if eventRead == nil || a.reads != 1 || activations != 1 {
		t.Fatal("startup did not activate and subscribe to the agent")
	}
	const draft = "a draft\non two lines"
	if got := string(m.input.text); got != draft || len(a.inputs) != 0 {
		t.Fatalf("after activation draft = %q, submissions = %v", got, a.inputs)
	}
	m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(a.inputs) != 1 || a.inputs[0].Text != draft {
		t.Fatalf("submissions = %v; want exactly one submission of %q", a.inputs, draft)
	}
}

func TestStartupRetryDiscardsCanceledSuccess(t *testing.T) {
	t.Parallel()
	a := &startupTestAgent{}
	attempts, activations := 0, 0
	m := newStartupModel(t.Context(), "", startupTestID, Startup{
		WaitReady: func(context.Context, string) error {
			attempts++
			if attempts == 1 {
				return errors.New("router refused to load")
			}
			return nil
		},
		Check: func(context.Context, string) (PreparedStartup, error) {
			return testPreparedStartup(a, &activations), nil
		},
	})
	m.update(m.update(beginStartup{})())
	checkStartupView(t, m, "router refused to load", "Ctrl+R to retry", startupTestID)
	m.update(tea.PasteMsg{Content: "keep me"})
	check := m.update(m.update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})())
	m.Update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})
	checkStartupView(t, m, "Checking model (", "· Ctrl+C to interrupt)")
	canceled := m.startup.attempt
	m.update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	if canceled.ctx.Err() == nil {
		t.Fatal("Ctrl+C did not cancel model preparation")
	}
	checkStartupView(t, m, "Model preparation canceled", "Ctrl+R to retry")
	current := m.update(m.update(tea.KeyPressMsg{Code: 'r', Mod: tea.ModCtrl})())
	if cmd := m.update(check()); cmd != nil || activations != 0 {
		t.Fatal("late success activated a canceled session")
	}
	checkStartupView(t, m, "Checking model", startupTestID)
	m.update(current())
	if activations != 1 || attempts != 3 || string(m.input.text) != "keep me" {
		t.Fatalf("activations = %d, attempts = %d, draft = %q", activations, attempts, m.input.text)
	}
}

func TestStartupQuitCancelsPreparation(t *testing.T) {
	t.Parallel()
	for _, slash := range []bool{false, true} {
		a := &startupTestAgent{}
		activations := 0
		m := newStartupModel(t.Context(), "", startupTestID, Startup{
			WaitReady: func(context.Context, string) error { return nil },
			Check: func(context.Context, string) (PreparedStartup, error) {
				return testPreparedStartup(a, &activations), nil
			},
		})
		check := m.update(m.update(beginStartup{})())
		attempt := m.startup.attempt
		key := tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl}
		if slash {
			m.update(tea.PasteMsg{Content: "/quit"})
			key = tea.KeyPressMsg{Code: tea.KeyEnter}
		}
		quit := m.update(key)
		if quit == nil {
			t.Fatal("quit did not return a command")
		}
		if _, ok := quit().(tea.QuitMsg); !ok || attempt.ctx.Err() == nil {
			t.Fatal("quit did not cancel startup and request program exit")
		}
		m.update(check())
		if activations != 0 || m.agent != nil {
			t.Fatal("activation ran after quit")
		}
	}
}

func TestStartupDrawsBeforeReadiness(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var drew atomic.Bool
	ready := make(chan bool, 1)
	m := newStartupModel(ctx, "", startupTestID, Startup{WaitReady: func(ctx context.Context, _ string) error {
		ready <- drew.Load()
		<-ctx.Done()
		return ctx.Err()
	}})
	observed := &startupViewObserver{model: m, drew: &drew}
	p := tea.NewProgram(observed, tea.WithContext(ctx), tea.WithInput(nil), tea.WithOutput(io.Discard))
	done := make(chan error, 1)
	go func() {
		_, err := p.Run()
		done <- err
	}()
	select {
	case first := <-ready:
		if !first {
			t.Error("readiness ran before the initial loading view")
		}
	case <-ctx.Done():
		t.Fatal("readiness command did not run")
	}
	p.Quit()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRunModelQuitsWithoutAnActiveAgent(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	m := newStartupModel(ctx, "", startupTestID, Startup{WaitReady: func(ctx context.Context, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	if err := runModel(m, cancel, tea.WithInput(strings.NewReader("/quit\r")), tea.WithOutput(io.Discard)); err != nil {
		t.Fatal(err)
	}
	if m.agent != nil {
		t.Fatal("terminal activated an agent before quitting")
	}
}

type startupViewObserver struct {
	*model
	drew *atomic.Bool
}

func (o *startupViewObserver) View() tea.View {
	view := o.model.View()
	if strings.Contains(view.Content, "Loading model") && strings.Contains(view.Content, startupTestID) {
		o.drew.Store(true)
	}
	return view
}

func (o *startupViewObserver) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := o.model.Update(msg)
	return o, cmd
}

func testPreparedStartup(a *startupTestAgent, activations *int) PreparedStartup {
	return PreparedStartup{
		Diagnostics: "diagnostic from the model check\n",
		Activate: func(context.Context) (Agent, FooterInfo, SkillSource, error) {
			(*activations)++
			return a, FooterInfo{Model: "test-model", Wq: 16384, PromptCap: 14000}, nil, nil
		},
	}
}

func checkStartupView(t *testing.T, m *model, parts ...string) {
	t.Helper()
	view := m.View().Content
	for _, part := range parts {
		if !strings.Contains(view, part) {
			t.Errorf("startup view lacks %q:\n%s", part, view)
		}
	}
}

func firstStartupMessage(init tea.Cmd) tea.Msg {
	msg := init()
	if batch, ok := msg.(tea.BatchMsg); ok {
		return batch[0]()
	}
	return msg
}
