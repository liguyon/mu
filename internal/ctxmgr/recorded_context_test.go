package ctxmgr_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"reflect"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

func TestCompileRecordedContextReplay(t *testing.T) {
	t.Parallel()
	log := readContextFixture(t, "recorded-context.jsonl")
	want := jsontext.Value(readContextFixture(t, "recorded-context.golden.json"))
	if err := want.Compact(); err != nil {
		t.Fatal(err)
	}
	events := decodeHistory(t, log)
	original := decodeHistory(t, log)
	first := ctxmgr.Compile(events)
	for _, got := range []core.Request{first, ctxmgr.Compile(events), ctxmgr.Compile(decodeHistory(t, log))} {
		if encoded := encodeContext(t, got); !bytes.Equal(encoded, want) {
			t.Fatalf("compiled request differs from golden\ngot:  %s\nwant: %s", encoded, want)
		}
	}

	first.Messages[2].ToolCalls[0].Arguments = "{}"
	first.Params.ChatTemplateKwargs["style"] = "changed"
	*first.Params.ReasoningBudget = 0
	properties, ok := first.Tools[0].Parameters["properties"].(map[string]any)
	if !ok {
		t.Fatal("compiled schema properties must remain a JSON object")
	}
	properties["path"] = "changed"
	if !reflect.DeepEqual(events, original) {
		t.Fatal("compiling or changing the returned request modified logged events")
	}
	if got := encodeContext(t, ctxmgr.Compile(events)); !bytes.Equal(got, want) {
		t.Fatal("changing the returned request affected later compilation")
	}
}

func TestCompileStableBetweenRecordedChanges(t *testing.T) {
	t.Parallel()
	events := decodeHistory(t, readContextFixture(t, "recorded-context.jsonl"))
	for _, tc := range []struct {
		name           string
		wantNewContent string
		before, after  int
		unchanged      int
	}{
		{name: "call mask begins at the assistant group", before: 12, after: 13, unchanged: 2, wantNewContent: "I will update and verify them."},
		{name: "append after fold", before: 13, after: 14, unchanged: 10, wantNewContent: "Verified the note."},
		{name: "reload replaces the first message", before: 14, after: 15, unchanged: 0, wantNewContent: "Reloaded instructions."},
		{name: "later fold changes an already masked result", before: 15, after: 16, unchanged: 3, wantNewContent: "write notes.txt · final summary"},
		{name: "append with reload and folds", before: 16, after: 17, unchanged: 11, wantNewContent: "Summarize the verification."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := ctxmgr.Compile(events[:tc.before])
			after := ctxmgr.Compile(events[:tc.after])
			if len(before.Messages) < tc.unchanged || len(after.Messages) <= tc.unchanged {
				t.Fatalf("request message counts before = %d, after = %d, expected a %d-message prefix and a change", len(before.Messages), len(after.Messages), tc.unchanged)
			}
			if !bytes.Equal(encodeContext(t, before.Messages[:tc.unchanged]), encodeContext(t, after.Messages[:tc.unchanged])) {
				t.Errorf("the first %d messages changed", tc.unchanged)
			}
			if tc.unchanged < len(before.Messages) && bytes.Equal(encodeContext(t, before.Messages[tc.unchanged]), encodeContext(t, after.Messages[tc.unchanged])) {
				t.Errorf("message %d should be the first change", tc.unchanged)
			}
			if got := after.Messages[tc.unchanged].Content; got != tc.wantNewContent {
				t.Errorf("message %d content = %q, want %q", tc.unchanged, got, tc.wantNewContent)
			}
		})
	}
}

func TestCompileIgnoresInvalidMaskTargets(t *testing.T) {
	t.Parallel()
	events := []core.Event{
		&core.SessionStart{Head: "System"},
		&core.User{Text: "Keep this request."},
		&core.Assistant{Content: "I will check.", ToolCalls: []core.ToolCall{{ID: "one", Name: "read", Arguments: "{}"}}},
		&core.ToolResult{CallID: "one", Text: "Keep this result."},
		&core.Fold{Masks: []core.Mask{
			{EventIndex: -1, Text: "invalid position"},
			{EventIndex: 0, Text: "system head"},
			{EventIndex: 1, Text: "user message"},
			{EventIndex: 2, Text: "whole assistant message"},
			{EventIndex: 2, CallID: "other", Text: "unmatched call"},
			{EventIndex: 3, CallID: "other", Text: "wrong result ID"},
			{EventIndex: 4, Text: "fold itself"},
			{EventIndex: 6, Text: "future result"},
		}},
		&core.Assistant{ToolCalls: []core.ToolCall{{ID: "two", Name: "read", Arguments: "{}"}}},
		&core.ToolResult{CallID: "two", Text: "Also keep this result."},
	}
	want := ctxmgr.Compile(append(events[:4:4], events[5:]...))
	if got := encodeContext(t, ctxmgr.Compile(events)); !bytes.Equal(got, encodeContext(t, want)) {
		t.Errorf("invalid mask targets changed the request: %s", got)
	}
}

func TestCompileHeadSnapshotPresence(t *testing.T) {
	t.Parallel()
	events := []core.Event{
		&core.SessionStart{
			Wq:              16384,
			Head:            "Initial",
			RequestSettings: &core.RequestSettings{Params: core.Params{ReasoningBudget: new(0)}, MaxTokens: 2048},
			ToolSchemas:     []core.ToolSchema{{Name: "read"}},
		},
		&core.Trace{Kind: "reload", Head: &core.HeadSnapshot{Head: "Legacy reload"}},
		&core.Trace{Kind: "reload", Head: &core.HeadSnapshot{Head: "Clear tools", ToolSchemas: []core.ToolSchema{}}},
	}
	legacy := ctxmgr.Compile(events[:2])
	if legacy.Messages[0].Content != "Legacy reload" || len(legacy.Tools) != 1 || legacy.Tools[0].Name != "read" ||
		legacy.Params.ReasoningBudget == nil || *legacy.Params.ReasoningBudget != 0 || legacy.MaxTokens != 2048 {
		t.Errorf("legacy reload compiled to %+v, want the new system text and previously recorded tools and settings", legacy)
	}
	cleared := ctxmgr.Compile(events)
	if cleared.Messages[0].Content != "Clear tools" || cleared.Tools == nil || len(cleared.Tools) != 0 {
		t.Errorf("explicit tool-free reload compiled to %+v, want a new system message and an explicit empty tool list", cleared)
	}
}

func readContextFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func encodeContext(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return data
}
