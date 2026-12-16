package ui

import (
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

func checkActivityLine(t *testing.T, m *model, want string) {
	t.Helper()
	if view := m.View().Content; !slices.Contains(strings.Split(view, "\n"), want) {
		t.Fatalf("expected activity line %q in %q", want, view)
	}
}

func checkNoIdleLine(t *testing.T, m *model) {
	t.Helper()
	if view := m.View().Content; slices.Contains(strings.Split(view, "\n"), "idle") {
		t.Fatalf("idle activity took up a row in %q", view)
	}
}

func TestTurnActivityTimer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newModel(t.Context(), historyAgent{}, FooterInfo{}, nil)
		checkNoIdleLine(t, m)
		firstTick := historySubmit(m, "test")
		checkActivityLine(t, m, "generating (0s · Ctrl+C to interrupt)")
		_, nextTick := m.Update(firstTick())
		checkActivityLine(t, m, "generating (1s · Ctrl+C to interrupt)")
		if nextTick == nil {
			t.Fatal("an active tick did not schedule another repaint")
		}

		time.Sleep(58 * time.Second)
		m.Update(agent.State{Activity: "running read"})
		checkActivityLine(t, m, "running read (59s · Ctrl+C to interrupt)")
		time.Sleep(time.Second)
		m.Update(agent.Ask{Kind: agent.Approval})
		checkActivityLine(t, m, "awaiting approval (1m00s · Ctrl+C to interrupt)")
		time.Sleep(65 * time.Second)
		historyKey(m, 'c', tea.ModCtrl)
		checkActivityLine(t, m, "running read · 2m05s")

		m.Update(agent.State{Activity: "idle"})
		checkNoIdleLine(t, m)
		stale := nextTick()
		if _, cmd := m.Update(stale); cmd != nil {
			t.Fatal("an idle tick scheduled another repaint")
		}
		m.Update(agent.Done{})
		historySubmit(m, "next")
		checkActivityLine(t, m, "generating (0s · Ctrl+C to interrupt)")
		if _, cmd := m.Update(stale); cmd != nil {
			t.Fatal("a tick from the previous turn scheduled another repaint")
		}
	})
}

func TestSkillActivityTimer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newModel(t.Context(), historyAgent{}, FooterInfo{}, historySkills{})
		lookup, ok := historySubmit(m, "/guide test")().(tea.BatchMsg)
		if !ok || len(lookup) != 2 {
			t.Fatal("expected skill lookup and activity tick commands")
		}
		checkActivityLine(t, m, "loading skill (0s · Ctrl+C to interrupt)")
		m.Update(lookup[1]())
		checkActivityLine(t, m, "loading skill (1s · Ctrl+C to interrupt)")
		m.Update(lookup[0]())
		checkActivityLine(t, m, "generating (1s · Ctrl+C to interrupt)")
		m.Update(agent.Done{})
		checkNoIdleLine(t, m)
	})
}
