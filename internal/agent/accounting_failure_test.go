package agent_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

type cutTraceFailure struct {
	agent.Log
}

func (log cutTraceFailure) Append(event core.Event) error {
	if trace, ok := event.(*core.Trace); ok && trace.Kind == "cut" {
		return errors.New("cut trace storage unavailable")
	}
	return log.Log.Append(event)
}

func TestCutTraceFailureKeepsRecordedResult(t *testing.T) {
	t.Parallel()
	read, pending := readCall("clipped"), readCall("pending")
	model := &scriptedModel{steps: []modelStep{reply("", read, pending)}}
	f := newFixture(t, model, 2)
	putFile(t, f.root, "note.txt", strings.Repeat("Long output line\n", f.opts.Budget.PerResultCap))
	f.agent = agent.New(model, cutTraceFailure{f.log}, f.tools, policy.PromptPolicy{}, f.opts)

	submit(t, f.agent, agent.Input{Text: "Read the note"})
	transcript := collectTurn(t, f)
	checkStop(t, f, transcript.done, agent.PersistenceError, "cut trace storage unavailable")
	replayed := reopenSession(t, f.log)
	got := results(replayed)
	if len(got) != 2 || got[0].CallID != read.ID || got[0].IsError || got[0].Truncation == "" ||
		got[1].CallID != pending.ID || !got[1].IsError {
		t.Fatalf("results = %+v, want the clipped result and a synthetic error for the pending call", got)
	}
	if len(transcript.cuts) != 0 || len(model.streamed) != 1 {
		t.Errorf("got %d live cuts and %d model requests, want zero cuts and one request", len(transcript.cuts), len(model.streamed))
	}
	checkReplayedTraces(t, replayed, "cut", transcript.cuts)
}

type overwriteMeterFailure struct {
	*scriptedModel
}

func (m overwriteMeterFailure) Tokenize(ctx context.Context, text string) ([]core.Piece, error) {
	if strings.HasPrefix(text, "Overwrite file") {
		return nil, errors.New("result metering unavailable")
	}
	return m.scriptedModel.Tokenize(ctx, text)
}

func TestOverwriteWarningSurvivesResultMeterFailure(t *testing.T) {
	t.Parallel()
	write := writeCall()
	model := overwriteMeterFailure{&scriptedModel{steps: []modelStep{reply("", write)}}}
	f := newFixture(t, model, 2)

	submit(t, f.agent, agent.Input{Text: "Update the note"})
	transcript := collectTurn(t, f, write)
	checkStop(t, f, transcript.done, agent.TokenCountError, "result metering unavailable")
	if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "after\n" {
		t.Errorf("file content = %q, want the new content", got)
	}
	if len(transcript.warnings) != 1 {
		t.Fatalf("live warnings = %v, want one overwrite warning", transcript.warnings)
	}
	checkSummaryParts(t, transcript.warnings[0].Text, write.ID, "overwrote", "note.txt")
	replayed := reopenSession(t, f.log)
	checkReplayedTraces(t, replayed, "warn", transcript.warnings)
	got := results(replayed)
	if len(got) != 1 || got[0].CallID != write.ID || !got[0].IsError {
		t.Errorf("results = %+v, want a synthetic error paired with the write", got)
	}
}
