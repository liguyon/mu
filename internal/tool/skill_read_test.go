package tool_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/tool"
)

type skillResolver struct {
	artifacts
	directory string
}

func (r skillResolver) ReadSkill(name, resource string) (string, string, error) {
	if name != "guide" {
		return "", "", fmt.Errorf("unknown skill %q", name)
	}
	if resource != "" {
		return "", "", fmt.Errorf("unknown resource %q", resource)
	}
	return r.directory, "alpha\nbeta\ngamma\n", nil
}

func TestReadSkillAlias(t *testing.T) {
	t.Parallel()
	directory := filepath.Join(t.TempDir(), "guide")
	runner := tool.New(t.TempDir(), skillResolver{directory: directory})
	args := map[string]any{pathArg: "skill:guide", startLineArg: 2, endLineArg: 3}
	out := runner.Run(t.Context(), call(t, readTool, args))
	header, body, _ := strings.Cut(out.Raw, "\n")
	if out.IsError || !strings.Contains(header, directory) || body != "2: beta\n3: gamma\n" {
		t.Errorf("skill read = %+v, want directory header followed by body lines 2 and 3", out)
	}
	if !strings.Contains(out.Summary, "2 lines") || !oneLine(out.Summary) {
		t.Errorf("skill read summary = %q, want a one-line summary with the body line count", out.Summary)
	}

	for _, path := range []string{"skill:unknown", "skill:../guide", "skill:"} {
		got := runner.Run(t.Context(), call(t, readTool, map[string]any{pathArg: path}))
		if !got.IsError || !strings.Contains(got.Raw, path) || strings.Contains(got.Raw, "beta") {
			t.Errorf("read %q = %+v, want an error naming the alias", path, got)
		}
	}
}

func TestSkillAliasIsReadOnly(t *testing.T) {
	t.Parallel()
	const alias = "skill:guide"
	root := t.TempDir()
	path := filepath.Join(root, alias)
	putFile(t, path, "before")
	runner := tool.New(root, skillResolver{directory: t.TempDir()})
	for _, tc := range []struct {
		args map[string]any
		name string
	}{
		{name: editTool, args: map[string]any{pathArg: alias, oldStringArg: "before", newStringArg: "after"}},
		{name: writeTool, args: map[string]any{pathArg: alias, contentArg: "after"}},
	} {
		out := runner.Run(t.Context(), call(t, tc.name, tc.args))
		if !out.IsError || !strings.Contains(out.Raw, alias) || !strings.Contains(out.Raw, "read-only") {
			t.Errorf("%s = %+v, want a read-only alias error", tc.name, out)
		}
		checkFile(t, path, "before")
	}
}
