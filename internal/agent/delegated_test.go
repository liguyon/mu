package agent_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/tool"
)

const delegatedExplanation = "The current workspace policy requires approval for this tool call."

func TestDelegatedTerminalAnswer(t *testing.T) {
	t.Parallel()
	const beforeTool = "I'll read the note."
	const streamed = "The note is ready."
	const terminal = " The note says before.\n"
	final := func(_ context.Context, delta func(core.Delta)) (core.Completion, error) {
		delta(core.Delta{Content: streamed})
		return core.Completion{Content: terminal}, nil
	}
	model := &scriptedModel{steps: []modelStep{reply(beforeTool, readCall("read")), final}}
	f := newFixture(t, model, 2)

	done, events := delegatedTurn(t, f.agent, "Read the note")
	checkStop(t, f, done, agent.ModelFinished, "model finished")
	checkTurnAnswer(t, done, agent.TurnAnswer{Text: terminal})
	for _, prose := range []string{beforeTool, streamed} {
		if !slices.Contains(events, agent.Event(agent.TextDelta{Text: prose})) {
			t.Errorf("missing streamed prose %q in %+v", prose, events)
		}
	}
}

type delegatedPolicy struct {
	blockedID string
	calls     []core.ToolCall
}

func (p *delegatedPolicy) Check(call core.ToolCall) policy.Verdict {
	p.calls = append(p.calls, call)
	if call.ID == p.blockedID {
		return policy.Prompt
	}
	return policy.Allow
}

func (*delegatedPolicy) CanAllowAlways(core.ToolCall) bool {
	panic("delegated turn queried permanent approval")
}

func (*delegatedPolicy) AllowAlways(core.ToolCall) error {
	panic("delegated turn tried to save permanent approval")
}

func TestDelegatedApprovalStopAndReplay(t *testing.T) {
	t.Parallel()
	first := writeCall()
	blocked := core.ToolCall{ID: "blocked", Name: "write", Arguments: "{'path':'./blocked.txt','content':'blocked',}"}
	later := core.ToolCall{ID: "later", Name: "write", Arguments: `{"content":"later","path":"later.txt"}`}
	prepared := blocked
	prepared.Arguments = `{"content":"blocked","path":"blocked.txt"}`
	model := &scriptedModel{steps: []modelStep{reply("Writing", first, blocked, later), reply("I see the prior results.")}}
	f := newFixture(t, model, 3)
	policy := &delegatedPolicy{blockedID: blocked.ID}
	f.agent = agent.New(model, f.log, f.tools, policy, f.opts)

	done, events := delegatedTurn(t, f.agent, "Write the files")
	checkStop(t, f, done, agent.ApprovalRequired, delegatedExplanation)
	wantApproval := agent.ApprovalRequirement{Call: prepared, Explanation: delegatedExplanation}
	if done.Approval == nil || *done.Approval != wantApproval {
		t.Errorf("approval = %+v, want %+v", done.Approval, wantApproval)
	}
	if !slices.Equal(policy.calls, []core.ToolCall{first, prepared}) {
		t.Errorf("policy calls = %+v, want first write and prepared blocked write", policy.calls)
	}
	if len(model.rendered) != 1 || len(model.streamed) != 1 {
		t.Fatalf("model calls = %d renders and %d streams, want one of each", len(model.rendered), len(model.streamed))
	}
	checkDelegatedWrites(t, f)

	assistant := checkRecordedCalls(t, f, []core.ToolCall{first, blocked, later}, []core.ToolCall{first, prepared, later})
	saved := results(f.log)
	checkDelegatedBatch(t, events, saved, first.ID, blocked.ID, later.ID)

	id := filepath.Base(f.log.Directory())
	if err := f.log.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := session.OpenForResume(f.root, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	})
	f.log = reopened
	f.agent = agent.New(model, reopened, tool.New(f.root, reopened), policy, f.opts)
	const followUp = "What happened with the writes?"
	done, events = delegatedTurn(t, f.agent, followUp)
	checkStop(t, f, done, agent.ModelFinished, "model finished")
	if done.Approval != nil || !slices.Contains(events, agent.Event(agent.TextDelta{Text: "I see the prior results."})) {
		t.Errorf("follow-up events = %+v, done = %+v", events, done)
	}
	for _, requests := range [][]core.Request{model.rendered, model.streamed} {
		if len(requests) != 2 {
			t.Fatalf("got %d requests, want the initial and follow-up requests", len(requests))
		}
		want := append(slices.Clone(requests[0].Messages), assistant)
		for _, result := range saved {
			want = append(want, core.Message{Role: core.RoleTool, ToolCallID: result.CallID, Content: result.Text})
		}
		want = append(want, core.Message{Role: core.RoleUser, Content: followUp})
		if got := requests[1].Messages; !reflect.DeepEqual(got, want) {
			t.Errorf("follow-up messages = %+v, want %+v", got, want)
		}
	}
	checkDelegatedWrites(t, f)
}

func checkDelegatedBatch(t *testing.T, events []agent.Event, saved []*core.ToolResult, firstID, blockedID, laterID string) {
	t.Helper()
	if len(saved) != 3 || saved[0].CallID != firstID || saved[0].IsError || saved[0].ArtifactID == "" {
		t.Fatalf("results = %+v, want three results beginning with the successful write", saved)
	}
	skipped := []core.ToolResult{
		{CallID: blockedID, Text: "Tool call was not executed: the current workspace policy requires approval for this tool call.", IsError: true, Outcome: core.ToolFailed},
		{CallID: laterID, Text: "Tool call was not executed because an earlier call required approval.", IsError: true, Outcome: core.ToolFailed},
	}
	for i, want := range skipped {
		want.Summary = want.Text
		if got := *saved[i+1]; got != want {
			t.Errorf("saved result = %+v, want %+v", got, want)
		}
	}
	var calls []string
	var completed []agent.ToolDone
	for _, event := range events {
		switch event := event.(type) {
		case agent.ToolCall:
			calls = append(calls, event.Call.ID)
		case agent.ToolDone:
			completed = append(completed, event)
		}
	}
	if !slices.Equal(calls, []string{firstID, blockedID, laterID}) || len(completed) != 3 ||
		completed[0].CallID != firstID {
		t.Fatalf("announced calls = %v, completed calls = %+v, want all three in order", calls, completed)
	}
	for i, want := range skipped {
		if got := completed[i+1]; got != (agent.ToolDone{CallID: want.CallID, Summary: want.Text, Outcome: core.ToolFailed}) {
			t.Errorf("skipped call event = %+v", got)
		}
	}
}

type delegatedResultFailure struct {
	agent.Log
	callID string
}

func (log delegatedResultFailure) Append(event core.Event) error {
	if result, ok := event.(*core.ToolResult); ok && result.CallID == log.callID {
		return errors.New("blocked result storage unavailable")
	}
	return log.Log.Append(event)
}

func TestDelegatedApprovalResultPersistenceFailure(t *testing.T) {
	t.Parallel()
	first := writeCall()
	blocked := core.ToolCall{ID: "blocked", Name: "write", Arguments: `{"content":"blocked","path":"blocked.txt"}`}
	later := core.ToolCall{ID: "later", Name: "write", Arguments: `{"content":"later","path":"later.txt"}`}
	model := &scriptedModel{steps: []modelStep{reply("", first, blocked, later)}}
	f := newFixture(t, model, 3)
	log := delegatedResultFailure{Log: f.log, callID: blocked.ID}
	policy := &delegatedPolicy{blockedID: blocked.ID}
	f.agent = agent.New(model, log, f.tools, policy, f.opts)
	done, _ := delegatedTurn(t, f.agent, "Write the files")
	checkStop(t, f, done, agent.PersistenceError, "blocked result storage unavailable")
	if done.Approval != nil {
		t.Errorf("persistence failure published approval: %+v", done.Approval)
	}
	checkDelegatedWrites(t, f)
}

func delegatedTurn(t *testing.T, a *agent.Agent, text string) (agent.Done, []agent.Event) {
	t.Helper()
	if err := a.SubmitDelegated(agent.Input{Text: text}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	defer a.Interrupt()
	var events []agent.Event
	for {
		switch event := nextEvent(ctx, t, a).(type) {
		case agent.Ask:
			t.Fatalf("delegated turn asked for approval: %+v", event)
		case agent.Done:
			if n := len(events); n < 2 || events[n-1] != (agent.State{Phase: agent.ActivityIdle}) {
				t.Errorf("expected idle before Done, got %+v", events)
			} else if trace, ok := events[n-2].(agent.Trace); !ok || trace.Kind != "stop" {
				t.Errorf("expected stop trace before idle, got %+v", events[n-2])
			}
			return event, events
		default:
			if event == (agent.State{Phase: agent.ActivityAwaitingApproval}) {
				t.Fatal("delegated turn entered awaiting approval")
			}
			events = append(events, event)
		}
	}
}

func checkDelegatedWrites(t *testing.T, f fixture) {
	t.Helper()
	if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "after\n" {
		t.Errorf("note.txt = %q, want the first write", got)
	}
	for _, name := range []string{"blocked.txt", "later.txt"} {
		if _, err := os.Stat(filepath.Join(f.root, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("expected %s to be absent, stat error = %v", name, err)
		}
	}
}
