package agent_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func lengthReply(content string, usage, generated int, calls ...core.ToolCall) modelStep {
	return func(_ context.Context, delta func(core.Delta)) (core.Completion, error) {
		if content != "" {
			delta(core.Delta{Content: content})
		}
		return core.Completion{
			FinishReason: "length",
			Content:      content,
			ToolCalls:    calls,
			Usage:        core.Usage{CompletionTokens: usage},
			Timings:      core.Timings{GeneratedTokens: generated},
		}, nil
	}
}

func TestLengthWithToolCalls(t *testing.T) {
	t.Parallel()
	const prose = "I'll update the note."
	calls := []core.ToolCall{
		writeCall(),
		{ID: "cut", Name: "write", Arguments: "{'path':'note.txt','content':'partial'"},
	}
	model := &scriptedModel{steps: []modelStep{lengthReply(prose, 41, 40, calls...), reply("I can split the update.")}}
	f := newFixture(t, model, 3)
	policy := &recordingPolicy{}
	f.agent = agent.New(model, f.log, f.tools, policy, f.opts)
	submit(t, f.agent, agent.Input{Text: "Update the note"})

	transcript := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	checkTurnAnswer(t, transcript.done, agent.TurnAnswer{Text: "I can split the update."})
	if len(policy.calls) != 0 || transcript.asks != 0 || len(transcript.repairs) != 0 {
		t.Errorf("truncated calls reached normal processing: policy=%v, asks=%d, repairs=%v", policy.calls, transcript.asks, transcript.repairs)
	}
	if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "before\n" {
		t.Errorf("truncated batch changed note.txt to %q", got)
	}
	if len(model.streamed) != 2 {
		t.Fatalf("got %d requests, want a generation and one recovery", len(model.streamed))
	}

	wantCalls := slices.Clone(calls)
	for i := range wantCalls {
		wantCalls[i].Arguments = "{}"
	}
	assistant := checkRecordedCalls(t, f, calls, wantCalls)
	if assistant.Content != prose {
		t.Errorf("assistant prose = %q, want %q", assistant.Content, prose)
	}
	checkReplayedBatch(t, model, assistant, results(f.log))
	if len(transcript.tools) != 2*len(calls) {
		t.Errorf("got %d tool events, want %d", len(transcript.tools), 2*len(calls))
	}
	for _, call := range calls {
		checkTruncatedResult(t, f, transcript, call, 41)
	}
}

func checkTruncatedResult(t *testing.T, f fixture, transcript turnTranscript, call core.ToolCall, tokens int) {
	t.Helper()
	logged := results(f.log)
	i := slices.IndexFunc(logged, func(result *core.ToolResult) bool { return result.CallID == call.ID })
	if i < 0 {
		t.Errorf("no result for truncated call %q", call.ID)
		return
	}
	result := logged[i]
	wantError := fmt.Sprintf("output cut off at %d tokens before the arguments were complete; split the content across smaller calls", tokens)
	firstLine, _, _ := strings.Cut(result.Text, "\n")
	if !result.IsError || firstLine != wantError {
		t.Errorf("result for %q = %#v, want error %q", call.ID, result, wantError)
	}
	ref := "@" + result.ArtifactID
	if result.ArtifactID == "" || !strings.Contains(result.Text, ref) {
		t.Errorf("result for %q has no artifact retrieval reference: %#v", call.ID, result)
		return
	}
	if got := readFile(t, f.log.ArtifactPath(result.ArtifactID)); got != call.Arguments {
		t.Errorf("artifact %s = %q, want exact argument fragment %q", ref, got, call.Arguments)
	}
	if !slices.ContainsFunc(transcript.tools, func(event agent.Event) bool {
		done, ok := event.(agent.ToolDone)
		return ok && done.CallID == call.ID && done.Outcome == core.ToolFailed && done.ArtifactID == result.ArtifactID && !done.Counted
	}) {
		t.Errorf("missing tool error event for %q referencing %s", call.ID, ref)
	}
	checkCutTrace(t, f, transcript, ref)
}

func checkCutTrace(t *testing.T, f fixture, transcript turnTranscript, detail string) {
	t.Helper()
	i := slices.IndexFunc(transcript.cuts, func(trace agent.Trace) bool {
		return strings.Contains(trace.Text, detail)
	})
	if i < 0 {
		t.Errorf("no emitted cut trace containing %q", detail)
		return
	}
	if !slices.ContainsFunc(f.log.Events(), func(event core.Event) bool {
		trace, ok := event.(*core.Trace)
		return ok && trace.Kind == "cut" && trace.Text == transcript.cuts[i].Text
	}) {
		t.Errorf("cut trace was not persisted: %#v", transcript.cuts[i])
	}
}

func TestConsecutiveToolCallTruncations(t *testing.T) {
	t.Parallel()
	first, second := readCall("cut-1"), readCall("cut-2")
	third, fourth := readCall("cut-3"), readCall("cut-4")
	normal := readCall("normal")
	model := &scriptedModel{steps: []modelStep{
		lengthReply("", 41, 0, first), lengthReply("", 0, 42, second),
		lengthReply("", 0, 0, third), reply("", normal), lengthReply("", 44, 0, fourth), reply("Recovered"),
	}}
	f := newFixture(t, model, 7)
	policy := &recordingPolicy{}
	f.agent = agent.New(model, f.log, f.tools, policy, f.opts)

	submit(t, f.agent, agent.Input{Text: "Read the note"})
	initial := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, initial.done, agent.RepeatedTruncation, string(agent.RepeatedTruncation))
	checkTruncatedResult(t, f, initial, first, 41)
	checkTruncatedResult(t, f, initial, second, 42)
	if len(model.streamed) != 2 || len(results(f.log)) != 2 {
		t.Fatalf("first turn made %d requests and recorded %d results, want two of each", len(model.streamed), len(results(f.log)))
	}

	submit(t, f.agent, agent.Input{Text: "Try again"})
	retry := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, retry.done, agent.ModelFinished, "model finished")
	checkTurnAnswer(t, retry.done, agent.TurnAnswer{Text: "Recovered"})
	checkTruncatedResult(t, f, retry, third, f.opts.Budget.Reserve)
	checkTruncatedResult(t, f, retry, fourth, 44)
	if len(model.streamed) != 6 || !slices.Equal(policy.calls, []core.ToolCall{normal}) {
		t.Errorf("both turns made %d requests, policy checked %v, want six requests and only the normal call checked", len(model.streamed), policy.calls)
	}
}

func TestLengthWithProse(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		content     string
		wantRecords int
	}{
		{name: "partial prose", content: "The next step is to", wantRecords: 1},
		{name: "no visible prose"},
		{name: "whitespace only", content: " \n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{steps: []modelStep{lengthReply(tc.content, 41, 0)}}
			f := newFixture(t, model, 2)
			submit(t, f.agent, agent.Input{Text: "Explain the note"})
			transcript := collectTurn(t, f, core.ToolCall{})

			checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
			checkTurnAnswer(t, transcript.done, agent.TurnAnswer{Text: tc.content, Truncated: true})
			checkCutTrace(t, f, transcript, "41 tokens")
			if len(model.streamed) != 1 || len(transcript.tools) != 0 || len(results(f.log)) != 0 {
				t.Errorf("got %d streams, %d tool events, and %d results, want one stream and no tool events or results",
					len(model.streamed), len(transcript.tools), len(results(f.log)))
			}
			if tc.wantRecords != 0 && transcript.prose != tc.content {
				t.Errorf("streamed prose = %q, want %q", transcript.prose, tc.content)
			}
			checkNonblankHistory(t, f.log.Events(), tc.wantRecords)
			for _, event := range f.log.Events() {
				if record, ok := event.(*core.Assistant); ok && record.Content != tc.content {
					t.Errorf("logged prose = %q, want %q", record.Content, tc.content)
				}
			}
		})
	}
}
