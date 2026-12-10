package tool_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/tool"
)

func TestRepairPreservesSkillAliasBoundary(t *testing.T) {
	t.Parallel()

	const alias = "skill:guide"
	root := t.TempDir()
	path := filepath.Join(root, alias)
	putFile(t, path, "before")
	runner := tool.New(root, nil)

	mutation := call(t, writeTool, map[string]any{pathArg: alias, contentArg: "after"})
	if _, _, err := runner.Repair(mutation); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("repair of bare alias returned %v, want a read-only error", err)
	}

	explicit := call(t, writeTool, map[string]any{pathArg: path, contentArg: "after"})
	repaired := checkRepair(t, runner, explicit, map[string]any{pathArg: "./" + alias, contentArg: "after"}, true)
	if out := runner.Run(t.Context(), repaired); out.IsError {
		t.Fatalf("write to explicit path failed: %s", out.Raw)
	}
	checkFile(t, path, "after")
}
