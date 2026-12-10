package tool_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/tool"
)

func TestGrepLongAndUnterminatedLines(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	long := strings.Repeat("x", 128*1024) + " hit"
	putFile(t, filepath.Join(root, notesFile), "\r\n"+long+"\r\nhit")
	checkSearchResult(t, tool.New(root, nil), grepTool, map[string]any{patternArg: "hit$"},
		"notes.txt:2:"+long+"\nnotes.txt:3:hit\n", "2 matches")
}

func TestSearchGitScopedStalePaths(t *testing.T) {
	t.Parallel()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for the repository fixture")
	}
	repo := t.TempDir()
	runSearchGit(t, git, repo, "init", "--quiet")
	putSearchFiles(t, repo, map[string]string{
		"workspace/scoped/a/file.txt":   "hit\n",
		"workspace/scoped/a.txt":        "hit\n",
		"workspace/scoped/with\ttab":    "hit\n",
		"workspace/scoped/old/file.txt": "stale\n",
		"workspace/elsewhere/file.txt":  "hit\n",
	})
	runSearchGit(t, git, repo, "add", "--", "workspace/scoped/old/file.txt")
	workspace := filepath.Join(repo, "workspace")
	old := filepath.Join(workspace, "scoped", "old")
	if err := os.Rename(old, filepath.Join(repo, "removed")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../elsewhere", old); err != nil {
		t.Fatal(err)
	}
	runner := tool.New(workspace, nil)
	checkSearchResult(t, runner, globTool, map[string]any{pathArg: "scoped"},
		"scoped/a.txt\nscoped/a/file.txt\nscoped/with\ttab\n", "3 files")
	checkSearchResult(t, runner, grepTool, map[string]any{pathArg: "scoped", patternArg: "hit"},
		"scoped/a.txt:1:hit\nscoped/a/file.txt:1:hit\nscoped/with\ttab:1:hit\n", "3 matches")
}
