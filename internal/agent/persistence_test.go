package agent_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type artifactWriteFailure struct {
	agent.Log
}

func (artifactWriteFailure) WriteArtifact(string, []byte) error {
	return errors.New("artifact storage unavailable")
}

func TestArtifactWriteFailureStopsBeforeNextCall(t *testing.T) {
	t.Parallel()
	write, pending := writeCall(), readCall("pending")
	model := &scriptedModel{steps: []modelStep{reply("", write, pending)}}
	f := newFixture(t, model, 2)
	f.agent = agent.New(model, artifactWriteFailure{f.log}, f.tools, agent.PromptPolicy{}, f.opts)

	submit(t, f.agent, agent.Input{Text: "Update the note"})
	answer(t, awaitEvent[agent.Ask](t, f.agent), write, agent.Answer{Allow: true})
	trace := awaitEvent[agent.Trace](t, f.agent)
	if trace.Kind != "stop" || !strings.Contains(trace.Text, "artifact storage unavailable") {
		t.Errorf("stop trace did not surface the artifact error: %#v", trace)
	}
	checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.PersistenceError, "artifact storage unavailable")
	got := results(f.log)
	if len(model.streamed) != 1 || len(got) != 2 {
		t.Fatalf("got %d model requests and %d results, want one request and two results", len(model.streamed), len(got))
	}
	for i, call := range []core.ToolCall{write, pending} {
		if got[i].CallID != call.ID || !got[i].IsError || got[i].ArtifactID != "" {
			t.Errorf("result for %s = %#v, want a synthetic error without an artifact", call.ID, got[i])
		}
	}
}
