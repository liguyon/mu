package agent_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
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
	verdict   policy.Verdict
}

func (p *delegatedPolicy) Check(call core.ToolCall) policy.Verdict {
	p.calls = append(p.calls, call)
	if call.ID == p.blockedID {
		return p.verdict
	}
	return policy.Allow
}

func (*delegatedPolicy) CanAllowAlways(core.ToolCall) bool {
	panic("delegated turn queried permanent approval")
}

func (*delegatedPolicy) AllowAlways(core.ToolCall) error {
	panic("delegated turn tried to save permanent approval")
}

func TestDelegatedApprovalStopAndContinuation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		wantReason string
		mode       agent.ResumeMode
		verdict    policy.Verdict
		wantRun    bool
	}{
		{name: "approve prompt", mode: agent.ResumeApprove, verdict: policy.Prompt, wantRun: true},
		{name: "deny now allowed", mode: agent.ResumeDeny, verdict: policy.Allow, wantReason: "  Leave this for review.\nPreserve the exact reason.  "},
		{name: "respect prohibition", mode: agent.ResumeApprove, verdict: policy.Deny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkDelegatedContinuation(t, tc.mode, tc.verdict, tc.wantRun, tc.wantReason)
		})
	}
}

func checkDelegatedContinuation(t *testing.T, mode agent.ResumeMode, verdict policy.Verdict, wantRun bool, reason string) {
	t.Helper()
	first, blocked, later := delegatedBatch()
	prepared := blocked
	prepared.Arguments = `{"content":"blocked","path":"blocked.txt"}`
	model := &scriptedModel{steps: []modelStep{reply("Writing", first, blocked, later), reply("I see the prior results.")}}
	f := newApprovalFixture(t, model, 3)
	p := &delegatedPolicy{blockedID: blocked.ID, verdict: policy.Prompt}
	runner := &countingRunner{Tools: f.tools}
	f.agent = agent.New(model, f.log, runner, p, f.opts)

	done, events := delegatedTurn(t, f.agent, "Write the files")
	checkStop(t, f, done, agent.ApprovalRequired, delegatedExplanation)
	wantTools := tool.AllSelection().Names()
	if done.Approval == nil || done.Approval.ID == "" || done.Approval.Call != prepared ||
		done.Approval.Explanation != delegatedExplanation || !slices.Equal(done.Approval.Tools, wantTools) {
		t.Fatalf("approval = %+v, want the prepared call and tools %v", done.Approval, wantTools)
	}
	if !slices.Equal(p.calls, []core.ToolCall{first, prepared}) || !slices.Equal(runner.runs, []core.ToolCall{first}) {
		t.Fatalf("policy calls = %+v, runner calls = %+v", p.calls, runner.runs)
	}
	if len(model.rendered) != 1 || len(model.streamed) != 1 {
		t.Fatalf("model calls = %d renders and %d streams, want one of each", len(model.rendered), len(model.streamed))
	}
	checkDelegatedWrites(t, f, false)
	assistant := checkRecordedCalls(t, f, []core.ToolCall{first, blocked, later}, []core.ToolCall{first, prepared, later})
	saved := results(f.log)
	if len(saved) != 1 || saved[0].CallID != first.ID || saved[0].IsError || saved[0].ArtifactID == "" {
		t.Fatalf("paused results = %+v, want only successful prefix", saved)
	}
	checkDelegatedEvents(t, events, []string{first.ID, blocked.ID}, []string{first.ID})
	if err := f.agent.SubmitDelegated(agent.Input{Text: "Ignore the pause"}); !errors.Is(err, agent.ErrApprovalPending) {
		t.Fatalf("task while pending = %v", err)
	}
	if _, err := f.agent.Fold(t.Context()); !errors.Is(err, agent.ErrApprovalPending) {
		t.Fatalf("fold while pending = %v", err)
	}
	if _, err := f.agent.Reload(t.Context()); !errors.Is(err, agent.ErrApprovalPending) {
		t.Fatalf("reload while pending = %v", err)
	}
	id := f.log.ID()
	closeDelegatedAgent(t, f.agent)

	l := delegatedLifecycle(f, model, runner)
	pending, err := agent.LookupPending(l.Store, id)
	if err != nil || !reflect.DeepEqual(pending, done.Approval) {
		t.Fatalf("lookup = %+v, %v, want %+v", pending, err, done.Approval)
	}
	if _, resumeErr := agent.StartResumed(t.Context(), id, l, p, f.opts); !errors.Is(resumeErr, agent.ErrApprovalPending) {
		t.Fatalf("ordinary resume while pending = %v", resumeErr)
	}
	p.verdict = verdict
	a, err := agent.StartResumedWithIntent(t.Context(), id, l, p, f.opts, agent.ResumeIntent{
		Mode: mode, ApprovalID: pending.ID, Reason: reason,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDelegatedAgent(t, a) })
	done, events = awaitDelegatedTurn(t, a)
	if done.Reason != agent.ModelFinished || done.Approval != nil ||
		!slices.Contains(events, agent.Event(agent.TextDelta{Text: "I see the prior results."})) {
		t.Fatalf("continuation events = %+v, done = %+v", events, done)
	}
	checkDelegatedEvents(t, events, []string{blocked.ID, later.ID}, []string{blocked.ID, later.ID})
	wantRuns := []core.ToolCall{first}
	if wantRun {
		wantRuns = append(wantRuns, prepared)
	}
	if !slices.Equal(runner.runs, wantRuns) || !slices.Equal(runner.repairs, []core.ToolCall{first, blocked, later}) {
		t.Errorf("runs = %+v, repairs = %+v", runner.runs, runner.repairs)
	}
	if !slices.Equal(p.calls, []core.ToolCall{first, prepared, prepared}) {
		t.Errorf("policy calls = %+v, want a recheck of the same prepared call", p.calls)
	}
	saved = eventResults(a.CurrentSession().Events)
	checkResolvedBatch(t, saved, []string{first.ID, blocked.ID, later.ID}, wantRun, reason)
	checkContinuationRequest(t, model, assistant, saved)
	checkDelegatedWrites(t, f, wantRun)
}

func checkResolvedBatch(t *testing.T, saved []*core.ToolResult, ids []string, ran bool, reason string) {
	t.Helper()
	var gotIDs []string
	for _, result := range saved {
		gotIDs = append(gotIDs, result.CallID)
	}
	if !slices.Equal(gotIDs, ids) {
		t.Fatalf("recorded result IDs = %v, want %v", gotIDs, ids)
	}
	want := core.ToolDenied
	if ran {
		want = core.ToolSucceeded
	}
	if result := saved[1]; result.Outcome != want || result.DenialReason != reason || !strings.Contains(result.Text, reason) {
		t.Errorf("decided result = %+v, want %s with reason %q", result, want, reason)
	}
	if result := saved[2]; result.Outcome != core.ToolFailed || !strings.Contains(result.Text, "Skipped after an approval pause") {
		t.Errorf("suffix result = %+v, want skipped error", result)
	}
}

func checkContinuationRequest(t *testing.T, model *scriptedModel, assistant core.Message, saved []*core.ToolResult) {
	t.Helper()
	for _, requests := range [][]core.Request{model.rendered, model.streamed} {
		if len(requests) != 2 {
			t.Fatalf("got %d requests, want the initial and continuation requests", len(requests))
		}
		want := append(slices.Clone(requests[0].Messages), assistant)
		for _, result := range saved {
			want = append(want, core.Message{Role: core.RoleTool, ToolCallID: result.CallID, Content: result.Text})
		}
		if got := requests[1].Messages; !reflect.DeepEqual(got, want) {
			t.Errorf("continuation messages = %+v, want %+v", got, want)
		}
	}
}

func checkDelegatedEvents(t *testing.T, events []agent.Event, wantCalls, wantResults []string) {
	t.Helper()
	var calls, completed []string
	for _, event := range events {
		switch event := event.(type) {
		case agent.ToolCall:
			calls = append(calls, event.Call.ID)
		case agent.ToolDone:
			completed = append(completed, event.CallID)
		}
	}
	if !slices.Equal(calls, wantCalls) || !slices.Equal(completed, wantResults) {
		t.Errorf("announced calls = %v, completed calls = %v, want %v and %v", calls, completed, wantCalls, wantResults)
	}
}

type delegatedStore struct {
	agent.SessionStore
	wrap func(*session.Session) agent.SessionHandle
	root string
}

func (s delegatedStore) Open(id string) (agent.SessionHandle, error) {
	log, err := session.OpenForResume(s.root, id)
	if err != nil {
		return nil, err
	}
	if s.wrap != nil {
		return s.wrap(log), nil
	}
	return log, nil
}

func delegatedLifecycle(f fixture, model agent.Model, runner agent.Tools) agent.Lifecycle {
	return agent.Lifecycle{
		Store: delegatedStore{root: f.root},
		Bind: func(tool.Selection) (agent.Tools, []core.ToolSchema, error) {
			return runner, runner.Schemas(), nil
		},
		Probe: func(context.Context, string) (agent.Model, string, string, int, error) {
			return model, "scripted", "", f.opts.Budget.PromptCap + f.opts.Budget.Reserve, nil
		},
	}
}

type countingRunner struct {
	agent.Tools
	runs    []core.ToolCall
	repairs []core.ToolCall
}

func (r *countingRunner) Run(ctx context.Context, call core.ToolCall) core.ToolOutput {
	r.runs = append(r.runs, call)
	return r.Tools.Run(ctx, call)
}

func (r *countingRunner) Repair(call core.ToolCall) (core.ToolCall, []string, error) {
	r.repairs = append(r.repairs, call)
	return r.Tools.Repair(call)
}

func delegatedBatch() (first, blocked, later core.ToolCall) {
	first = writeCall()
	blocked = core.ToolCall{ID: "blocked", Name: "write", Arguments: "{'path':'./blocked.txt','content':'blocked',}"}
	later = core.ToolCall{ID: "later", Name: "write", Arguments: `{"content":"later","path":"later.txt"}`}
	return first, blocked, later
}

type delegatedFaultLog struct {
	*session.Session
	onSync     func()
	failResult string
	failStop   bool
	failSync   bool
}

func (log delegatedFaultLog) Append(event core.Event) error {
	if trace, ok := event.(*core.Trace); ok && trace.Approval != nil && log.failStop {
		return errors.New("approval stop storage unavailable")
	}
	if result, ok := event.(*core.ToolResult); ok && result.CallID == log.failResult {
		return errors.New("blocked result storage unavailable")
	}
	return log.Session.Append(event)
}

func (log delegatedFaultLog) AppendSynced(event core.Event) error {
	if log.failSync {
		return errors.New("decision sync unavailable")
	}
	if err := log.Session.AppendSynced(event); err != nil {
		return err
	}
	if log.onSync != nil {
		log.onSync()
	}
	return nil
}

func TestDelegatedRecoveryAfterInterruption(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"before pause", "after consumption", "after execution"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			checkDelegatedRecovery(t, step)
		})
	}
}

func checkDelegatedRecovery(t *testing.T, step string) {
	t.Helper()
	first, blocked, later := delegatedBatch()
	model := &scriptedModel{steps: []modelStep{reply("", first, blocked, later)}}
	f := newApprovalFixture(t, model, 3)
	p := &delegatedPolicy{blockedID: blocked.ID, verdict: policy.Prompt}
	runner := &countingRunner{Tools: f.tools}
	f.agent = agent.New(model, delegatedFaultLog{Session: f.log, failStop: step == "before pause"}, runner, p, f.opts)
	done, _ := delegatedTurn(t, f.agent, "Write the files")
	id := f.log.ID()
	closeDelegatedAgent(t, f.agent)
	l := delegatedLifecycle(f, model, runner)
	wantMessage := "may or may not have run"
	if step != "before pause" {
		interruptDelegatedDecision(t, f, l, p, done, blocked.ID, step == "after consumption")
		wantMessage = "The approved call was interrupted"
	} else if done.Reason != agent.PersistenceError || done.Approval != nil {
		t.Fatalf("unpublished approval returned %+v", done)
	}
	if _, err := agent.LookupPending(l.Store, id); !errors.Is(err, agent.ErrNoPendingApproval) {
		t.Fatalf("pending lookup after interruption = %v", err)
	}
	a, err := agent.StartResumed(t.Context(), id, l, p, f.opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDelegatedAgent(t, a) })
	saved := eventResults(a.CurrentSession().Events)
	if len(saved) != 3 || saved[0].CallID != first.ID || saved[0].Outcome != core.ToolSucceeded ||
		saved[1].CallID != blocked.ID || saved[1].Outcome != core.ToolFailed || !strings.Contains(saved[1].Text, wantMessage) ||
		saved[2].CallID != later.ID || saved[2].Outcome != core.ToolFailed {
		t.Fatalf("recovered batch = %+v, want successful prefix and recovered suffix", saved)
	}
	if step != "before pause" && !strings.Contains(saved[2].Text, "Skipped after an approval pause") {
		t.Errorf("suffix result = %+v, want skipped after approval", saved[2])
	}
	wantRuns := 1
	if step == "after execution" {
		wantRuns++
	}
	if len(runner.runs) != wantRuns {
		t.Errorf("runner calls = %+v, want %d", runner.runs, wantRuns)
	}
	checkDelegatedWrites(t, f, step == "after execution")
}

func interruptDelegatedDecision(t *testing.T, f fixture, l agent.Lifecycle, p policy.Approval, paused agent.Done, callID string, cancelAfterSync bool) {
	t.Helper()
	if paused.Approval == nil {
		t.Fatalf("missing approval in %+v", paused)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wantStop := agent.PersistenceError
	if cancelAfterSync {
		wantStop = agent.UserInterrupt
	}
	l.Store = delegatedStore{root: f.root, wrap: func(log *session.Session) agent.SessionHandle {
		if cancelAfterSync {
			return delegatedFaultLog{Session: log, onSync: cancel}
		}
		return delegatedFaultLog{Session: log, failResult: callID}
	}}
	a, err := agent.StartResumedWithIntent(ctx, f.log.ID(), l, p, f.opts, agent.ResumeIntent{
		Mode: agent.ResumeApprove, ApprovalID: paused.Approval.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	continued, _ := awaitDelegatedTurn(t, a)
	if continued.Reason != wantStop {
		t.Errorf("continuation stopped with %q, want %q", continued.Reason, wantStop)
	}
	closeDelegatedAgent(t, a)
}

func TestDelegatedDecisionSetupFailurePreservesPending(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"readiness", "sync"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			first, blocked, later := delegatedBatch()
			model := &scriptedModel{steps: []modelStep{reply("", first, blocked, later)}}
			f := newApprovalFixture(t, model, 3)
			p := &delegatedPolicy{blockedID: blocked.ID, verdict: policy.Prompt}
			runner := &countingRunner{Tools: f.tools}
			f.agent = agent.New(model, f.log, runner, p, f.opts)
			done, _ := delegatedTurn(t, f.agent, "Write the files")
			if done.Approval == nil {
				t.Fatalf("missing approval in %+v", done)
			}
			closeDelegatedAgent(t, f.agent)
			l := delegatedLifecycle(f, model, runner)
			wantErr := errors.New("approval model is no longer ready")
			if step == "readiness" {
				l = delegatedLifecycle(f, failingApprovalModel{Model: model, err: wantErr}, runner)
			} else {
				wantErr = agent.ErrDecisionPersistence
				l.Store = delegatedStore{root: f.root, wrap: func(log *session.Session) agent.SessionHandle {
					return delegatedFaultLog{Session: log, failSync: true}
				}}
			}
			_, err := agent.StartResumedWithIntent(t.Context(), f.log.ID(), l, p, f.opts, agent.ResumeIntent{
				Mode: agent.ResumeApprove, ApprovalID: done.Approval.ID,
			})
			if !errors.Is(err, wantErr) {
				t.Fatalf("decision error = %v, want %v", err, wantErr)
			}
			pending, lookupErr := agent.LookupPending(l.Store, f.log.ID())
			if lookupErr != nil || !reflect.DeepEqual(pending, done.Approval) {
				t.Fatalf("lookup = %+v, %v, want %+v", pending, lookupErr, done.Approval)
			}
			if len(runner.runs) != 1 || len(model.rendered) != 1 {
				t.Errorf("runs = %v, rendered %d requests", runner.runs, len(model.rendered))
			}
			checkDelegatedWrites(t, f, false)
		})
	}
}

type failingApprovalModel struct {
	agent.Model
	err error
}

func (m failingApprovalModel) CheckTurn(context.Context) (int, bool, error) {
	return 0, false, m.err
}

func TestDelegatedContinuationPreservesIterationCap(t *testing.T) {
	t.Parallel()
	first, blocked, later := delegatedBatch()
	model := &scriptedModel{steps: []modelStep{reply("", first, blocked, later)}}
	f := newApprovalFixture(t, model, 1)
	p := &delegatedPolicy{blockedID: blocked.ID, verdict: policy.Prompt}
	f.agent = agent.New(model, f.log, f.tools, p, f.opts)
	started, _ := delegatedTurn(t, f.agent, "Write the files")
	a := decideDelegated(t, f, f.agent, model, p, started, agent.ResumeApprove)
	done, _ := awaitDelegatedTurn(t, a)
	if done.Reason != agent.IterationCap || len(model.rendered) != 1 || len(model.streamed) != 1 {
		t.Errorf("continuation stopped with %q after %d renders and %d streams", done.Reason, len(model.rendered), len(model.streamed))
	}
	checkResolvedBatch(t, eventResults(a.CurrentSession().Events), []string{first.ID, blocked.ID, later.ID}, true, "")
}

func TestDelegatedContinuationPreservesRepetitionGuard(t *testing.T) {
	t.Parallel()
	first := writeCall()
	blocked, correction, recurrence := first, first, first
	blocked.ID, correction.ID, recurrence.ID = "blocked", "correction", "recurrence"
	model := &scriptedModel{steps: []modelStep{
		reply("", first, blocked), reply("", correction), reply("", recurrence),
	}}
	f := newApprovalFixture(t, model, 5)
	p := &delegatedPolicy{blockedID: blocked.ID, verdict: policy.Prompt}
	f.agent = agent.New(model, f.log, f.tools, p, f.opts)
	started, _ := delegatedTurn(t, f.agent, "Write the note")
	a := decideDelegated(t, f, f.agent, model, p, started, agent.ResumeApprove)
	done, _ := awaitDelegatedTurn(t, a)
	if done.Reason != agent.ToolLoop || !slices.Equal(p.calls, []core.ToolCall{first, blocked, blocked}) {
		t.Errorf("repeated calls ended with %q, policy calls = %+v", done.Reason, p.calls)
	}
	saved := eventResults(a.CurrentSession().Events)
	if len(saved) != 4 || !strings.Contains(saved[2].Text, "repeated three times") || !strings.Contains(saved[3].Text, "repeated three times") {
		t.Fatalf("repetition results = %+v", saved)
	}
}

func TestDelegatedSecondStopUsesFreshToken(t *testing.T) {
	t.Parallel()
	_, blocked, again := delegatedBatch()
	again.ID = blocked.ID
	model := &scriptedModel{steps: []modelStep{
		reply("", blocked), reply("", again), reply("Done"),
	}}
	f := newApprovalFixture(t, model, 3)
	p := &delegatedPolicy{blockedID: blocked.ID, verdict: policy.Prompt}
	f.agent = agent.New(model, f.log, f.tools, p, f.opts)
	first, _ := delegatedTurn(t, f.agent, "Write the files")
	a := decideDelegated(t, f, f.agent, model, p, first, agent.ResumeApprove)
	second, _ := awaitDelegatedTurn(t, a)
	if second.Reason != agent.ApprovalRequired || second.Approval == nil || second.Approval.ID == first.Approval.ID || second.Approval.Call != again {
		t.Fatalf("second stop = %+v, want a fresh token for %+v", second, again)
	}
	a = decideDelegated(t, f, a, model, p, second, agent.ResumeDeny)
	done, _ := awaitDelegatedTurn(t, a)
	if done.Reason != agent.ModelFinished {
		t.Errorf("continuation stopped with %q, want %q", done.Reason, agent.ModelFinished)
	}
	saved := eventResults(a.CurrentSession().Events)
	if len(saved) != 2 || saved[0].Outcome != core.ToolSucceeded || saved[1].Outcome != core.ToolDenied {
		t.Fatalf("results for reused call ID %q = %+v", blocked.ID, saved)
	}
}

func TestDelegatedDuplicateBatchIDsDoNotPublishApproval(t *testing.T) {
	t.Parallel()
	_, blocked, later := delegatedBatch()
	later.ID = blocked.ID
	model := &scriptedModel{steps: []modelStep{reply("", blocked, later)}}
	f := newApprovalFixture(t, model, 2)
	runner := &countingRunner{Tools: f.tools}
	f.agent = agent.New(model, f.log, runner, policy.PromptPolicy{}, f.opts)
	done, _ := delegatedTurn(t, f.agent, "Write the files")
	checkStop(t, f, done, agent.PersistenceError, "duplicate call IDs")
	if done.Approval != nil || len(runner.runs) != 0 {
		t.Errorf("duplicate IDs produced %+v and ran %+v", done, runner.runs)
	}
}

func decideDelegated(t *testing.T, f fixture, a *agent.Agent, model agent.Model, p policy.Approval, paused agent.Done, mode agent.ResumeMode) *agent.Agent {
	t.Helper()
	if paused.Approval == nil {
		t.Fatalf("missing approval in %+v", paused)
	}
	closeDelegatedAgent(t, a)
	l := delegatedLifecycle(f, model, f.tools)
	continued, err := agent.StartResumedWithIntent(t.Context(), f.log.ID(), l, p, f.opts, agent.ResumeIntent{
		Mode: mode, ApprovalID: paused.Approval.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeDelegatedAgent(t, continued) })
	return continued
}

func closeDelegatedAgent(t *testing.T, a *agent.Agent) {
	t.Helper()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}

func delegatedTurn(t *testing.T, a *agent.Agent, text string) (agent.Done, []agent.Event) {
	t.Helper()
	if err := a.SubmitDelegated(agent.Input{Text: text}); err != nil {
		t.Fatal(err)
	}
	return awaitDelegatedTurn(t, a)
}

func awaitDelegatedTurn(t *testing.T, a *agent.Agent) (agent.Done, []agent.Event) {
	t.Helper()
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

func checkDelegatedWrites(t *testing.T, f fixture, blockedRan bool) {
	t.Helper()
	if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "after\n" {
		t.Errorf("note.txt = %q, want the first write", got)
	}
	missing := []string{"later.txt"}
	if blockedRan {
		if got := readFile(t, filepath.Join(f.root, "blocked.txt")); got != "blocked" {
			t.Errorf("blocked.txt = %q, want the approved write", got)
		}
	} else {
		missing = append(missing, "blocked.txt")
	}
	for _, name := range missing {
		if _, err := os.Stat(filepath.Join(f.root, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("expected %s to be absent, stat error = %v", name, err)
		}
	}
}
