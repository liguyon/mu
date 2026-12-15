package tool_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

const (
	grepTool   = "grep"
	globTool   = "glob"
	patternArg = "pattern"
)

func TestGlob(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	putSearchFiles(t, root, map[string]string{
		".git/hidden.txt": "", "docs/z.txt": "", "docs/a.md": "",
		"docs/sub/b.txt": "", "top.txt": "",
	})
	for _, tc := range []struct {
		name    string
		args    map[string]any
		raw     string
		summary string
	}{
		{name: "default", args: map[string]any{}, raw: "docs/a.md\ndocs/sub/b.txt\ndocs/z.txt\ntop.txt\n", summary: "4 files"},
		{name: "directory", args: map[string]any{pathArg: "./docs"}, raw: "docs/a.md\ndocs/sub/b.txt\ndocs/z.txt\n", summary: "3 files"},
		{name: "root pattern", args: map[string]any{patternArg: "*.txt"}, raw: "top.txt\n", summary: "1 file"},
		{name: "pattern", args: map[string]any{patternArg: "docs/*.txt"}, raw: "docs/z.txt\n", summary: "1 file"},
		{
			name: "pattern relative to absolute directory",
			args: map[string]any{pathArg: filepath.Join(root, "docs"), patternArg: "sub/*.txt"},
			raw:  "docs/sub/b.txt\n", summary: "1 file",
		},
		{name: "no files match", args: map[string]any{patternArg: "*.go"}, summary: "0 files"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkSearchResult(t, tool.New(root, nil), globTool, tc.args, tc.raw, tc.summary)
		})
	}
}

func TestGlobRecursive(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	putSearchFiles(t, root, map[string]string{
		"SKILL.md": "", "internal/SKILL.md": "", "internal/sub/deep/SKILL.md": "",
		"internal/sub/file-extra.md": "", "file.md": "", "file*.md": "",
	})
	runner := tool.New(root, nil)
	allSkills := "SKILL.md\ninternal/SKILL.md\ninternal/sub/deep/SKILL.md\n"
	internalFiles := "internal/SKILL.md\ninternal/sub/deep/SKILL.md\ninternal/sub/file-extra.md\n"
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: "**/SKILL.md"}, allSkills, "3 files")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: "**/**/SKILL.md"}, allSkills, "3 files")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: "**/internal/**"}, internalFiles, "3 files")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: "**/SKILL.md", pathArg: "internal"},
		"internal/SKILL.md\ninternal/sub/deep/SKILL.md\n", "2 files")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: "**"},
		"SKILL.md\nfile*.md\nfile.md\n"+internalFiles, "6 files")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: "internal/**"}, internalFiles, "3 files")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: "file**.md"}, "file*.md\nfile.md\n", "2 files")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: `file\*.md`}, "file*.md\n", "1 file")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: `**/file\*.md`}, "file*.md\n", "1 file")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: `[x/**/S]KILL.md`}, "SKILL.md\n", "1 file")
	checkSearchResult(t, runner, globTool, map[string]any{patternArg: `**/[/S]KILL.md`}, allSkills, "3 files")

	for _, pattern := range []string{"**/[", "**/file*[", "file*[/x]/**/bad*["} {
		checkSearchError(t, runner, globTool, map[string]any{patternArg: pattern}, "pattern is invalid", "provide")
	}

	fileRoot := t.TempDir()
	putFile(t, filepath.Join(fileRoot, "internal"), "")
	checkSearchResult(t, tool.New(fileRoot, nil), globTool, map[string]any{patternArg: "internal/**"}, "", "0 files")
}

func TestGrep(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	putSearchFiles(t, root, map[string]string{
		".git/hidden.txt": "token 8\n", "docs/z.txt": "token 7",
		"docs/a.txt": "header\ntoken 42 and token 9\ntoken four\n", "top.txt": "token 5\n",
	})
	runner := tool.New(root, nil)
	checkSearchResult(t, runner, grepTool, map[string]any{patternArg: `token [0-9]+`},
		"docs/a.txt:2:token 42 and token 9\ndocs/z.txt:1:token 7\ntop.txt:1:token 5\n", "3 matches")
	checkSearchResult(t, runner, grepTool, map[string]any{patternArg: `^token [0-9]$`, pathArg: "docs"},
		"docs/z.txt:1:token 7\n", "1 match")
	checkSearchResult(t, runner, grepTool, map[string]any{patternArg: "^missing$"}, "", "0 matches")
}

func TestGrepCap(t *testing.T) {
	t.Parallel()
	for _, count := range []int{100, 101} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			putFile(t, filepath.Join(root, "many.txt"), strings.Repeat("hit\n", count))
			args := call(t, grepTool, map[string]any{patternArg: "hit"})
			got := tool.New(root, nil).Run(t.Context(), args)
			summary := "100 matches"
			if count > 100 {
				summary += " · more available"
			}
			checkSuccess(t, got, core.ToolOutputOther, summary)
			lines := strings.Split(strings.TrimSuffix(got.Raw, "\n"), "\n")
			wantLines := min(count, 100)
			if count > 100 {
				wantLines++
			}
			if len(lines) != wantLines {
				t.Fatalf("grep returned %d lines including any marker, want %d", len(lines), wantLines)
			}
			for i := range 100 {
				if want := fmt.Sprintf("many.txt:%d:hit", i+1); lines[i] != want {
					t.Errorf("match %d = %q, want %q", i+1, lines[i], want)
				}
			}
			if count > 100 && !strings.Contains(strings.ToLower(lines[100]), "narrow") {
				t.Errorf("cap marker = %q, want advice to narrow the search", lines[100])
			}
		})
	}
}

func TestSearchGitFiles(t *testing.T) {
	t.Parallel()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for the repository fixture")
	}
	repo := t.TempDir()
	runSearchGit(t, git, repo, "init", "--quiet")
	putSearchFiles(t, repo, map[string]string{
		".gitignore": "*.skip\nignored/\n", "outside.txt": "match\n",
		"project/.gitignore": "local.txt\n", "project/tracked.skip": "match\n",
		"project/untracked.txt": "match\n", "project/untracked.skip": "match\n",
		"project/local.txt": "match\n", "project/ignored/private.txt": "match\n",
		"project/gone.txt": "match\n",
	})
	runSearchGit(t, git, repo, "add", "-f", "--", "project/tracked.skip", "project/gone.txt")
	root := filepath.Join(repo, "project")
	if err := os.Remove(filepath.Join(root, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	runner := tool.New(root, nil)
	t.Run(globTool, func(t *testing.T) {
		t.Parallel()
		checkSearchResult(t, runner, globTool, map[string]any{},
			".gitignore\ntracked.skip\nuntracked.txt\n", "3 files")
	})
	t.Run(grepTool, func(t *testing.T) {
		t.Parallel()
		checkSearchResult(t, runner, grepTool, map[string]any{patternArg: "^match$"},
			"tracked.skip:1:match\nuntracked.txt:1:match\n", "2 matches")
	})
}

func TestSearchErrors(t *testing.T) {
	t.Parallel()
	root, outside := t.TempDir(), t.TempDir()
	putFile(t, filepath.Join(root, notesFile), "hit\n")
	putFile(t, filepath.Join(outside, "private.txt"), "hit\n")
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(root, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	runner := tool.New(root, nil)
	for _, name := range []string{grepTool, globTool} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkSearchError(t, runner, name, map[string]any{patternArg: "["}, "pattern", "provide")
			for _, path := range []string{"..", outside, "outside"} {
				checkSearchError(t, runner, name, map[string]any{pathArg: path, patternArg: "hit"}, "outside", "workspace")
			}
			checkSearchError(t, runner, name, map[string]any{pathArg: notesFile, patternArg: "hit"}, "directory", "use")
		})
	}
	checkSearchError(t, runner, grepTool, map[string]any{}, "pattern is required", "provide")
	checkSearchResult(t, runner, globTool, map[string]any{}, "notes.txt\n", "1 file")
	checkSearchResult(t, runner, grepTool, map[string]any{patternArg: "hit"}, "notes.txt:1:hit\n", "1 match")
}

func TestSearchCancellation(t *testing.T) {
	t.Parallel()
	runner := tool.New(t.TempDir(), nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, name := range []string{grepTool, globTool} {
		got := runner.Run(ctx, call(t, name, map[string]any{patternArg: "example"}))
		checkError(t, got, name, "cancel", "retry")
	}
}

func putSearchFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for relative, content := range files {
		path := filepath.Join(root, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		putFile(t, path, content)
	}
}

func runSearchGit(t *testing.T, git, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), git, args...)
	cmd.Dir = dir
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func checkSearchResult(t *testing.T, runner *tool.Runner, name string, args map[string]any, raw, summary string) {
	t.Helper()
	got := runner.Run(t.Context(), call(t, name, args))
	checkSuccess(t, got, core.ToolOutputOther, summary)
	if got.Raw != raw {
		t.Errorf("%s result = %q, want %q", name, got.Raw, raw)
	}
}

func checkSearchError(t *testing.T, runner *tool.Runner, name string, args map[string]any, why, next string) {
	t.Helper()
	got := runner.Run(t.Context(), call(t, name, args))
	checkError(t, got, name, why, next)
}
