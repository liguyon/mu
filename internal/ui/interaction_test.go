package ui_test

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ui"
)

func TestInterruptBeforeApproval(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	d.typeText("start a turn")
	d.key(tea.KeyEnter, 0)
	d.key('c', tea.ModCtrl)

	reply := make(chan agent.Answer, 1)
	d.event(agent.Ask{
		Kind: agent.Approval, Reply: reply,
		Call: core.ToolCall{ID: "late", Name: "bash", Arguments: `{"command":"echo late approval"}`},
	})
	d.hides("echo late approval", "Allow tool call?")
	d.typeText("y")
	select {
	case answer := <-reply:
		t.Errorf("late approval was answered: %+v", answer)
	default:
	}
	d.event(agent.Done{Reason: agent.UserInterrupt})
	d.typeText("next turn")
	d.key(tea.KeyEnter, 0)
	if len(d.agent.inputs) != 2 || d.agent.inputs[1].Text != "next turn" {
		t.Errorf("submitted inputs = %+v, want the initial and next turn", d.agent.inputs)
	}
}

type blockingOperationAgent struct {
	*sessionUIAgent
	started chan struct{}
	stopped chan struct{}
	release chan struct{}
}

func (a *blockingOperationAgent) waitOperation(ctx context.Context) error {
	close(a.started)
	<-ctx.Done()
	close(a.stopped)
	<-a.release
	return ctx.Err()
}

func (a *blockingOperationAgent) Resume(ctx context.Context, _ string) (agent.SessionOutcome, error) {
	return agent.SessionOutcome{}, a.waitOperation(ctx)
}

func (a *blockingOperationAgent) Stats(ctx context.Context, _ string) (agent.StatsReport, error) {
	return agent.StatsReport{}, a.waitOperation(ctx)
}

func (a *blockingOperationAgent) Fold(ctx context.Context) (agent.FoldReport, error) {
	return agent.FoldReport{}, a.waitOperation(ctx)
}

func TestInterruptPendingOperation(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"resume", "stats", "fold"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, base := openSessionUI(t)
			a := &blockingOperationAgent{
				sessionUIAgent: base, started: make(chan struct{}), stopped: make(chan struct{}),
				release: make(chan struct{}, 1),
			}
			t.Cleanup(func() {
				d.key('c', tea.ModCtrl)
				close(a.release)
			})
			d.model = ui.New(a, ui.FooterInfo{}, nil)
			d.pump = d.model.Init()
			d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
			if name == "resume" {
				d.openSessionPicker()
			} else {
				d.typeText("/" + name + " ")
			}
			cmd := d.key(tea.KeyEnter, 0)
			if cmd == nil {
				t.Fatal("operation did not start")
			}
			if name == "fold" {
				d.shows("folding")
				batch, ok := cmd().(tea.BatchMsg)
				if !ok || len(batch) != 2 {
					t.Fatal("expected fold and activity tick commands")
				}
				cmd = batch[0]
			}
			result := make(chan tea.Msg, 1)
			go func() { result <- cmd() }()
			awaitSignal(t, a.started, "start")
			d.key('c', tea.ModCtrl)
			d.key('c', tea.ModCtrl)
			awaitSignal(t, a.stopped, "cancellation")
			d.typeText("ignored keys")
			d.model, _ = d.model.Update(tea.PasteMsg{Content: "ignored paste"})
			if cmd := d.key('d', tea.ModCtrl); cmd != nil || a.interrupts != 1 {
				t.Fatalf("operation left pending state or was interrupted %d times", a.interrupts)
			}
			d.hides("ignored keys", "ignored paste")
			a.release <- struct{}{}
			d.finishSessionCommand(result)
			d.shows("context canceled")
			d.typeText("editable again")
			d.key(tea.KeyEnter, 0)
			if len(a.inputs) != 1 || a.inputs[0].Text != "editable again" {
				t.Errorf("submitted inputs = %+v, want a fresh draft", a.inputs)
			}
		})
	}
}

func awaitSignal(t *testing.T, signal <-chan struct{}, action string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", action)
	}
}
