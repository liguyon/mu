package policy

import (
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/tool"
)

// Verdict decides whether a call needs approval.
type Verdict uint8

const (
	// Prompt requires approval from the event consumer.
	Prompt Verdict = iota
	// Allow lets the call run immediately.
	Allow
	// Deny prevents execution regardless of any user approval.
	Deny
)

// Approval decides if the agent should prompt before executing a call.
type Approval interface {
	Check(core.ToolCall) Verdict
}

// PermanentApproval adds the option of saving a pending approval.
type PermanentApproval interface {
	Approval
	CanAllowAlways(core.ToolCall) bool
	AllowAlways(core.ToolCall) error
}

// PromptPolicy is the default approval rules for built-in tools.
type PromptPolicy struct{}

// Check reports the approval requirement for a call.
func (PromptPolicy) Check(call core.ToolCall) Verdict {
	switch call.Name {
	case tool.ReadTool, tool.GrepTool, tool.GlobTool:
		return Allow
	default:
		return Prompt
	}
}
