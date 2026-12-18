package core

import (
	"encoding/json"
	"encoding/json/jsontext"
	"reflect"
	"testing"
	"time"
)

func TestEventJSONRoundTrip(t *testing.T) {
	t.Parallel()
	const callID = "call_1"
	head := HeadSnapshot{Head: "system instructions\n", ToolSchemaHash: "abcdef"}
	cases := []struct {
		name  string
		event Event
		json  string
	}{
		{
			name: "session_start",
			event: &SessionStart{
				StartedAt:     time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC),
				FormatVersion: SessionFormatVersion,
				Model:         "local", W: 65_536, Ceiling: 32_768, Wq: 32_768, HeadSnapshot: head,
			},
			json: `{"type":"session_start","started_at":"2026-12-09T20:00:00Z","model":"local","format_version":1,"w":65536,"ceiling":32768,"wq":32768,"head":"system instructions\n","tool_schema_hash":"abcdef"}`,
		},
		{
			name:  "user",
			event: &User{Text: "preview", Display: "/explain", ArtifactID: "a1", Truncation: "[elided]"},
			json:  `{"type":"user","text":"preview","display":"/explain","artifact_id":"a1","truncation":"[elided]"}`,
		},
		{
			name: "assistant",
			event: &Assistant{
				Content:      "I will read it.",
				RawToolCalls: []ToolCall{{ID: callID, Name: "read", Arguments: `{"path":"a.go",}`}},
				ToolCalls:    []ToolCall{{ID: callID, Name: "read", Arguments: `{"path":"a.go"}`}},
			},
			json: `{"type":"assistant","content":"I will read it.","raw_tool_calls":[{"id":"call_1","name":"read","arguments":"{\"path\":\"a.go\",}"}],"tool_calls":[{"id":"call_1","name":"read","arguments":"{\"path\":\"a.go\"}"}]}`,
		},
		{
			name:  "assistant without calls",
			event: &Assistant{Content: "Done."},
			json:  `{"type":"assistant","content":"Done.","raw_tool_calls":null,"tool_calls":null}`,
		},
		{
			name:  "tool_result",
			event: &ToolResult{CallID: callID, Text: "output", ArtifactID: "a2", Truncation: "[elided]", IsError: true, Summary: "exit 1"},
			json:  `{"type":"tool_result","call_id":"call_1","text":"output","artifact_id":"a2","truncation":"[elided]","is_error":true,"summary":"exit 1"}`,
		},
		{
			name:  "fold",
			event: &Fold{Masks: []Mask{{EventIndex: 2, CallID: callID, Text: "edit a.go · updated"}}},
			json:  `{"type":"fold","masks":[{"event_index":2,"call_id":"call_1","text":"edit a.go · updated"}]}`,
		},
		{
			name:  "trace",
			event: &Trace{Kind: "warn", Text: "reloaded head", Head: &head},
			json:  `{"type":"trace","kind":"warn","text":"reloaded head","head":{"head":"system instructions\n","tool_schema_hash":"abcdef"}}`,
		},
		{
			name: "approval pause",
			event: &Trace{Kind: "stop", Text: "approval required", Approval: &ApprovalStop{
				ID: "token", SessionID: "session", AssistantIndex: 2, CallIndex: 0, Iterations: 3,
				Recent: []ApprovalCallKey{{Name: "bash", Arguments: "{}"}}, Corrected: true,
			}},
			json: `{"type":"trace","kind":"stop","text":"approval required","approval":{"id":"token","session_id":"session","assistant_index":2,"call_index":0,"iterations":3,"recent":[{"name":"bash","arguments":"{}"}],"corrected":true}}`,
		},
		{
			name: "approval decision",
			event: &Trace{Kind: ApprovalDecisionTraceKind, Head: &HeadSnapshot{ToolSchemas: []ToolSchema{}},
				Decision: &ApprovalDecision{ID: "token", Reason: " Review the diff.\n"}},
			json: `{"type":"trace","kind":"approval_decision","text":"","head":{"head":"","tool_schema_hash":"","tool_schemas":[]},"decision":{"id":"token","allow":false,"reason":" Review the diff.\n"}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			data, marshalErr := json.Marshal(tc.event)
			if marshalErr != nil {
				t.Fatal(marshalErr)
			}
			actualJSON := jsontext.Value(data).Clone()
			expectedJSON := jsontext.Value(tc.json)
			if err := actualJSON.Canonicalize(); err != nil {
				t.Fatal(err)
			}
			if err := expectedJSON.Canonicalize(); err != nil {
				t.Fatal(err)
			}
			if string(actualJSON) != string(expectedJSON) {
				t.Fatalf("marshal = %s, want %s", data, tc.json)
			}

			got, err := UnmarshalEvent(data)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.event) {
				t.Errorf("round trip = %#v, want %#v", got, tc.event)
			}
		})
	}
}

func TestUnmarshalEventAcceptsAdditionalFields(t *testing.T) {
	t.Parallel()

	got, err := UnmarshalEvent([]byte(`{"type":"user","text":"hello","future_field":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if want := (&User{Text: "hello"}); !reflect.DeepEqual(got, want) {
		t.Errorf("unmarshal = %#v, want %#v", got, want)
	}
}

func TestUnmarshalEventRejectsInvalidRecords(t *testing.T) {
	t.Parallel()

	for _, input := range []string{
		`{"type":"user"`,
		`{}`,
		`{"type":"unknown"}`,
		`{"type":"user","text":1}`,
		`{"type":"trace","kind":"approval_decision","decision":{"id":"token"}}`,
	} {
		if _, err := UnmarshalEvent([]byte(input)); err == nil {
			t.Errorf("expected an error for %s", input)
		}
	}
}

func TestDecodeLegacyFoldWarning(t *testing.T) {
	t.Parallel()
	event, err := UnmarshalEvent([]byte(`{"type":"trace","kind":"warn","text":"fold exhausted; 123 tokens of prompt room remain"}`))
	if err != nil {
		t.Fatal(err)
	}
	trace, ok := event.(*Trace)
	if !ok || trace.Notice == nil || trace.Notice.Type != TraceFoldExhausted {
		t.Fatalf("legacy fold warning = %#v", trace)
	}
}
