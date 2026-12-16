package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestTranscriptLiveAndReplayAgree(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	read := core.ToolCall{ID: "one", Name: "read", Arguments: fmt.Sprintf(`{"path":%q}`, filepath.Join(workspace, "sample.go"))}
	live := transcript{width: 28, follow: true, workspace: workspace}
	live.project(agent.UserRecorded{Display: "/inspect file"})
	live.project(agent.State{Phase: agent.ActivityGenerating})
	for _, delta := range []string{"Checking **this sample**.", "\n", "\nSecond line with a", " long word.", "\n"} {
		live.project(agent.TextDelta{Text: delta})
	}
	live.project(agent.ToolCall{Call: read})
	live.project(agent.ToolCall{Call: core.ToolCall{ID: "two", Name: "bash", Arguments: `{"command":"echo first\necho last"}`}})
	live.project(agent.ToolDone{CallID: "two", Summary: "file missing", Outcome: core.ToolFailed})
	live.project(agent.ToolDone{CallID: "one", Summary: "3 lines", Counted: true, RetainedTokens: 24, ArtifactID: "a1", Outcome: core.ToolSucceeded})
	live.project(agent.Trace{Kind: "info", Text: "done"})
	live.project(agent.Trace{Kind: "stop", Text: "completion wording changed", Notice: &core.TraceNotice{Type: core.TraceModelFinished}})

	replay := transcript{width: 28, follow: true, workspace: workspace}
	replay.replaceSession([]core.Event{
		&core.User{Text: "expanded skill body", Display: "/inspect file"},
		&core.Assistant{Content: "Checking **this sample**.\n\nSecond line with a long word.\n", ToolCalls: []core.ToolCall{
			read,
			{ID: "two", Name: "bash", Arguments: `{"command":"echo first\necho last"}`},
		}},
		&core.ToolResult{CallID: "two", Summary: "file missing", IsError: true},
		&core.ToolResult{CallID: "one", Summary: "@a1 · 3 lines · 24 tok", ArtifactID: "a1"},
		&core.Trace{Kind: "info", Text: "done"},
		savedTrace(t, core.Trace{Kind: "stop", Text: "model finished"}),
	}, "")
	if got := replay.exchanges[0].calls[0].target; got != "sample.go" {
		t.Fatalf("replayed target = %q, want workspace-relative path", got)
	}
	for _, width := range []int{28, 1, 80} {
		live.resize(width)
		replay.resize(width)
		got, want := live.visibleRows(100), replay.visibleRows(100)
		if !slices.Equal(got, want) {
			t.Fatalf("width %d: live rows = %v, replay rows = %v", width, got, want)
		}
	}
}

func TestTranscriptViewPaintsOnlyViewport(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), &rejectingAgent{}, FooterInfo{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 42, Height: 10})
	for i := range 500 {
		m.transcript.recordTrace("info", fmt.Sprintf("entry-%03d", i))
	}
	rows := m.geometry().transcriptRows
	first, last := m.transcript.viewport(rows)
	if got := cap(m.transcript.visibleRows(rows)); got != rows {
		t.Fatalf("visible range capacity = %d, want %d", got, rows)
	}
	view := m.View().Content
	if strings.Count(view, "entry-") == 0 || !strings.Contains(view, "entry-499") {
		t.Fatalf("unexpected transcript viewport: %q", view)
	}
	if m.View().Content != view {
		t.Fatal("repeated render changed the viewport")
	}
	if top, bottom := m.transcript.viewport(rows); top != first || bottom != last {
		t.Fatalf("render moved viewport to %d:%d, want %d:%d", top, bottom, first, last)
	}
	m.scroll(-1)
	if strings.Contains(m.View().Content, "entry-499") {
		t.Fatal("paging up left the newest trace visible")
	}
	m.scroll(1)
	if m.View().Content != view {
		t.Fatal("paging down did not restore the viewport")
	}
}

func TestTranscriptGroupsToolResultNotices(t *testing.T) {
	t.Parallel()
	cut := `call "search" · 2914 tok to 2023 tok · @a2 lines 52-81 · /session/artifacts/a2`
	overwrite := `call "write" · overwrote "note.txt"`
	calls := []core.ToolCall{
		{ID: "search", Name: "grep", Arguments: `{"pattern":"Fold","path":"internal"}`},
		{ID: "write", Name: "write", Arguments: `{"path":"note.txt","content":"new"}`},
	}
	live := transcript{width: 100}
	live.project(agent.ToolCall{Call: calls[0]})
	live.project(agent.ToolCall{Call: calls[1]})
	live.project(agent.ToolDone{CallID: "search", Truncation: "[30 lines elided]", Counted: true, RetainedTokens: 2023, ArtifactID: "a2", Outcome: core.ToolSucceeded})
	live.project(agent.Trace{Kind: "cut", Text: "result cap applied", Notice: &core.TraceNotice{Type: core.TraceToolResultCut, CallID: "search"}})
	live.project(agent.Trace{Kind: "warn", Text: "file was replaced", Notice: &core.TraceNotice{Type: core.TraceOverwrite, CallID: "write", Path: "note.txt"}})
	live.project(agent.Trace{Kind: "cut", Text: "arguments saved", Notice: &core.TraceNotice{Type: core.TraceRawArgumentCut, CallID: "write"}})
	live.project(agent.ToolDone{CallID: "write", Summary: "result metering unavailable", Outcome: core.ToolFailed})
	live.project(agent.Trace{Kind: "cut", Text: "output cut off at 100 tokens"})

	var replay transcript
	replay.width = 100
	replay.replaceSession([]core.Event{
		&core.Assistant{ToolCalls: calls},
		&core.ToolResult{CallID: "search", Summary: "@a2 · 100 matches · 2914 tok · cut", Truncation: "[30 lines elided]", ArtifactID: "a2"},
		savedTrace(t, core.Trace{Kind: "cut", Text: cut}),
		savedTrace(t, core.Trace{Kind: "warn", Text: overwrite}),
		savedTrace(t, core.Trace{Kind: "cut", Text: `output cut off at 100 tokens · call "write" · raw arguments @a3`}),
		&core.ToolResult{CallID: "write", Summary: "result metering unavailable", IsError: true},
		&core.Trace{Kind: "cut", Text: "output cut off at 100 tokens"},
	}, "")
	if got := replay.visibleRows(100); !slices.Equal(got, live.visibleRows(100)) {
		t.Fatalf("replayed rows = %v, live rows = %v", got, live.visibleRows(100))
	}
	callsInGroup := live.exchanges[0].calls
	if len(live.blocks) != 4 || callsInGroup[0].truncation == "" || !callsInGroup[0].counted ||
		callsInGroup[0].retainedTokens != 2023 || callsInGroup[0].artifact != "a2" ||
		callsInGroup[1].result != "result metering unavailable" || callsInGroup[1].overwrite != `overwrote "note.txt"` ||
		live.blocks[3].text != "cut: output cut off at 100 tokens" {
		t.Fatalf("unexpected transcript rows: %v", live.visibleRows(100))
	}
}

func TestTranscriptExchanges(t *testing.T) {
	t.Parallel()
	live := transcript{width: 80}
	for _, event := range []agent.Event{
		agent.ToolCall{Call: core.ToolCall{ID: "legacy"}},
		agent.UserRecorded{Display: "first"},
		agent.TextDelta{Text: "first batch"},
		agent.ToolCall{Call: core.ToolCall{ID: "one"}},
		agent.Trace{Kind: "info", Text: "executing first call"},
		agent.ToolCall{Call: core.ToolCall{ID: "two"}},
		agent.ToolDone{CallID: "two", Summary: "second result", Outcome: core.ToolSucceeded},
		agent.ToolDone{CallID: "one", Summary: "first result", Outcome: core.ToolSucceeded},
		agent.Trace{Kind: "info", Text: "between batches"},
		agent.TextDelta{Text: "second batch"},
		agent.ToolCall{Call: core.ToolCall{ID: "pending"}},
	} {
		live.project(event)
	}
	live.finishTurn()
	if len(live.calls) != 0 {
		t.Fatal("completion retained the pending lookup")
	}
	live.project(agent.UserRecorded{Display: "second"})
	live.project(agent.ToolCall{Call: core.ToolCall{ID: "pending"}})
	live.project(agent.ToolDone{CallID: "pending", Summary: "reused ID", Outcome: core.ToolSucceeded})
	live.project(agent.UserRecorded{Display: "third"})
	live.project(agent.TextDelta{Text: "prose only"})

	replay := transcript{width: 80}
	replay.replaceSession([]core.Event{
		&core.Assistant{ToolCalls: []core.ToolCall{{ID: "legacy"}}},
		&core.User{Text: "first"},
		&core.Assistant{Content: "first batch", ToolCalls: []core.ToolCall{{ID: "one"}, {ID: "two"}}},
		&core.Trace{Kind: "info", Text: "executing first call"},
		&core.ToolResult{CallID: "two", Display: "second result"},
		&core.ToolResult{CallID: "one", Display: "first result"},
		&core.Trace{Kind: "info", Text: "between batches"},
		&core.Assistant{Content: "second batch", ToolCalls: []core.ToolCall{{ID: "pending"}}},
		&core.User{Text: "second"},
		&core.Assistant{ToolCalls: []core.ToolCall{{ID: "pending"}}},
		&core.ToolResult{CallID: "pending", Display: "reused ID"},
		&core.User{Text: "third"},
		&core.Assistant{Content: "prose only"},
	}, "")

	checkExchanges(t, &live, []int{1, 5, 7, 10, 13},
		[]string{groupKind, toolKind, userKind, assistantKind, groupKind, toolKind, traceKind, toolKind, traceKind,
			assistantKind, toolKind, userKind, groupKind, toolKind, userKind, assistantKind})
	checkExchanges(t, &replay, []int{1, 5, 6, 10, 13},
		[]string{groupKind, toolKind, userKind, assistantKind, groupKind, toolKind, toolKind, traceKind, traceKind,
			assistantKind, toolKind, userKind, groupKind, toolKind, userKind, assistantKind})
	if !slices.Equal(live.visibleRows(live.total), replay.visibleRows(replay.total)) {
		t.Fatal("collapsed exchanges differ between live projection and replay")
	}

	live.recordCall(core.ToolCall{ID: "old session", Name: "read", Arguments: `{"path":"old.txt"}`})
	live.replaceSession([]core.Event{&core.User{Text: "replacement"}}, "")
	live.recordResult(agent.ToolDone{CallID: "old session", Summary: "stale result", Outcome: core.ToolSucceeded})
	if len(live.exchanges) != 1 || len(live.exchanges[0].calls) != 0 || len(live.calls) != 0 ||
		len(live.blocks) != 1 || live.blocks[0].text != "replacement" {
		t.Fatal("session replacement retained the previous projection")
	}
}

func checkExchanges(t *testing.T, tr *transcript, positions []int, kinds []string) {
	t.Helper()
	gotKinds := make([]string, 0, len(tr.blocks))
	for _, b := range tr.blocks {
		gotKinds = append(gotKinds, b.kind)
	}
	if !slices.Equal(gotKinds, kinds) {
		t.Fatalf("block order = %v, want %v", gotKinds, kinds)
	}
	wantIDs := [][]string{{"legacy"}, {"one", "two", "pending"}, {"pending"}, nil}
	wantResults := []string{"", "first result", "second result", "", "reused ID"}
	if len(tr.exchanges) != len(wantIDs) {
		t.Fatalf("got %d exchanges, want %d", len(tr.exchanges), len(wantIDs))
	}
	position := 0
	for i, exchange := range tr.exchanges {
		if len(exchange.calls) != len(wantIDs[i]) {
			t.Fatalf("exchange %d: got %d calls, want %v", i, len(exchange.calls), wantIDs[i])
		}
		for j, b := range exchange.calls {
			index := positions[position]
			if b != tr.blocks[index] || b.index != index || b.callID != wantIDs[i][j] ||
				b.result != wantResults[position] || (b.outcome == "") != (b.result == "") {
				t.Errorf("exchange %d call %d: block %d, ID %q, status %q, result %q", i, j, b.index, b.callID, b.outcome, b.result)
			}
			position++
		}
	}
}

func TestTranscriptApprovalUsesExchangeCall(t *testing.T) {
	t.Parallel()
	var tr transcript
	tr.addUser("first")
	tr.reasoning(agent.ReasoningProgress{Text: "thinking"})
	tr.expandApproval(core.ToolCall{ID: "one", Name: "bash"}, "echo hello")
	preview := tr.approvalBlock
	tr.recordCall(core.ToolCall{ID: "one", Name: "bash", Arguments: `{"command":"echo hello"}`})
	tr.recordResult(agent.ToolDone{CallID: "one", Summary: "exit code 0", Outcome: core.ToolSucceeded})
	tr.addUser("second")
	tr.resize(80)
	if len(tr.exchanges[0].calls) != 1 || tr.exchanges[0].calls[0] != preview ||
		preview != tr.blocks[2] || preview.index != 2 || preview.callID != "one" ||
		preview.approvalHeader != "" || preview.result != "exit code 0" {
		t.Fatal("preview and result did not share the same call block")
	}
}

func TestToolProjectionDenialsAndMalformedCalls(t *testing.T) {
	t.Parallel()
	live := transcript{width: 80}
	pending := core.ToolCall{ID: "pending", Name: "bash", Arguments: `{"command":`}
	denied := core.ToolCall{ID: "denied", Name: "write", Arguments: `{"path":"note","content":"new"}`}
	failed := core.ToolCall{ID: "failed", Name: "read", Arguments: `{"path":"missing"}`}
	note := "between batches"
	reason := "keep the old \"note\"\nfor now"
	denial := "The user chose to keep the existing file."
	failure := "denied by you"
	for _, event := range []agent.Event{
		agent.TextDelta{Text: "first batch"},
		agent.ToolCall{Call: pending},
		agent.ToolCall{Call: denied},
		agent.ToolDone{CallID: denied.ID, Summary: denial, Outcome: core.ToolDenied, DenialReason: reason},
		agent.Trace{Kind: "info", Text: note},
		agent.TextDelta{Text: "second batch"},
		agent.ToolCall{Call: failed},
		agent.ToolDone{CallID: failed.ID, Summary: failure, Outcome: core.ToolFailed},
	} {
		live.project(event)
	}
	replay := transcript{width: 80}
	replay.replaceSession([]core.Event{
		&core.Assistant{Content: "first batch", ToolCalls: []core.ToolCall{pending, denied}},
		&core.ToolResult{CallID: denied.ID, IsError: true, Display: denial, Outcome: core.ToolDenied, DenialReason: reason},
		&core.Trace{Kind: "info", Text: note},
		&core.Assistant{Content: "second batch", ToolCalls: []core.ToolCall{failed}},
		&core.ToolResult{CallID: failed.ID, IsError: true, Display: failure, Outcome: core.ToolFailed},
	}, "")
	if !slices.Equal(live.visibleRows(80), replay.visibleRows(80)) {
		t.Fatal("live and replay rows differ")
	}
	calls := replay.exchanges[0].calls
	for i, want := range []struct{ status, detail string }{
		{"…", pending.Arguments + "\n\npending"},
		{"⊘", "note\n\ndenied by you\n\n" + reason},
		{"✗", "missing\n\n" + failure},
	} {
		if got := calls[i]; got.outcomeGlyph() != want.status || got.toolDetails() != want.detail ||
			got.toolDetails() != live.exchanges[0].calls[i].toolDetails() {
			t.Errorf("call %d has status %q and details %q", i, got.outcomeGlyph(), got.toolDetails())
		}
	}
	if got := replay.exchanges[0].summary(80); !strings.Contains(got, "1 denied write") {
		t.Fatalf("group summary = %q", got)
	}
	legacy := transcript{width: 80}
	legacy.recordCall(denied)
	legacy.replayResult(&core.ToolResult{CallID: denied.ID, IsError: true, Display: "denied by you: " + strconv.Quote(reason)}, nil)
	if got := legacy.exchanges[0].calls[0]; got.outcome != core.ToolDenied || got.denialReason != reason {
		t.Fatalf("legacy denial = %q, reason = %q", got.outcome, got.denialReason)
	}
}

func TestApprovalPreservesRawAndExtraArguments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		arguments, want string
	}{
		{`{"path":`, `{"path":`},
		{`{"path":"note","content":"new","z":true,"a":"extra"}`, "note\nnew\na: extra\nz: true"},
	} {
		call := core.ToolCall{Name: "write", Arguments: tc.arguments}
		if got := approvalPreview("", call); got != tc.want {
			t.Errorf("approval preview for %q = %q, want %q", tc.arguments, got, tc.want)
		}
	}
}

func savedTrace(t *testing.T, trace core.Trace) core.Event {
	t.Helper()
	data, err := trace.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	event, err := core.UnmarshalEvent(data)
	if err != nil {
		t.Fatal(err)
	}
	return event
}
