// Package ctxmgr compiles model requests and bounds incoming session content.
package ctxmgr

import (
	"slices"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
)

// Budget holds the token limits derived from a session's working window.
type Budget struct {
	Reserve      int
	PromptCap    int
	HeadCap      int
	PerResultCap int
	InputCap     int
}

// NewBudget derives the context limits for a recorded working window.
func NewBudget(workingWindow int) Budget {
	return Budget{
		Reserve:      config.R(workingWindow),
		PromptCap:    config.P(workingWindow),
		HeadCap:      config.HeadCap(workingWindow),
		PerResultCap: config.PerResultCap(workingWindow),
		InputCap:     config.InputCap(workingWindow),
	}
}

// Compile projects the frozen head and model-visible messages from a session log.
func Compile(events []core.Event) core.Request {
	req := core.Request{Messages: make([]core.Message, 0, len(events))}
	if len(events) > 0 {
		if start, ok := events[0].(*core.SessionStart); ok && start != nil {
			req.Messages = append(req.Messages, core.Message{Role: core.RoleSystem, Content: start.Head})
			req.MaxTokens = config.R(start.Wq)
		}
	}
	for _, event := range events {
		switch event := event.(type) {
		case *core.User:
			req.Messages = append(req.Messages, core.Message{Role: core.RoleUser, Content: event.Text})
		case *core.Assistant:
			req.Messages = append(req.Messages, core.Message{
				Role:      core.RoleAssistant,
				Content:   event.Content,
				ToolCalls: slices.Clone(event.ToolCalls),
			})
		case *core.ToolResult:
			req.Messages = append(req.Messages, core.Message{
				Role:       core.RoleTool,
				Content:    event.Text,
				ToolCallID: event.CallID,
			})
		}
	}
	return req
}
