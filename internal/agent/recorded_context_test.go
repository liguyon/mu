package agent_test

import (
	"reflect"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

func TestAgentUsesRecordedContextForBothModelRequests(t *testing.T) {
	t.Parallel()
	model := &scriptedModel{steps: []modelStep{reasoningReply([]string{"Check"}, "Verification complete.")}}
	f := newFixture(t, model, 2)
	settings := &core.RequestSettings{
		Params: core.Params{
			Slot:                   0,
			ChatTemplateKwargs:     map[string]any{"enable_thinking": true},
			ReasoningBudget:        new(128),
			ReasoningBudgetMessage: "Answer now.",
			Temperature:            new(0.35),
		},
		MaxTokens: 2176,
	}
	schemas := []core.ToolSchema{{
		Name:        "read",
		Description: "Recorded schema.",
		Parameters:  map[string]any{"type": "object"},
	}}
	call := readCall("earlier-read")
	for _, event := range []core.Event{
		&core.User{Text: "Earlier request"},
		&core.Assistant{ToolCalls: []core.ToolCall{call}},
		&core.ToolResult{CallID: call.ID, Text: "Long original result."},
		&core.Fold{Masks: []core.Mask{{EventIndex: 3, Text: "Recorded result summary."}}},
		&core.Trace{Kind: "reload", Head: &core.HeadSnapshot{
			Head:            "Recorded instructions",
			ToolSchemaHash:  "recorded-hash",
			RequestSettings: settings,
			ToolSchemas:     schemas,
		}},
	} {
		if err := f.log.Append(event); err != nil {
			t.Fatal(err)
		}
	}
	f.log = reopenSession(t, f.log)
	f.agent = agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)
	const input = "Verify the earlier result"
	submit(t, f.agent, agent.Input{Text: input})
	turn := collectTurn(t, f)
	checkStop(t, f, turn.done, agent.ModelFinished, "model finished")
	if len(turn.reasoning) != 1 || turn.reasoning[0] != (agent.ReasoningProgress{Text: "Check", Tokens: 5, Budget: 128}) {
		t.Errorf("reasoning progress = %v, want the fragment measured against the recorded budget", turn.reasoning)
	}

	if len(model.rendered) != 1 || len(model.streamed) != 1 {
		t.Fatalf("got %d renders and %d streams, want one of each", len(model.rendered), len(model.streamed))
	}
	want := core.Request{
		Params:    settings.Params,
		MaxTokens: settings.MaxTokens,
		Tools:     schemas,
		Messages: []core.Message{
			{Role: core.RoleSystem, Content: "Recorded instructions"},
			{Role: core.RoleUser, Content: "Earlier request"},
			{Role: core.RoleAssistant, ToolCalls: []core.ToolCall{call}},
			{Role: core.RoleTool, ToolCallID: call.ID, Content: "Recorded result summary."},
			{Role: core.RoleUser, Content: input},
		},
	}
	if got := model.rendered[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("render input = %+v, want %+v", got, want)
	}
	if got := model.streamed[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("stream input = %+v, want %+v", got, want)
	}
}
