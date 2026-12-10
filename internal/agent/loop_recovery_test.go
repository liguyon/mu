package agent_test

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestRepeatedToolCalls(t *testing.T) {
	t.Parallel()
	first := core.ToolCall{ID: "a1", Name: "read", Arguments: `{"path":"note.txt","start_line":1}`}
	reordered := core.ToolCall{ID: "a2", Name: "read", Arguments: `{ "start_line": 1, "path": "note\u002etxt" }`}
	repaired := core.ToolCall{ID: "a3", Name: "read", Arguments: "{'path':'./note.txt','start_line':'1',}"}
	repeated := core.ToolCall{ID: "a4", Name: first.Name, Arguments: first.Arguments}
	recurrence := core.ToolCall{ID: "a5", Name: first.Name, Arguments: first.Arguments}
	newTurn := core.ToolCall{ID: "a6", Name: first.Name, Arguments: first.Arguments}
	other := core.ToolCall{ID: "b1", Name: "read", Arguments: `{"path":"other.txt","start_line":1}`}
	otherRepeat := core.ToolCall{ID: "b2", Name: other.Name, Arguments: other.Arguments}
	later := writeCall()

	cases := []struct {
		name        string
		batches     [][]core.ToolCall
		corrections []string
		executed    int
	}{
		{
			name:        "third identical and again in the same response",
			batches:     [][]core.ToolCall{{first, reordered}, {repaired, repeated}, {recurrence, later}},
			executed:    2,
			corrections: []string{repaired.ID, repeated.ID},
		},
		{
			name:        "fourth alternating then shifted recurrence",
			batches:     [][]core.ToolCall{{first, other}, {reordered, otherRepeat}, {recurrence, later}},
			executed:    3,
			corrections: []string{otherRepeat.ID},
		},
		{
			name:        "alternating within one response",
			batches:     [][]core.ToolCall{{first, other, reordered, otherRepeat}, {recurrence, later}},
			executed:    3,
			corrections: []string{otherRepeat.ID},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{}
			var calls []core.ToolCall
			for _, batch := range tc.batches {
				calls = append(calls, batch...)
				model.steps = append(model.steps, reply("", batch...))
			}
			model.steps = append(model.steps, reply("Unexpected continuation"))
			f := newFixture(t, model, 6)
			putFile(t, f.root, "other.txt", "other\n")
			policy := &recordingPolicy{}
			f.agent = agent.New(model, f.log, f.tools, policy, f.opts)
			submit(t, f.agent, agent.Input{Text: "Inspect the workspace"})

			transcript := collectTurn(t, f, core.ToolCall{})
			checkStop(t, f, transcript.done, agent.ToolLoop, "tool loop")
			if transcript.asks != 0 || !slices.Equal(policy.calls, calls[:tc.executed]) {
				t.Errorf("approval prompts = %d, policy checks = %v, want zero prompts and checks for %v",
					transcript.asks, policy.calls, calls[:tc.executed])
			}
			checkLoopResults(t, f, model, calls, tc.executed, tc.corrections, len(tc.batches)-1)
			if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "before\n" {
				t.Errorf("write after recurrence changed note.txt to %q", got)
			}

			if len(model.streamed) != len(tc.batches) {
				t.Fatalf("streams = %d, want %d", len(model.streamed), len(tc.batches))
			}
			model.steps = append(model.steps[:len(tc.batches)], reply("", newTurn), reply("Done"))
			submit(t, f.agent, agent.Input{Text: "Read the note again"})
			checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.ModelFinished, "model finished")
			got := results(f.log)
			if len(got) != len(calls)+1 || got[len(got)-1].CallID != newTurn.ID || got[len(got)-1].IsError {
				t.Errorf("new turn did not execute %q successfully: %v", newTurn.ID, got)
			}
		})
	}
}

func checkLoopResults(t *testing.T, f fixture, model *scriptedModel, calls []core.ToolCall, executed int, corrections []string, followup int) {
	t.Helper()
	var loggedIDs, wantIDs []string
	for _, event := range f.log.Events() {
		if message, ok := event.(*core.Assistant); ok {
			for _, call := range message.ToolCalls {
				loggedIDs = append(loggedIDs, call.ID)
			}
		}
	}
	for _, call := range calls {
		wantIDs = append(wantIDs, call.ID)
	}
	if !slices.Equal(loggedIDs, wantIDs) {
		t.Errorf("logged call IDs = %v, want %v", loggedIDs, wantIDs)
	}

	got := results(f.log)
	if len(got) != len(calls) {
		t.Fatalf("got %d results for %d recorded calls", len(got), len(calls))
	}
	for i, result := range got {
		if result.CallID != calls[i].ID || result.IsError != (i >= executed) {
			t.Errorf("result %d = %#v, want call %q with IsError=%t", i, result, calls[i].ID, i >= executed)
		}
		if !slices.Contains(corrections, result.CallID) {
			continue
		}
		checkFragments(t, strings.ToLower(result.Text), "repeat", "change")
		if len(model.streamed) <= followup || !slices.ContainsFunc(model.streamed[followup].Messages, func(message core.Message) bool {
			return message.Role == core.RoleTool && message.ToolCallID == result.CallID && message.Content == result.Text
		}) {
			t.Errorf("correction for %q missing from the next model request", result.CallID)
		}
	}
}

func TestEmptyResponseRecovery(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		reason         agent.StopReason
		steps          []modelStep
		retryStarts    []int
		cap            int
		assistantCount int
	}{
		{
			name: "empty then prose", steps: []modelStep{reply(""), reply("Recovered")},
			cap: 2, reason: agent.ModelFinished, retryStarts: []int{0}, assistantCount: 1,
		},
		{
			name: "empty then whitespace", steps: []modelStep{reply(""), reply(" \n\t")},
			cap: 3, reason: agent.EmptyResponse, retryStarts: []int{0},
		},
		{
			name: "native call resets the retry",
			steps: []modelStep{
				reply(" \n"), reply("", readCall("between-blanks")), reply(""), reply("Recovered"),
			},
			cap: 4, reason: agent.ModelFinished, retryStarts: []int{0, 2}, assistantCount: 2,
		},
		{
			name: "retry respects the iteration cap", steps: []modelStep{reply("")},
			cap: 1, reason: agent.IterationCap,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{steps: tc.steps}
			f := newFixture(t, model, tc.cap)
			submit(t, f.agent, agent.Input{Text: "Review the note"})
			checkStop(t, f, awaitEvent[agent.Done](t, f.agent), tc.reason, string(tc.reason))
			if len(model.streamed) != len(tc.steps) {
				t.Errorf("streams = %d, want %d", len(model.streamed), len(tc.steps))
			}
			for _, i := range tc.retryStarts {
				if len(model.streamed) <= i+1 || !reflect.DeepEqual(model.streamed[i], model.streamed[i+1]) {
					t.Errorf("retry after request %d did not send the same request", i+1)
				}
			}
			checkNonblankHistory(t, f.log.Events(), tc.assistantCount)
		})
	}
}

func checkNonblankHistory(t *testing.T, events []core.Event, want int) {
	t.Helper()
	var count int
	for _, event := range events {
		assistant, ok := event.(*core.Assistant)
		if !ok {
			continue
		}
		count++
		if strings.TrimSpace(assistant.Content) == "" && len(assistant.ToolCalls) == 0 {
			t.Error("blank completion was appended as an assistant message")
		}
	}
	if count != want {
		t.Errorf("logged assistant messages = %d, want %d", count, want)
	}
}

func TestToolCallAsPlainText(t *testing.T) {
	t.Parallel()
	const prose = `{"name":"write","arguments":{"path":"note.txt","content":"unexpected"}}`
	model := &scriptedModel{steps: []modelStep{reply(prose)}}
	f := newFixture(t, model, 2)
	submit(t, f.agent, agent.Input{Text: "Show me a tool call"})

	transcript := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	if transcript.prose != prose || transcript.asks != 0 || len(transcript.tools) != 0 || len(results(f.log)) != 0 {
		t.Errorf("plain text produced unexpected transcript or tool results: %#v", transcript)
	}
	assistant := checkRecordedCalls(t, f, nil, nil)
	if assistant.Content != prose || len(model.streamed) != 1 {
		t.Errorf("logged prose = %q, streams = %d, want one stream of %q", assistant.Content, len(model.streamed), prose)
	}
	if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "before\n" {
		t.Errorf("plain text changed note.txt to %q", got)
	}
}
