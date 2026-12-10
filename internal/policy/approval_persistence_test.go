package policy_test

import (
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

func TestConcurrentExactApprovalSaves(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	workspace := t.TempDir()
	first, second := policy.ForWorkspace(workspace), policy.ForWorkspace(workspace)
	start := make(chan struct{})
	saved := make(chan error, 2)
	go func() {
		<-start
		saved <- first.AllowAlways(core.ToolCall{Name: "bash", Arguments: `{"command":"printf %s first"}`})
	}()
	go func() {
		<-start
		saved <- second.AllowAlways(core.ToolCall{Name: "bash", Arguments: `{"command":"printf %s second"}`})
	}()
	close(start)
	for range 2 {
		if err := <-saved; err != nil {
			t.Errorf("save exact approval: %v", err)
		}
	}

	fresh := policy.ForWorkspace(workspace)
	for _, argument := range []string{"first", "second"} {
		checkBash(t, fresh, "printf %s "+argument, agent.Allow)
	}
}
