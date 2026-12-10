package tool_test

import (
	"encoding/json/v2"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

func TestRepairArguments(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, notesFile)
	putFile(t, path, "alpha\nbeta\n")
	runner := tool.New(root, nil)
	for _, tc := range []struct {
		want      map[string]any
		name      string
		input     core.ToolCall
		wantNotes bool
	}{
		{
			name:      "combined syntax and field repairs",
			input:     core.ToolCall{ID: "call-read", Name: readTool, Arguments: "{'path':'./notes.txt','start_line':'2','end_line':2,'extra':true,}"},
			want:      map[string]any{pathArg: notesFile, startLineArg: float64(2), endLineArg: float64(2)},
			wantNotes: true,
		},
		{
			name:      "literal newline and quoted punctuation",
			input:     core.ToolCall{ID: "call-write", Name: writeTool, Arguments: "{\"path\":\"notes.txt\",\"content\":\"first,'quoted'}\nsecond\",}"},
			want:      map[string]any{pathArg: notesFile, contentArg: "first,'quoted'}\nsecond"},
			wantNotes: true,
		},
		{
			name:  "strict JSON preserves strings",
			input: core.ToolCall{ID: "call-valid", Name: writeTool, Arguments: "{\"path\":\"notes.txt\",\"content\":\"true\"}"},
			want:  map[string]any{pathArg: notesFile, contentArg: "true"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repaired := checkRepair(t, runner, tc.input, tc.want, tc.wantNotes)
			if tc.input.Name == readTool {
				got := runner.Run(t.Context(), repaired)
				checkSuccess(t, got, core.ToolOutputFileRead, oneReadLine)
				if got.Raw != "2: beta\n" {
					t.Errorf("repaired read = %q, want line 2", got.Raw)
				}
			}
			checkFile(t, path, "alpha\nbeta\n")
		})
	}
}

func TestRepairPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	runner := tool.New(root, nil)
	for _, tc := range []struct {
		name      string
		input     string
		want      string
		wantNotes bool
	}{
		{name: "leading dots", input: "././" + notesFile, want: notesFile, wantNotes: true},
		{name: "absolute workspace path", input: filepath.Join(root, notesFile), want: notesFile, wantNotes: true},
		{name: "artifact alias", input: "@a7", want: "@a7"},
		{name: "skill alias", input: "skill:guide", want: "skill:guide"},
		{name: "parent after link", input: "link/../" + notesFile, want: "link/../" + notesFile},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			input := call(t, readTool, map[string]any{pathArg: tc.input})
			checkRepair(t, runner, input, map[string]any{pathArg: tc.want}, tc.wantNotes)
		})
	}

	putFile(t, filepath.Join(root, "@a7"), "workspace file\n")
	input := call(t, readTool, map[string]any{pathArg: filepath.Join(root, "@a7")})
	repaired := checkRepair(t, runner, input, map[string]any{pathArg: "./@a7"}, true)
	got := runner.Run(t.Context(), repaired)
	checkSuccess(t, got, core.ToolOutputFileRead, oneReadLine)
	if got.Raw != "1: workspace file\n" {
		t.Errorf("repaired read = %q, want workspace file contents", got.Raw)
	}
}

func TestRepairErrors(t *testing.T) {
	t.Parallel()
	runner := tool.New(t.TempDir(), nil)
	outside := call(t, readTool, map[string]any{pathArg: filepath.Join(t.TempDir(), notesFile)})
	for _, tc := range []struct {
		name   string
		input  core.ToolCall
		reason string
		next   string
	}{
		{name: "incomplete JSON", input: core.ToolCall{Name: readTool, Arguments: "{\"path\":"}, reason: "JSON", next: "provide"},
		{name: "missing required field", input: core.ToolCall{Name: readTool, Arguments: "{}"}, reason: "required", next: "provide"},
		{name: "unsupported coercion", input: core.ToolCall{Name: readTool, Arguments: "{\"path\":\"notes.txt\",\"start_line\":\"2.5\"}"}, reason: "integer", next: "provide"},
		{name: "duplicate key", input: core.ToolCall{Name: readTool, Arguments: "{\"path\":\"one\",\"path\":\"two\"}"}, reason: "duplicate", next: "provide"},
		{name: "outside workspace", input: outside, reason: "outside", next: "workspace"},
		{name: "unknown tool", input: core.ToolCall{Name: unknownTool, Arguments: "{}"}, reason: "unknown tool", next: "use"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := runner.Repair(tc.input)
			if err == nil {
				t.Fatal("Repair succeeded, want an actionable error")
			}
			fragments := []string{tc.input.Name, tc.reason, tc.next}
			if tc.input.Name == unknownTool {
				for _, schema := range runner.Schemas() {
					fragments = append(fragments, schema.Name)
				}
			} else {
				fragments = append(fragments, "schema", "properties", startLineArg, endLineArg, "required")
			}
			for _, fragment := range fragments {
				if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(fragment)) {
					t.Errorf("Repair error %q is missing %q", err, fragment)
				}
			}
		})
	}
}

func checkRepair(t *testing.T, runner *tool.Runner, input core.ToolCall, want map[string]any, wantNotes bool) core.ToolCall {
	t.Helper()
	got, notes, err := runner.Repair(input)
	if err != nil {
		t.Fatalf("Repair: %v", err)
	}
	if got.ID != input.ID || got.Name != input.Name {
		t.Errorf("Repair changed the call ID or name: %+v", got)
	}
	var args map[string]any
	if decodeErr := json.Unmarshal([]byte(got.Arguments), &args); decodeErr != nil {
		t.Errorf("Repair returned invalid arguments %q: %v", got.Arguments, decodeErr)
	} else if !reflect.DeepEqual(args, want) {
		t.Errorf("repaired arguments = %v, want %v", args, want)
	}
	if (len(notes) > 0) != wantNotes {
		t.Errorf("repair notes = %q, want notes present: %t", notes, wantNotes)
	}
	again, againNotes, err := runner.Repair(input)
	if err != nil || again != got || !slices.Equal(againNotes, notes) {
		t.Errorf("second Repair = %+v, %q, %v, want %+v, %q, nil", again, againNotes, err, got, notes)
	}
	return got
}
