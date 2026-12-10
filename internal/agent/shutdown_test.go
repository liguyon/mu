package agent_test

import (
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
)

func TestSessionShutdownClosesWriter(t *testing.T) {
	t.Parallel()
	first, pending, later := readCall("completed"), writeCall(), readCall("queued")
	f := newFixture(t, &scriptedModel{steps: []modelStep{reply("", first, pending, later)}}, 2)
	submit(t, f.agent, agent.Input{Text: "Review the note"})
	ask := awaitEvent[agent.Ask](t, f.agent)
	if ask.Kind != agent.Approval || ask.Call.ID != pending.ID {
		t.Fatalf("pending approval = %+v, want %s", ask, pending.ID)
	}

	// Simulate a terminal that has stopped receiving events while a turn is active.
	closed := make(chan error, 1)
	go func() { closed <- f.agent.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatalf("closing agent: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown blocked without an event reader")
	}
	resumed, err := session.Open(f.log.Directory())
	if err != nil {
		t.Fatalf("reopening session after agent shutdown: %v", err)
	}
	defer func() {
		if err := resumed.Close(); err != nil {
			t.Error(err)
		}
	}()
	checkUnpairedResults(t, fixture{log: resumed}, first, pending, later)
	events := resumed.Events()
	stop, ok := events[len(events)-1].(*core.Trace)
	if !ok || stop.Kind != "stop" || !strings.Contains(stop.Text, "interrupt") {
		t.Errorf("last persisted event = %+v, want interrupt stop trace", events[len(events)-1])
	}
}
