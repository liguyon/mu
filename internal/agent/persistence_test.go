package agent_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

type stopTraceFailure struct {
	agent.Log
}

func (log stopTraceFailure) Append(event core.Event) error {
	if trace, ok := event.(*core.Trace); ok && trace.Kind == "stop" {
		return errors.New("stop trace storage unavailable")
	}
	return log.Log.Append(event)
}

func TestStopTraceFailureClearsTerminalAnswer(t *testing.T) {
	t.Parallel()
	const terminal = "The note is ready."
	model := &scriptedModel{steps: []modelStep{reply(terminal)}}
	f := newFixture(t, model, 2)
	f.agent = agent.New(model, stopTraceFailure{f.log}, f.tools, policy.PromptPolicy{}, f.opts)

	done, events := delegatedTurn(t, f.agent, "Summarize the note")
	if done.Reason != agent.PersistenceError || done.Answer != nil || done.Approval != nil {
		t.Errorf("Done = %+v, want persistence error without payloads", done)
	}
	if !slices.ContainsFunc(events, func(event agent.Event) bool {
		trace, ok := event.(agent.Trace)
		return ok && trace.Kind == "stop" && strings.Contains(trace.Text, "append stop trace: stop trace storage unavailable")
	}) {
		t.Errorf("missing stop trace with persistence error in %+v", events)
	}
	if !slices.ContainsFunc(f.log.Events(), func(event core.Event) bool {
		assistant, ok := event.(*core.Assistant)
		return ok && assistant.Content == terminal
	}) {
		t.Error("terminal assistant completion was not persisted")
	}
}

type artifactWriteFailure struct {
	agent.Log
}

func (artifactWriteFailure) WriteArtifact(string, []byte) error {
	return errors.New("artifact storage unavailable")
}

type repairTraceFailure struct {
	agent.Log
}

func (log repairTraceFailure) Append(event core.Event) error {
	if trace, ok := event.(*core.Trace); ok && trace.Kind == "repair" {
		return errors.New("repair trace storage unavailable")
	}
	return log.Log.Append(event)
}

func TestRepairTraceFailureStopsAndPairsCalls(t *testing.T) {
	t.Parallel()
	write := writeCall()
	write.Arguments = "{'path':'note.txt','content':'updated'}"
	pending := readCall("pending")
	model := &scriptedModel{steps: []modelStep{reply("", write, pending)}}
	f := newFixture(t, model, 2)
	policy := &recordingPolicy{}
	f.agent = agent.New(model, repairTraceFailure{f.log}, f.tools, policy, f.opts)

	submit(t, f.agent, agent.Input{Text: "Update the note"})
	transcript := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, transcript.done, agent.PersistenceError, "repair trace storage unavailable")
	if transcript.asks != 0 || len(transcript.repairs) != 0 || len(policy.calls) != 0 {
		t.Errorf("failed repair trace reached the transcript or policy: %#v, policy calls %#v", transcript, policy.calls)
	}
	got := results(f.log)
	if len(got) != 2 || got[0].CallID != write.ID || got[1].CallID != pending.ID ||
		!got[0].IsError || !got[1].IsError || got[0].ArtifactID != "" || got[1].ArtifactID != "" {
		t.Errorf("results = %#v, want synthetic errors for both calls without artifacts", got)
	}
}

func TestArtifactWriteFailureStopsBeforeNextCall(t *testing.T) {
	t.Parallel()
	write, pending := writeCall(), readCall("pending")
	model := &scriptedModel{steps: []modelStep{reply("", write, pending)}}
	f := newFixture(t, model, 2)
	f.agent = agent.New(model, artifactWriteFailure{f.log}, f.tools, policy.PromptPolicy{}, f.opts)

	submit(t, f.agent, agent.Input{Text: "Update the note"})
	answer(t, awaitEvent[agent.Ask](t, f.agent), write, agent.Answer{Allow: true})
	transcript := collectTurn(t, f)
	checkStop(t, f, transcript.done, agent.PersistenceError, "artifact storage unavailable")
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

func TestTruncatedArtifactWriteFailureLeavesNoUnansweredCalls(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{steps: []modelStep{lengthReply("", 41, 0, writeCall(), readCall("pending"))}}
	f := newFixture(t, model, 2)
	f.agent = agent.New(model, artifactWriteFailure{f.log}, f.tools, policy.PromptPolicy{}, f.opts)

	submit(t, f.agent, agent.Input{Text: "Update the note"})
	transcript := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, transcript.done, agent.PersistenceError, "artifact storage unavailable")
	checkNonblankHistory(t, f.log.Events(), 0)
	if len(model.streamed) != 1 || len(transcript.tools) != 0 || len(results(f.log)) != 0 {
		t.Errorf("got %d requests, %d tool events, and %d results; want one request and no calls or results",
			len(model.streamed), len(transcript.tools), len(results(f.log)))
	}
}

type userAppendFailure struct {
	agent.Log
}

func (log userAppendFailure) Append(event core.Event) error {
	if _, ok := event.(*core.User); ok {
		return errors.New("user storage unavailable")
	}
	return log.Log.Append(event)
}

func TestUserAppendFailureDoesNotPublishInput(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{}
	f := newFixture(t, model, 2)
	f.agent = agent.New(model, userAppendFailure{f.log}, f.tools, policy.PromptPolicy{}, f.opts)

	done, events := delegatedTurn(t, f.agent, "Summarize the note")
	if done.Reason != agent.PersistenceError {
		t.Fatalf("Done reason = %q, want persistence error", done.Reason)
	}
	for _, event := range events {
		switch event.(type) {
		case agent.UserRecorded, agent.TextDelta:
			t.Errorf("failed append published %v", event)
		}
	}
}
