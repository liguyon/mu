package tool_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

func TestRepairEscapedSingleQuotedString(t *testing.T) {
	t.Parallel()
	runner := tool.New(t.TempDir(), nil)
	input := core.ToolCall{
		Name:      writeTool,
		Arguments: `{'path':'notes.txt','content':'it\'s "quoted",} \\ \n',}`,
	}
	checkRepair(t, runner, input, map[string]any{
		pathArg: notesFile, contentArg: "it's \"quoted\",} \\ \n",
	}, true)
}

func TestRepairAbsolutePathWithSymlinkParent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "dir")
	child := filepath.Join(dir, "child")
	if err := os.MkdirAll(child, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	putFile(t, filepath.Join(dir, notesFile), "resolved target\n")
	putFile(t, filepath.Join(root, notesFile), "lexically cleaned target\n")

	relative := "link" + string(filepath.Separator) + ".." + string(filepath.Separator) + notesFile
	runner := tool.New(root, nil)
	input := call(t, readTool, map[string]any{pathArg: root + string(filepath.Separator) + relative})
	repaired := checkRepair(t, runner, input, map[string]any{pathArg: relative}, true)
	want := runner.Run(t.Context(), input)
	got := runner.Run(t.Context(), repaired)
	checkSuccess(t, got, core.ToolOutputFileRead, want.Summary)
	if got.Raw != want.Raw || got.Raw != "1: resolved target\n" ||
		got.FilePath != want.FilePath || got.FirstLine != want.FirstLine {
		t.Errorf("repaired read = %+v, direct read = %+v", got, want)
	}
}

func TestEditPreservesMixedLineEndings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, notesFile)
	putFile(t, path, "before\n  alpha\r\n    beta\nend\r\n")
	got := tool.New(root, nil).Run(t.Context(), call(t, editTool, map[string]any{
		pathArg: notesFile, oldStringArg: "alpha\n  beta\n", newStringArg: "gamma\n  delta\nextra\n",
	}))
	checkSuccess(t, got, core.ToolOutputOther, "1 replacement")
	checkFile(t, path, "before\n  gamma\r\n    delta\n  extra\nend\r\n")
}
