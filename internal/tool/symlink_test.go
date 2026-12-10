package tool_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/liguyon/mu/internal/tool"
)

func TestWriteThroughInternalSymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, notesFile)
	putFile(t, target, "previous")
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	runner := tool.New(root, nil)
	got := runner.Run(t.Context(), call(t, writeTool, map[string]any{pathArg: link, contentArg: "updated"}))
	if got.IsError {
		t.Fatal(got.Raw)
	}
	checkFile(t, target, "updated")
	if referent, err := os.Readlink(link); err != nil || referent != target {
		t.Errorf("link target = %q, err = %v, want %q", referent, err, target)
	}
}

func TestParentStepAfterEscapingSymlink(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := t.TempDir()
	putFile(t, filepath.Join(root, notesFile), "original")
	if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	runner := tool.New(root, nil)
	got := runner.Run(t.Context(), call(t, writeTool, map[string]any{
		pathArg: "link/../" + notesFile, contentArg: "updated",
	}))
	checkError(t, got, writeTool, "outside", "inside the workspace")
	checkFile(t, filepath.Join(root, notesFile), "original")
}
