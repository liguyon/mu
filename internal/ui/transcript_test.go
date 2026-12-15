package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestTranscriptLiveAndReplayAgree(t *testing.T) {
	t.Parallel()
	live := transcript{width: 28, follow: true}
	live.project(agent.UserRecorded{Display: "/inspect file"})
	live.project(agent.State{Activity: "generating"})
	for _, delta := range []string{"Checking this sample.", "\nSecond line with a", " long word.", "\n"} {
		live.project(agent.TextDelta{Text: delta})
	}
	live.project(agent.ToolCall{CallID: "one", Description: "read sample.go"})
	live.project(agent.ToolCall{CallID: "two", Description: "bash echo first echo last"})
	live.project(agent.ToolDone{CallID: "two", Summary: "file missing", IsError: true})
	live.project(agent.ToolDone{CallID: "one", Summary: "3 lines", Counted: true, RetainedTokens: 24, ArtifactID: "a1"})
	live.project(agent.Trace{Kind: "info", Text: "done"})

	replay := transcript{width: 28, follow: true}
	replay.replaceSession([]core.Event{
		&core.User{Text: "expanded skill body", Display: "/inspect file"},
		&core.Assistant{Content: "Checking this sample.\nSecond line with a long word.\n", ToolCalls: []core.ToolCall{
			{ID: "one", Name: "read", Arguments: `{"path":"sample.go"}`},
			{ID: "two", Name: "bash", Arguments: `{"command":"echo first\necho last"}`},
		}},
		&core.ToolResult{CallID: "two", Summary: "file missing", IsError: true},
		&core.ToolResult{CallID: "one", Summary: "@a1 · 3 lines · 24 tok", ArtifactID: "a1"},
		&core.Trace{Kind: "info", Text: "done"},
	}, "")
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
	if strings.Count(view, "entry-") != rows/2+rows%2 || !strings.Contains(view, "entry-499") {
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
	live.project(agent.ToolCall{CallID: "search", Description: "grep Fold internal"})
	live.project(agent.ToolCall{CallID: "write", Description: "write note.txt"})
	live.project(agent.ToolDone{CallID: "search", Summary: "capped", Counted: true, RetainedTokens: 2023, ArtifactID: "a2"})
	live.project(agent.Trace{Kind: "cut", Text: cut})
	live.project(agent.Trace{Kind: "warn", Text: overwrite})
	live.project(agent.ToolDone{CallID: "write", Summary: "result metering unavailable", IsError: true})
	live.project(agent.Trace{Kind: "cut", Text: "output cut off at 100 tokens"})

	var replay transcript
	replay.width = 100
	replay.replaceSession([]core.Event{
		&core.Assistant{ToolCalls: calls},
		&core.ToolResult{CallID: "search", Summary: "@a2 · 100 matches · 2914 tok · cut", Truncation: "[30 lines elided]", ArtifactID: "a2"},
		&core.Trace{Kind: "cut", Text: cut},
		&core.Trace{Kind: "warn", Text: overwrite},
		&core.ToolResult{CallID: "write", Summary: "result metering unavailable", IsError: true},
		&core.Trace{Kind: "cut", Text: "output cut off at 100 tokens"},
	}, "")
	if got := replay.visibleRows(100); !slices.Equal(got, live.visibleRows(100)) {
		t.Fatalf("replayed rows = %v, live rows = %v", got, live.visibleRows(100))
	}
	if len(live.blocks) != 3 || live.blocks[0].result != "capped · 2.0k tok → @a2" ||
		live.blocks[1].result != "overwrote file · result metering unavailable" ||
		live.blocks[2].text != "cut: output cut off at 100 tokens" {
		t.Fatalf("unexpected transcript rows: %v", live.visibleRows(100))
	}
}
