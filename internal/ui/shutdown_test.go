package ui

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

type shutdownAgent struct {
	events  chan agent.Event
	stopped chan struct{}
}

func (a *shutdownAgent) Events() <-chan agent.Event { return a.events }
func (*shutdownAgent) Submit(agent.Input) error     { return errors.New("unexpected turn") }
func (*shutdownAgent) Interrupt()                   {}

func (a *shutdownAgent) Stats(ctx context.Context, _ string) (agent.StatsReport, error) {
	close(a.events)
	<-ctx.Done()
	close(a.stopped)
	return agent.StatsReport{}, ctx.Err()
}

func (a *shutdownAgent) Close() error {
	<-a.stopped
	return nil
}

func TestClosedEventStreamShutsDownPendingWork(t *testing.T) {
	t.Parallel()
	a := &shutdownAgent{events: make(chan agent.Event), stopped: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		result <- run(a, FooterInfo{}, nil, tea.WithInput(strings.NewReader("/stats \r")), tea.WithOutput(io.Discard))
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal did not shut down")
	}
}
