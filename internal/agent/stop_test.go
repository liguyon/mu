package agent_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

func TestTurnStops(t *testing.T) {
	t.Parallel()
	promptCap := ctxmgr.NewBudget(16384).PromptCap
	lineRead := readCall("read-1")
	modelError := func(context.Context, func(core.Delta)) (core.Completion, error) {
		return core.Completion{}, errors.New("generation unavailable")
	}
	cases := []struct {
		name        string
		detail      string
		reason      agent.StopReason
		model       scriptedModel
		wantStreams int
		wantResults int
	}{
		{
			name: "exact prompt cap", reason: agent.ModelFinished, detail: "model finished",
			model: scriptedModel{promptCount: promptCap, steps: []modelStep{reply("Done")}}, wantStreams: 1,
		},
		{
			name: "over prompt cap", reason: agent.ContextFull, detail: fmt.Sprintf("context full: %d/%d", promptCap+1, promptCap),
			model: scriptedModel{promptCount: promptCap + 1},
		},
		{
			name: "iteration cap", reason: agent.IterationCap, detail: "iteration cap",
			model:       scriptedModel{steps: []modelStep{reply("", lineRead), reply("", readCall("read-2"))}},
			wantStreams: 2, wantResults: 2,
		},
		{
			name: "server error", reason: agent.ServerError, detail: "generation unavailable",
			model: scriptedModel{steps: []modelStep{modelError}}, wantStreams: 1,
		},
		{
			name: "render error", reason: agent.TokenCountError, detail: "render unavailable",
			model: scriptedModel{renderErr: errors.New("render unavailable")},
		},
		{
			name: "tokenize error", reason: agent.TokenCountError, detail: "tokenizer unavailable",
			model: scriptedModel{tokenErr: errors.New("tokenizer unavailable")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, &tc.model, 2)
			submit(t, f.agent, agent.Input{Text: "Review the note"})
			done := awaitEvent[agent.Done](t, f.agent)
			checkStop(t, f, done, tc.reason, tc.detail)
			if len(tc.model.streamed) != tc.wantStreams || len(results(f.log)) != tc.wantResults {
				t.Errorf("got %d streams and %d results, want %d streams and %d results",
					len(tc.model.streamed), len(results(f.log)), tc.wantStreams, tc.wantResults)
			}
		})
	}
}

func TestInterruptStreaming(t *testing.T) {
	t.Parallel()
	block := func(ctx context.Context, delta func(core.Delta)) (core.Completion, error) {
		delta(core.Delta{Content: "Partial"})
		<-ctx.Done()
		return core.Completion{}, ctx.Err()
	}
	firstCall := readCall("completed")
	model := &scriptedModel{steps: []modelStep{reply("", firstCall), block, reply("Next turn")}}
	f := newFixture(t, model, 3)

	f.agent.Interrupt()
	submit(t, f.agent, agent.Input{Text: "Review the note"})
	if delta := awaitEvent[agent.TextDelta](t, f.agent); delta.Text != "Partial" {
		t.Errorf("stream delta = %q, want Partial", delta.Text)
	}
	if err := f.agent.Submit(agent.Input{Text: "Reject this busy submission"}); err == nil {
		t.Error("Submit succeeded during streaming")
	}
	f.agent.Interrupt()
	checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.UserInterrupt, "interrupt")
	toolResults := results(f.log)
	if len(toolResults) != 1 || toolResults[0].CallID != firstCall.ID || toolResults[0].IsError {
		t.Errorf("completed read was lost or replaced after interrupt: %v", toolResults)
	}

	submit(t, f.agent, agent.Input{Text: "Try again"})
	checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.ModelFinished, "model finished")
	if len(model.streamed) != 3 {
		t.Fatalf("stream count after resubmission = %d, want 3", len(model.streamed))
	}
	for _, message := range model.streamed[2].Messages {
		if message.Content == "Reject this busy submission" {
			t.Error("busy submission entered the model history")
		}
	}
}

func TestInterruptApproval(t *testing.T) {
	t.Parallel()
	first, pending, later := readCall("completed"), writeCall(), readCall("not started")
	model := &scriptedModel{steps: []modelStep{reply("", first, pending, later)}}
	f := newFixture(t, model, 2)
	submit(t, f.agent, agent.Input{Text: "Update the note"})
	ask := awaitEvent[agent.Ask](t, f.agent)
	if ask.Kind != agent.Approval || ask.Call != pending {
		t.Errorf("prompt = %#v, want the pending write", ask)
	}
	f.agent.Interrupt()
	checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.UserInterrupt, "interrupt")
	checkUnpairedResults(t, f, first, pending, later)
	if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "before\n" {
		t.Errorf("note changed without approval: %q", got)
	}
}

func checkUnpairedResults(t *testing.T, f fixture, first, pending, later core.ToolCall) {
	t.Helper()
	toolResults := results(f.log)
	if len(toolResults) != 3 {
		t.Fatalf("got %d results, want one for each of the 3 calls", len(toolResults))
	}
	if got := toolResults[0]; got.CallID != first.ID || got.IsError || got.Text != "1: before\n" {
		t.Errorf("completed read result = %#v", got)
	}
	for i, call := range []core.ToolCall{pending, later} {
		got := toolResults[i+1]
		if got.CallID != call.ID || !got.IsError || !strings.Contains(got.Text, "interrupted before completion") {
			t.Errorf("result for %s = %#v, want synthetic interrupt error", call.ID, got)
		}
	}
}
