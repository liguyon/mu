package tool_test

import (
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

func TestWorkspaceConfinement(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "workspace")
	outside := filepath.Join(parent, "workspace-sibling")
	for _, dir := range []string{root, outside} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	outsideFile := filepath.Join(outside, notesFile)
	putFile(t, outsideFile, "unchanged")
	if err := os.Symlink(filepath.Join("..", "workspace-sibling"), filepath.Join(root, "external")); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{outsideFile, "../workspace-sibling/" + notesFile, "external/" + notesFile} {
		t.Run(path, func(t *testing.T) {
			runner := tool.New(root, nil)
			for _, name := range []string{readTool, editTool, writeTool} {
				t.Run(name, func(t *testing.T) {
					args := map[string]any{pathArg: path}
					switch name {
					case editTool:
						args[oldStringArg], args[newStringArg] = "unchanged", "modified"
					case writeTool:
						args[contentArg] = "modified"
					}
					got := runner.Run(t.Context(), call(t, name, args))
					checkError(t, got, name, "outside", "inside the workspace")
				})
				checkFile(t, outsideFile, "unchanged")
			}
		})
	}
	runner := tool.New(root, artifacts{"a1": outsideFile})
	checkError(t, runner.Run(t.Context(), call(t, readTool, map[string]any{pathArg: "@a1"})), readTool, "outside", "inside the workspace")
	got := runner.Run(t.Context(), call(t, writeTool, map[string]any{pathArg: "external/new.txt", contentArg: "new"}))
	checkError(t, got, writeTool, "outside", "inside the workspace")
	if _, err := os.Stat(filepath.Join(outside, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("outside file must not be created, stat returned %v", err)
	}
}

func TestToolErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		tool string
		args string
		what string
		why  string
		next string
	}{
		{name: "unknown tool", tool: unknownTool, args: `{}`, what: "unknown tool", why: unknownTool, next: "use"},
		{name: "bad JSON", tool: readTool, args: `{"path":`, what: readTool, why: "invalid JSON", next: provideArg},
		{name: "missing path", tool: readTool, args: `{}`, what: readTool, why: "path is required", next: provideArg},
		{name: "missing file", tool: readTool, args: `{"path":"absent.txt"}`, what: readTool, why: "does not exist", next: "check the path"},
		{name: "directory", tool: readTool, args: `{"path":"."}`, what: readTool, why: "directory", next: "use a file"},
		{name: "reversed range", tool: readTool, args: `{"path":"notes.txt","start_line":3,"end_line":2}`, what: readTool, why: endLineArg, next: "at or after start_line"},
		{name: "zero start", tool: readTool, args: `{"path":"notes.txt","start_line":0}`, what: readTool, why: startLineArg, next: "positive"},
		{name: "past EOF", tool: readTool, args: `{"path":"notes.txt","start_line":8}`, what: readTool, why: "file has 5 lines", next: "choose a start_line"},
		{name: "unresolved artifact", tool: readTool, args: `{"path":"@a8"}`, what: "read @a8", why: "artifact", next: "use an existing artifact"},
		{name: "no resolver", tool: readTool, args: `{"path":"@a1"}`, what: "read @a1", why: "artifact", next: "use a workspace path"},
		{name: "no edit match", tool: editTool, args: `{"path":"notes.txt","old_string":"some  text","new_string":"x"}`, what: editTool, why: "old_string does not match", next: "copy the exact"},
		{name: "ambiguous edit", tool: editTool, args: `{"path":"notes.txt","old_string":"some text","new_string":"x"}`, what: "matches 3 places", why: "lines 1, 3, 5", next: "add surrounding lines"},
		{name: "empty edit needle", tool: editTool, args: `{"path":"notes.txt","old_string":"","new_string":"x"}`, what: editTool, why: "old_string is empty", next: "provide a nonempty"},
		{name: "missing write content", tool: writeTool, args: `{"path":"notes.txt"}`, what: writeTool, why: "content is required", next: provideArg},
		{name: "missing write parent", tool: writeTool, args: `{"path":"missing/new.txt","content":"x"}`, what: writeTool, why: "parent directory", next: "create the directory"},
		{name: "missing command", tool: bashTool, args: `{}`, what: bashTool, why: "command is required", next: provideArg},
		{name: "invalid timeout", tool: bashTool, args: `{"command":"true","timeout_ms":0}`, what: bashTool, why: timeoutArg, next: "positive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			const original = "some text\nx\nsome text\ny\nsome text\n"
			path := filepath.Join(root, notesFile)
			putFile(t, path, original)
			var resolver tool.Resolver
			if tc.name == "unresolved artifact" {
				resolver = artifacts{"a1": path}
			}
			runner := tool.New(root, resolver)
			got := runner.Run(t.Context(), core.ToolCall{Name: tc.tool, Arguments: tc.args})
			checkError(t, got, tc.what, tc.why, tc.next)
			if tc.tool == unknownTool {
				for _, name := range []string{readTool, editTool, writeTool, bashTool, grepTool, globTool} {
					if !strings.Contains(got.Raw, name) {
						t.Errorf("unknown-tool error missing available tool %q", name)
					}
				}
			}
			checkFile(t, path, original)
		})
	}
}

func TestSchemas(t *testing.T) {
	t.Parallel()
	schemas := tool.New(t.TempDir(), nil).Schemas()
	want := map[string]struct {
		properties map[string]string
		required   []string
	}{
		readTool:  {properties: map[string]string{pathArg: jsonString, startLineArg: jsonInteger, endLineArg: jsonInteger}, required: []string{pathArg}},
		editTool:  {properties: map[string]string{pathArg: jsonString, oldStringArg: jsonString, newStringArg: jsonString}, required: []string{newStringArg, oldStringArg, pathArg}},
		writeTool: {properties: map[string]string{pathArg: jsonString, contentArg: jsonString}, required: []string{contentArg, pathArg}},
		bashTool:  {properties: map[string]string{commandArg: jsonString, timeoutArg: jsonInteger}, required: []string{commandArg}},
		grepTool:  {properties: map[string]string{patternArg: jsonString, pathArg: jsonString}, required: []string{patternArg}},
		globTool:  {properties: map[string]string{patternArg: jsonString, pathArg: jsonString}},
	}
	for _, schema := range schemas {
		expected, ok := want[schema.Name]
		if !ok {
			t.Errorf("unexpected or repeated schema %q", schema.Name)
			continue
		}
		delete(want, schema.Name)
		if strings.TrimSpace(schema.Description) == "" {
			t.Errorf("%s schema is missing a description", schema.Name)
		}
		checkSchema(t, schema, expected.properties, expected.required)
	}
	for name := range want {
		t.Errorf("missing %s schema", name)
	}
}

func checkSchema(t *testing.T, schema core.ToolSchema, properties map[string]string, required []string) {
	t.Helper()
	raw, err := json.Marshal(schema.Parameters)
	if err != nil {
		t.Fatal(err)
	}
	var params struct {
		Type       string `json:"type"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		t.Fatal(err)
	}
	slices.Sort(params.Required)
	if params.Type != "object" || len(params.Properties) != len(properties) || !slices.Equal(params.Required, required) {
		t.Errorf("%s parameter schema = %s, want object with properties %v and required %v", schema.Name, raw, properties, required)
	}
	for name, kind := range properties {
		if got := params.Properties[name].Type; got != kind {
			t.Errorf("%s.%s type = %q, want %q", schema.Name, name, got, kind)
		}
	}
}

func TestDescribe(t *testing.T) {
	t.Parallel()
	runner := tool.New(t.TempDir(), nil)
	for _, tc := range []struct {
		name string
		args map[string]any
		want string
	}{
		{name: readTool, args: map[string]any{pathArg: "./" + notesFile, startLineArg: 2, endLineArg: 4}, want: "read notes.txt 2-4"},
		{name: readTool, args: map[string]any{pathArg: "@a1"}, want: "read @a1"},
		{name: editTool, args: map[string]any{pathArg: notesFile, oldStringArg: "old\ntext", newStringArg: "new\ntext"}, want: "edit notes.txt"},
		{name: writeTool, args: map[string]any{pathArg: notesFile, contentArg: "first\nsecond"}, want: "write notes.txt"},
		{name: bashTool, args: map[string]any{commandArg: "echo first\necho second"}, want: "bash echo first echo second"},
		{name: grepTool, args: map[string]any{patternArg: "token [0-9]+", pathArg: "./docs"}, want: "grep token [0-9]+ docs"},
		{name: globTool, args: map[string]any{patternArg: "*.txt", pathArg: "./docs"}, want: "glob *.txt docs"},
		{name: globTool, args: map[string]any{pathArg: "./docs"}, want: "glob docs"},
	} {
		got := runner.Describe(call(t, tc.name, tc.args))
		if got != tc.want {
			t.Errorf("Describe(%s, %v) = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}
