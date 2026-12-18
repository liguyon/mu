package session_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
)

func approvalBatch(t *testing.T, id string, assistantIndex int) ([]core.Event, *core.Trace, core.ToolCall) {
	t.Helper()
	call := core.ToolCall{ID: "reused", Name: "bash", Arguments: `{ "command": "git status" }`}
	raw := call
	raw.Arguments = `{"cmd":"git status"}`
	read := core.ToolCall{ID: "first", Name: "read", Arguments: `{"path":"README.md"}`}
	suffix := core.ToolCall{ID: "last", Name: "bash", Arguments: `{"command":"make check"}`}
	token, err := core.ApprovalID(id, assistantIndex, 1, call)
	if err != nil {
		t.Fatal(err)
	}
	stop := &core.Trace{Kind: "stop", Approval: &core.ApprovalStop{
		ID: token, SessionID: id, AssistantIndex: assistantIndex, CallIndex: 1, Iterations: 2,
		Recent: []core.ApprovalCallKey{core.ApprovalKey(read), core.ApprovalKey(call)}, Corrected: true,
	}}
	return []core.Event{
		&core.Assistant{RawToolCalls: []core.ToolCall{read, raw, suffix}, ToolCalls: []core.ToolCall{read, call, suffix}},
		&core.ToolResult{CallID: read.ID, Outcome: core.ToolSucceeded},
		&core.Trace{Kind: "repair"},
		stop,
	}, stop, call
}

func approvalStart() *core.SessionStart {
	start := &core.SessionStart{FormatVersion: core.SessionFormatVersion}
	start.ToolSchemas = []core.ToolSchema{
		{Name: "read", Parameters: map[string]any{}},
		{Name: "bash", Parameters: map[string]any{}},
		{Name: "edit", Parameters: map[string]any{}},
	}
	return start
}

func approvalDecision(id string, allow bool) *core.Trace {
	return &core.Trace{Kind: core.ApprovalDecisionTraceKind, Decision: &core.ApprovalDecision{ID: id, Allow: allow}}
}

func TestApprovalReplayAndSyncedDecision(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	log, dir := createSession(t, workspace)
	id := log.ID()
	batch, stop, call := approvalBatch(t, id, 1)
	appendEvents(t, log, approvalStart())
	appendEvents(t, log, batch...)
	closeSession(t, log)

	path := filepath.Join(dir, "events.jsonl")
	complete := readFile(t, path)
	appendLogBytes(t, path, `{"type":"trace","kind":"approval_decision","decision":`)
	torn := readFile(t, path)
	reopened, err := session.OpenForResume(workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, reopened) })
	pending, err := session.ReadApproval(id, reopened.Events())
	if err != nil || pending == nil || pending.Call != call || !reflect.DeepEqual(pending.Stop, *stop.Approval) ||
		!slices.Equal(pending.Tools, []string{"read", "bash", "edit"}) {
		t.Fatalf("replayed pending approval = %+v, %v", pending, err)
	}
	_, err = session.OpenForResume(workspace, id)
	if !errors.Is(err, session.ErrBusy) {
		t.Fatalf("competing owner: %v", err)
	}
	if decisionErr := reopened.AppendSynced(approvalDecision("stale", true)); !errors.Is(decisionErr, session.ErrInvalidSession) {
		t.Fatalf("stale token was accepted: %v", decisionErr)
	}
	decision := approvalDecision(pending.Stop.ID, true)
	if appendErr := reopened.Append(decision); appendErr == nil {
		t.Fatal("decision was accepted without a sync")
	}
	if appendErr := reopened.Append(&core.User{Text: "bypass"}); !errors.Is(appendErr, session.ErrInvalidSession) {
		t.Fatalf("ordinary input bypassed the pending approval: %v", appendErr)
	}
	if got := readFile(t, path); !bytes.Equal(got, torn) {
		t.Fatal("lookup or validation modified the partial log tail")
	}
	if decisionErr := reopened.AppendSynced(decision); decisionErr != nil {
		t.Fatal(decisionErr)
	}
	if decisionErr := reopened.AppendSynced(decision); !errors.Is(decisionErr, session.ErrInvalidSession) {
		t.Fatalf("consumed token was accepted again: %v", decisionErr)
	}
	if got := readFile(t, path); !bytes.HasPrefix(got, complete) {
		t.Fatal("decision rewrote the complete prefix")
	}
	closeSession(t, reopened)

	replayed, err := session.OpenForResume(workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, replayed) })
	if pending, err := session.ReadApproval(id, replayed.Events()); pending != nil || err != nil {
		t.Fatalf("consumed approval lookup = %+v, %v", pending, err)
	}
	appendEvents(t, replayed,
		&core.ToolResult{CallID: call.ID, Outcome: core.ToolSucceeded},
		&core.ToolResult{CallID: "last", Outcome: core.ToolFailed},
	)
	nextBatch, nextStop, _ := approvalBatch(t, id, len(replayed.Events()))
	appendEvents(t, replayed, nextBatch...)
	if nextStop.Approval.ID == decision.Decision.ID {
		t.Fatal("a reused model call ID reused the consumed approval token")
	}
	if err := replayed.AppendSynced(decision); !errors.Is(err, session.ErrInvalidSession) {
		t.Fatalf("old token consumed a separate occurrence: %v", err)
	}
}

func TestApprovalReaderRejectsCorruptRecords(t *testing.T) {
	t.Parallel()
	const id = "session-id"
	for _, tc := range []struct {
		damage func([]core.Event, *core.Trace) []core.Event
		name   string
	}{
		{func(events []core.Event, _ *core.Trace) []core.Event {
			events[0] = &core.SessionStart{}
			return events
		}, "missing format marker"},
		{func(events []core.Event, _ *core.Trace) []core.Event {
			events[0] = &core.SessionStart{FormatVersion: core.SessionFormatVersion + 1}
			return events
		}, "unknown format"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			stop.Approval.SessionID = "elsewhere"
			return events
		}, "wrong session"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			stop.Approval.AssistantIndex = 0
			return events
		}, "wrong assistant"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			stop.Approval.CallIndex = 3
			return events
		}, "out of range call"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			stop.Approval.Recent = stop.Approval.Recent[:1]
			return events
		}, "wrong repetition window"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			stop.Approval.ID = "stale"
			return events
		}, "mismatched digest"},
		{func(events []core.Event, _ *core.Trace) []core.Event {
			events[0] = &core.SessionStart{FormatVersion: core.SessionFormatVersion}
			return events
		}, "inactive tool"},
		{func(events []core.Event, _ *core.Trace) []core.Event {
			events[1] = &core.Assistant{ToolCalls: []core.ToolCall{{ID: "same"}, {ID: "same"}}}
			return events
		}, "duplicate IDs"},
		{func(events []core.Event, _ *core.Trace) []core.Event {
			return slices.Delete(events, 2, 3)
		}, "missing prefix result"},
		{func(events []core.Event, _ *core.Trace) []core.Event {
			events[2] = &core.ToolResult{CallID: "last"}
			return events
		}, "unordered prefix"},
		{func(events []core.Event, _ *core.Trace) []core.Event {
			events[3] = &core.ToolResult{CallID: "reused"}
			return events
		}, "answered paused call"},
		{func(events []core.Event, _ *core.Trace) []core.Event {
			return append(events, &core.Trace{Kind: "resume"})
		}, "non-decision after pause"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			decision := approvalDecision(stop.Approval.ID, true)
			decision.Head = &core.HeadSnapshot{ToolSchemas: []core.ToolSchema{}}
			return append(events, decision)
		}, "decision removed approved tool"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			return append(events, approvalDecision(stop.Approval.ID, true), &core.ToolResult{CallID: "last"})
		}, "suffix result before approved action"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			return append(events, approvalDecision(stop.Approval.ID, true), &core.User{Text: "next"})
		}, "new work before recovery"},
		{func(events []core.Event, stop *core.Trace) []core.Event {
			return append(events, approvalDecision(stop.Approval.ID, true), &core.ToolResult{CallID: "reused"},
				&core.ToolResult{CallID: "last"}, &core.ToolResult{CallID: "reused"})
		}, "extra consumed batch result"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			batch, stop, _ := approvalBatch(t, id, 1)
			events := tc.damage(append([]core.Event{approvalStart()}, batch...), stop)
			if pending, err := session.ReadApproval(id, events); pending != nil || !errors.Is(err, session.ErrInvalidSession) {
				t.Fatalf("corrupt approval lookup = %+v, %v", pending, err)
			}
		})
	}
}

func TestApprovalFailedWriteOrSync(t *testing.T) {
	t.Parallel()
	for name, device := range map[string]string{"failed write": "/dev/full", "failed sync": "/dev/null"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			workspace := t.TempDir()
			log, dir := createSession(t, workspace)
			batch, stop, _ := approvalBatch(t, log.ID(), 1)
			appendEvents(t, log, approvalStart())
			appendEvents(t, log, batch...)
			path := filepath.Join(dir, "events.jsonl")
			saved := path + ".saved"
			if err := os.Rename(path, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(device, path); err != nil {
				t.Fatal(err)
			}
			decision := approvalDecision(stop.Approval.ID, true)
			if err := log.AppendSynced(decision); err == nil {
				t.Fatal("failed persistence accepted the decision")
			}
			if err := os.Rename(saved, path); err != nil {
				t.Fatal(err)
			}
			if err := log.AppendSynced(decision); err == nil {
				t.Fatal("uncertain writer accepted a retry")
			}
			assertEvents(t, log.Events(), append([]core.Event{approvalStart()}, batch...))
			closeSession(t, log)
			reopened, err := session.OpenForResume(workspace, filepath.Base(dir))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeSession(t, reopened) })
			if pending, err := session.ReadApproval(reopened.ID(), reopened.Events()); pending == nil || err != nil {
				t.Fatalf("inspection after failure = %+v, %v", pending, err)
			}
		})
	}
}

func TestForkAfterConsumedApproval(t *testing.T) {
	t.Parallel()
	log, _ := createSession(t, t.TempDir())
	batch, stop, _ := approvalBatch(t, log.ID(), 1)
	appendEvents(t, log, approvalStart())
	appendEvents(t, log, batch...)
	decision := approvalDecision(stop.Approval.ID, false)
	decision.Decision.Reason = "Review the diff.\n"
	decision.Head = &core.HeadSnapshot{ToolSchemas: []core.ToolSchema{}}
	if err := log.AppendSynced(decision); err != nil {
		t.Fatal(err)
	}
	appendEvents(t, log, &core.ToolResult{CallID: "reused", Outcome: core.ToolDenied}, &core.ToolResult{CallID: "last", Outcome: core.ToolFailed})
	cutoff := len(log.Events())
	appendEvents(t, log, &core.User{Text: "next"})
	fork, err := log.Fork(t.Context(), cutoff)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeSession(t, fork) })
	events := fork.Events()
	pending, err := session.ReadApproval(fork.ID(), events)
	if pending != nil || err != nil {
		t.Fatalf("fork approval lookup = %+v, %v", pending, err)
	}
	checkForkApprovalRecords(t, events, stop, log.ID(), fork.ID())
}

func checkForkApprovalRecords(t *testing.T, events []core.Event, stop *core.Trace, sourceID, forkID string) {
	t.Helper()
	pause, pauseOK := events[4].(*core.Trace)
	decision, decisionOK := events[5].(*core.Trace)
	if !pauseOK || !decisionOK || pause.Approval.SessionID != forkID || stop.Approval.SessionID != sourceID ||
		pause.Approval.ID == stop.Approval.ID || pause.Approval.ID != decision.Decision.ID {
		t.Fatalf("fork approval records = %#v, %#v", pause, decision)
	}
}
