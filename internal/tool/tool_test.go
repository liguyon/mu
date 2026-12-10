package tool_test

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

const (
	notesFile     = "notes.txt"
	readTool      = "read"
	editTool      = "edit"
	writeTool     = "write"
	bashTool      = "bash"
	unknownTool   = "search"
	pathArg       = "path"
	startLineArg  = "start_line"
	endLineArg    = "end_line"
	oldStringArg  = "old_string"
	newStringArg  = "new_string"
	contentArg    = "content"
	commandArg    = "command"
	timeoutArg    = "timeout_ms"
	jsonInteger   = "integer"
	jsonString    = "string"
	provideArg    = "provide"
	oneReadLine   = "1 line"
	fourReadLines = "4 lines"
)

type artifacts map[string]string

func (a artifacts) ArtifactPath(id string) string { return a[id] }

func TestRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, notesFile)
	putFile(t, path, "alpha\nbeta\n\ndelta")
	artifactPath := filepath.Join(".mu", "a7")
	if err := os.Mkdir(filepath.Join(root, ".mu"), 0o700); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(root, artifactPath), "stored output\n")
	putFile(t, filepath.Join(root, "empty.txt"), "")
	if err := os.Symlink(notesFile, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	const full = "1: alpha\n2: beta\n3: \n4: delta\n"
	for _, tc := range []struct {
		name      string
		path      string
		bounds    map[string]int
		raw       string
		retrieval string
		summary   string
		firstLine int
	}{
		{name: "relative", path: notesFile, raw: full, retrieval: notesFile, summary: fourReadLines, firstLine: 1},
		{name: "dot", path: "./" + notesFile, raw: full, retrieval: notesFile, summary: fourReadLines, firstLine: 1},
		{name: "absolute", path: path, raw: full, retrieval: notesFile, summary: fourReadLines, firstLine: 1},
		{name: "internal symlink", path: "link.txt", raw: full, retrieval: "link.txt", summary: fourReadLines, firstLine: 1},
		{name: "inclusive", path: notesFile, bounds: map[string]int{startLineArg: 2, endLineArg: 3}, raw: "2: beta\n3: \n", retrieval: notesFile, summary: "2 lines", firstLine: 2},
		{name: "through EOF", path: notesFile, bounds: map[string]int{startLineArg: 4}, raw: "4: delta\n", retrieval: notesFile, summary: oneReadLine, firstLine: 4},
		{name: "from start", path: notesFile, bounds: map[string]int{endLineArg: 1}, raw: "1: alpha\n", retrieval: notesFile, summary: oneReadLine, firstLine: 1},
		{name: "clamp end", path: notesFile, bounds: map[string]int{startLineArg: 4, endLineArg: 90}, raw: "4: delta\n", retrieval: notesFile, summary: oneReadLine, firstLine: 4},
		{name: "artifact by ID", path: "@a7", raw: "1: stored output\n", retrieval: artifactPath, summary: oneReadLine, firstLine: 1},
		{name: "empty", path: "empty.txt", retrieval: "empty.txt", summary: "0 lines", firstLine: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := map[string]any{pathArg: tc.path}
			for key, value := range tc.bounds {
				args[key] = value
			}
			runner := tool.New(root, artifacts{"a7": filepath.Join(root, artifactPath)})
			got := runner.Run(t.Context(), call(t, readTool, args))
			checkSuccess(t, got, core.ToolOutputFileRead, tc.summary)
			if got.Raw != tc.raw || got.FilePath != tc.retrieval || got.FirstLine != tc.firstLine {
				t.Errorf("read = %+v, want output %q from %s line %d", got, tc.raw, tc.retrieval, tc.firstLine)
			}
		})
	}
}

func TestEdit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		old  string
		new  string
		want string
	}{
		{name: "inline", old: "needle", new: "changed", want: "first\na changed here\nlast\n"},
		{name: "multiline", old: " here\nlast", new: " elsewhere", want: "first\na needle elsewhere\n"},
		{name: "delete", old: "needle ", new: "", want: "first\na here\nlast\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, notesFile)
			putFile(t, path, "first\na needle here\nlast\n")
			got := tool.New(root, nil).Run(t.Context(), call(t, editTool, map[string]any{
				pathArg: "./" + notesFile, oldStringArg: tc.old, newStringArg: tc.new,
			}))
			checkSuccess(t, got, core.ToolOutputOther, "1 replacement")
			checkFile(t, path, tc.want)
		})
	}
}

func TestWrite(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		content string
		exists  bool
	}{
		{name: "create", content: "new contents\n"},
		{name: "overwrite", content: "new contents\n", exists: true},
		{name: "empty overwrite", exists: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, notesFile)
			if tc.exists {
				putFile(t, path, "previous contents much longer than the replacement\n")
			}
			got := tool.New(root, nil).Run(t.Context(), call(t, writeTool, map[string]any{pathArg: path, contentArg: tc.content}))
			checkSuccess(t, got, core.ToolOutputOther, "")
			if flagged := strings.Contains(strings.ToLower(got.Summary), "overwrit"); flagged != tc.exists {
				t.Errorf("write summary = %q, want overwrite flag %t", got.Summary, tc.exists)
			}
			checkFile(t, path, tc.content)
		})
	}
}

func call(t *testing.T, name string, args map[string]any) core.ToolCall {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return core.ToolCall{Name: name, Arguments: string(raw)}
}

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("%s contents = %q, want %q", path, got, want)
	}
}

func checkSuccess(t *testing.T, got core.ToolOutput, kind core.ToolOutputKind, summary string) {
	t.Helper()
	if got.IsError || got.Kind != kind {
		t.Fatalf("Run = %+v, want successful %s result", got, kind)
	}
	if !oneLine(got.Summary) || !strings.Contains(got.Summary, summary) {
		t.Errorf("summary = %q, want one line containing %q", got.Summary, summary)
	}
}

func checkError(t *testing.T, got core.ToolOutput, what, why, next string) {
	t.Helper()
	if !got.IsError {
		t.Errorf("Run = %+v, want an error", got)
	}
	if !oneLine(got.Summary) {
		t.Errorf("error summary = %q, want one line", got.Summary)
	}
	for _, fragment := range []string{what, why, next} {
		if !strings.Contains(strings.ToLower(got.Raw), strings.ToLower(fragment)) {
			t.Errorf("error %q is missing %q", got.Raw, fragment)
		}
	}
}

func oneLine(text string) bool {
	return strings.TrimSpace(text) != "" && !strings.ContainsAny(text, "\r\n")
}
