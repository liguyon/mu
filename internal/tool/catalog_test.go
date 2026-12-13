package tool

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/core"
)

func TestParseSelection(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		list string
		want []string
	}{
		{"all", []string{"read", "edit", "write", "bash", "grep", "glob"}},
		{"none", nil},
		{"grep", []string{"grep"}},
		{"glob,read,grep", []string{"read", "grep", "glob"}},
	} {
		runner := selectedRunner(t, tc.list, nil)
		checkSchemaNames(t, runner, tc.want)
	}
	for _, list := range []string{"", ",read", "read,", "read,,glob", " read", "read ,glob", "read,\tglob",
		"read\n", "read,read", "missing", "Read", "all,read", "read,none", "all,none"} {
		if _, err := ParseSelection(list); err == nil {
			t.Errorf("ParseSelection(%q) accepted invalid input", list)
		}
	}
	reordered := schemaJSON(t, selectedRunner(t, "glob,read,grep", nil))
	ordered := schemaJSON(t, selectedRunner(t, "read,grep,glob", nil))
	if reordered != ordered {
		t.Errorf("reordered schemas = %s, want %s", reordered, ordered)
	}
}

func TestSelectionFromNames(t *testing.T) {
	t.Parallel()
	names := []string{"glob", "read", "grep"}
	selection, err := SelectionFromNames(names)
	if err != nil {
		t.Fatal(err)
	}
	names[0] = "bash"
	checkSchemaNames(t, NewSelected(t.TempDir(), nil, selection), []string{"glob", "read", "grep"})
	empty, err := SelectionFromNames(nil)
	if err != nil {
		t.Fatal(err)
	}
	checkSchemaNames(t, NewSelected(t.TempDir(), nil, empty), nil)
	if _, err := SelectionFromNames([]string{"read", "missing"}); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("SelectionFromNames error = %v, want the missing tool name", err)
	}
}

func TestSelectedSchemasAreIndependent(t *testing.T) {
	t.Parallel()
	runner := New(t.TempDir(), nil)
	checkSchemaNames(t, runner, []string{"read", "edit", "write", "bash", "grep", "glob"})
	for _, empty := range []*Runner{NewSelected(t.TempDir(), nil, Selection{}), selectedRunner(t, "none", nil)} {
		if got := schemaJSON(t, empty); got != "[]" {
			t.Errorf("empty schemas = %s, want []", got)
		}
	}
	original := schemaJSON(t, runner)
	schemas := runner.Schemas()
	required, hasRequired := schemas[0].Parameters["required"].([]string)
	properties, hasProperties := schemas[0].Parameters["properties"].(map[string]property)
	if !hasRequired || !hasProperties {
		t.Fatalf("unexpected schema parameters: %v", schemas[0].Parameters)
	}
	required[0] = "changed"
	delete(properties, pathArg)
	delete(schemas[0].Parameters, "type")
	schemas[0] = core.ToolSchema{}
	if got := schemaJSON(t, runner); got != original {
		t.Errorf("schema mutations changed runner schemas: %s", got)
	}
}

type forbiddenResolver struct {
	t *testing.T
}

func (r forbiddenResolver) ArtifactPath(string) string {
	r.t.Fatal("disabled read reached artifact resolver")
	return ""
}

func (r forbiddenResolver) ReadSkill(string, string) (string, string, error) {
	r.t.Fatal("disabled read reached skill resolver")
	return "", "", nil
}

func TestSelectedRunnerEnforcesMembership(t *testing.T) {
	t.Parallel()
	resolver := forbiddenResolver{t}
	selection, err := SelectionFromNames([]string{"glob", "grep"})
	if err != nil {
		t.Fatal(err)
	}
	runner := NewSelected(t.TempDir(), resolver, selection)
	for _, tc := range []struct {
		runner *Runner
		name   string
		args   string
		want   string
	}{
		{runner, "write", "{", `disabled tool "write". Use one of glob, grep`},
		{runner, "missing", "{", `unknown tool "missing". Use one of glob, grep`},
		{runner, "read", `{"path":"@a1"}`, `disabled tool "read". Use one of glob, grep`},
		{runner, "read", `{"path":"skill:example"}`, `disabled tool "read". Use one of glob, grep`},
		{selectedRunner(t, "none", resolver), "read", "{", `disabled tool "read". No tools are enabled`},
	} {
		call := core.ToolCall{ID: "original", Name: tc.name, Arguments: tc.args}
		got, notes, err := tc.runner.Repair(call)
		if got != call || len(notes) != 0 || err == nil || err.Error() != tc.want {
			t.Errorf("Repair(%+v) = %+v, %v, %v, want unchanged call and %q", call, got, notes, err, tc.want)
		}
		if result := tc.runner.Run(t.Context(), call); !result.IsError || result.Raw != tc.want {
			t.Errorf("Run(%+v) = %+v, want error %q", call, result, tc.want)
		}
	}
}

func TestSelectedRunnerRepairsAndRunsEnabledTool(t *testing.T) {
	t.Parallel()
	runner := selectedRunner(t, "read", nil)
	if err := os.WriteFile(filepath.Join(runner.root, "note"), []byte("first\nsecond\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	call, notes, err := runner.Repair(core.ToolCall{Name: "read", Arguments: `{"path":"note","start_line":"2"}`})
	if err != nil || len(notes) != 1 {
		t.Fatalf("Repair returned %v, %v, want one conversion and no error", notes, err)
	}
	if result := runner.Run(t.Context(), call); result.IsError || result.Raw != "2: second\n" {
		t.Errorf("Run returned %+v, want the second line", result)
	}
}

func selectedRunner(t *testing.T, list string, resolver Resolver) *Runner {
	t.Helper()
	selection, err := ParseSelection(list)
	if err != nil {
		t.Fatal(err)
	}
	return NewSelected(t.TempDir(), resolver, selection)
}

func schemaJSON(t *testing.T, runner *Runner) string {
	t.Helper()
	raw, err := json.Marshal(runner.Schemas(), json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func checkSchemaNames(t *testing.T, runner *Runner, want []string) {
	t.Helper()
	var names []string
	for _, schema := range runner.Schemas() {
		names = append(names, schema.Name)
	}
	if !slices.Equal(names, want) {
		t.Errorf("schema names = %v, want %v", names, want)
	}
}
