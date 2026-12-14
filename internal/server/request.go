package server

import "github.com/liguyon/mu/internal/core"

const functionType = "function"

type functionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type toolCall struct {
	Function functionCall `json:"function"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
}

type message struct {
	Role       core.Role  `json:"role"`
	Content    string     `json:"content"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
}

func requestBody(modelID string, req core.Request, liveMetrics bool) any {
	messages := make([]message, 0, len(req.Messages))
	for _, input := range req.Messages {
		calls := make([]toolCall, 0, len(input.ToolCalls))
		for _, call := range input.ToolCalls {
			calls = append(calls, toolCall{ID: call.ID, Type: functionType, Function: functionCall{Name: call.Name, Arguments: call.Arguments}})
		}
		messages = append(messages, message{Role: input.Role, Content: input.Content, ToolCallID: input.ToolCallID, ToolCalls: calls})
	}
	tools := make([]map[string]any, 0, len(req.Tools))
	for _, tool := range req.Tools {
		tools = append(tools, map[string]any{"type": functionType, "function": map[string]any{
			"name": tool.Name, "description": tool.Description, "parameters": tool.Parameters,
		}})
	}
	return struct {
		Template         map[string]any   `json:"chat_template_kwargs,omitempty"`
		StreamOptions    map[string]bool  `json:"stream_options"`
		Temperature      *float64         `json:"temperature,omitzero"`
		TopP             *float64         `json:"top_p,omitzero"`
		TopK             *int             `json:"top_k,omitzero"`
		MinP             *float64         `json:"min_p,omitzero"`
		Seed             *uint32          `json:"seed,omitzero"`
		Model            string           `json:"model"`
		ReasoningEffort  string           `json:"reasoning_effort,omitempty"`
		ReasoningBudget  *int             `json:"reasoning_budget_tokens,omitzero"`
		ReasoningMessage string           `json:"reasoning_budget_message,omitempty"`
		Messages         []message        `json:"messages"`
		Tools            []map[string]any `json:"tools"`
		MaxTokens        int              `json:"max_tokens"`
		Slot             int              `json:"id_slot"`
		Stream           bool             `json:"stream"`
		CachePrompt      bool             `json:"cache_prompt"`
		ReturnProgress   bool             `json:"return_progress,omitzero"`
		TimingsPerToken  bool             `json:"timings_per_token,omitzero"`
	}{
		Model: modelID, Messages: messages, Tools: tools, Template: req.Params.ChatTemplateKwargs,
		Stream: true, StreamOptions: map[string]bool{"include_usage": true},
		Temperature: req.Params.Temperature, TopP: req.Params.TopP, TopK: req.Params.TopK, MinP: req.Params.MinP,
		Seed: req.Params.Seed, MaxTokens: req.MaxTokens, CachePrompt: true, Slot: req.Params.Slot,
		ReasoningEffort: req.Params.ReasoningEffort, ReasoningBudget: req.Params.ReasoningBudget, ReasoningMessage: req.Params.ReasoningBudgetMessage,
		ReturnProgress: liveMetrics, TimingsPerToken: liveMetrics,
	}
}
