package agent_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

type reasoningModel struct {
	*scriptedModel
	count func(string) (int, error)
}

func (m reasoningModel) TokenizeReasoning(ctx context.Context, text string) ([]core.Piece, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n, err := m.count(text)
	return make([]core.Piece, n), err
}

func configureReasoning(f fixture, model agent.Model, budget *int) fixture {
	f.opts.Params.ReasoningBudget = budget
	f.agent = agent.New(model, f.log, f.tools, agent.PromptPolicy{}, f.opts)
	return f
}

func TestReasoningProgressAndHistory(t *testing.T) {
	t.Parallel()
	first, second := "private ", "thought"
	call := readCall("kept-read")
	script := &scriptedModel{steps: []modelStep{
		reasoningReply([]string{first, second}, "Reading", call),
		reasoningReply([]string{"second thought"}, "Read done"),
		reply("Follow-up done"),
	}}
	model := reasoningModel{script, func(text string) (int, error) {
		// Isolated pieces add up to six tokens. The joined prefix uses five.
		return map[string]int{first: 3, second: 3, first + second: 5, "second thought": 2}[text], nil
	}}
	budget := 4
	f := configureReasoning(newFixture(t, model, 3), model, &budget)
	submit(t, f.agent, agent.Input{Text: "Read a note"})
	turn := collectTurn(t, f)
	checkStop(t, f, turn.done, agent.ModelFinished, "model finished")
	want := []agent.ReasoningProgress{
		{Text: first, Tokens: 3, Budget: 4},
		{Text: second, Tokens: 5, Budget: 4},
		{Text: "second thought", Tokens: 2, Budget: 4},
	}
	if !slices.Equal(turn.reasoning, want) || turn.prose != "ReadingRead done" {
		t.Errorf("reasoning = %#v and prose = %q, want %#v and both answers", turn.reasoning, turn.prose, want)
	}
	submit(t, f.agent, agent.Input{Text: "Follow up"})
	checkStop(t, f, collectTurn(t, f).done, agent.ModelFinished, "model finished")
	if len(script.streamed) != 3 || len(results(reopenSession(t, f.log))) != 1 {
		t.Fatal("wanted a completed tool call and all three requests")
	}
	checkReasoningHistory(t, f, script.rendered, []string{first, second})
	checkReasoningHistory(t, f, script.streamed, []string{first, second})
}

func reasoningReply(fragments []string, text string, calls ...core.ToolCall) modelStep {
	return func(ctx context.Context, emit func(core.Delta)) (core.Completion, error) {
		for _, fragment := range fragments {
			emit(core.Delta{Reasoning: fragment})
		}
		return reply(text, calls...)(ctx, emit)
	}
}

func TestReasoningOverrunCancelsAndDiscardsCompletion(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name           string
		budget, tokens int
	}{
		{name: "above exact limit", budget: 4, tokens: 6},
		{name: "above fractional limit", budget: 3, tokens: 4},
		{name: "explicit zero budget", budget: 0, tokens: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			const draft, hidden = "discard this prose", "discard this reasoning"
			read := readCall("kept-read")
			write := writeCall()
			canceled := make(chan bool, 1)
			model := reasoningModel{&scriptedModel{steps: []modelStep{
				reply("keep this prose", read),
				overrunReply(draft, hidden, write, canceled),
				reply("recovered"),
			}}, func(string) (int, error) { return tt.tokens, nil }}
			f := configureReasoning(newFixture(t, model, 3), model, &tt.budget)
			submit(t, f.agent, agent.Input{Text: "Inspect the file"})
			turn := collectTurn(t, f, write)
			checkStop(t, f, turn.done, agent.ReasoningOverrun, "reasoning overrun")
			if !<-canceled {
				t.Error("active stream was never canceled")
			}
			if turn.asks != 0 || !turn.idle || len(model.streamed) != 2 {
				t.Errorf("asks = %d, idle = %t, requests = %d; want no ask, idle, and two requests",
					turn.asks, turn.idle, len(model.streamed))
			}
			checkOverrunHistory(t, f, turn.stops, read, tt.tokens, tt.budget)
			if len(model.streamed) != 2 {
				t.Fatal("cannot verify recovery after an unexpected request")
			}
			submit(t, f.agent, agent.Input{Text: "Try again"})
			checkStop(t, f, collectTurn(t, f).done, agent.ModelFinished, "model finished")
			checkReasoningHistory(t, f, model.streamed, []string{draft, hidden, write.ID})
		})
	}
}

func overrunReply(prose, reasoning string, call core.ToolCall, canceled chan<- bool) modelStep {
	return func(ctx context.Context, emit func(core.Delta)) (core.Completion, error) {
		emit(core.Delta{Content: prose})
		emit(core.Delta{Reasoning: reasoning})
		select {
		case <-ctx.Done():
			canceled <- true
		case <-time.After(300 * time.Millisecond):
			canceled <- false
		}
		// Even a model that returns partial output on cancellation cannot commit it.
		return core.Completion{Content: prose, ToolCalls: []core.ToolCall{call}}, nil
	}
}

func checkOverrunHistory(t *testing.T, f fixture, stops []agent.Trace, read core.ToolCall, tokens, budget int) {
	t.Helper()
	if len(stops) != 1 {
		t.Errorf("live stop traces = %v, want exactly one", stops)
	} else {
		checkSummaryParts(t, stops[0].Text, "reasoning overrun", strconv.Itoa(tokens), strconv.Itoa(budget))
	}
	replay := reopenSession(t, f.log)
	checkReplayedTraces(t, replay, "stop", stops)
	got := results(replay)
	if len(got) != 1 || got[0].CallID != read.ID || got[0].IsError {
		t.Errorf("replayed results = %+v, want only the earlier completed read", got)
	}
	if text := readFile(t, filepath.Join(f.root, "note.txt")); text != "before\n" {
		t.Errorf("discarded tool call changed the note to %q", text)
	}
	if artifacts, err := os.ReadDir(filepath.Dir(f.log.ArtifactPath("a1"))); err != nil || len(artifacts) != 0 {
		t.Errorf("artifacts = %v, %v; want an empty artifact directory", artifacts, err)
	}
}

func TestReasoningOffAndMeterFailure(t *testing.T) {
	t.Parallel()
	const hidden = "private reasoning"
	for _, tt := range []struct {
		name   string
		budget *int
		want   agent.StopReason
	}{
		{name: "off", want: agent.ModelFinished},
		{name: "meter failure", budget: new(4), want: agent.TokenCountError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			model := reasoningModel{&scriptedModel{steps: []modelStep{reasoningReply([]string{hidden}, "Public answer")}},
				func(text string) (int, error) {
					return 0, errors.New("tokenizer echoed input: " + text)
				}}
			f := configureReasoning(newFixture(t, model, 2), model, tt.budget)
			submit(t, f.agent, agent.Input{Text: "Answer"})
			turn := collectTurn(t, f)
			checkStop(t, f, turn.done, tt.want, string(tt.want))
			if len(turn.reasoning) != 0 {
				t.Errorf("reasoning progress = %v, want no progress", turn.reasoning)
			}
			forbidden := []string{hidden}
			if tt.budget != nil {
				forbidden = append(forbidden, "Public answer")
			} else if turn.prose != "Public answer" {
				t.Errorf("prose = %q, want the normal answer in off mode", turn.prose)
			}
			checkReasoningHistory(t, f, model.streamed, forbidden)
		})
	}
}

func checkReasoningHistory(t *testing.T, f fixture, requests []core.Request, forbidden []string) {
	t.Helper()
	replay := reopenSession(t, f.log)
	path := filepath.Join(filepath.Dir(filepath.Dir(f.log.ArtifactPath("a1"))), "events.jsonl")
	raw := readFile(t, path)
	requests = append(slices.Clone(requests), ctxmgr.Compile(replay.Events()))
	for _, text := range forbidden {
		if strings.Contains(raw, text) {
			t.Errorf("session log contains transient text %q", text)
		}
		for i, req := range requests {
			if strings.Contains(fmt.Sprint(req.Messages), text) {
				t.Errorf("request %d includes transient text %q: %+v", i, text, req.Messages)
			}
		}
	}
}
