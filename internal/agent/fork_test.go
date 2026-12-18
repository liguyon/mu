package agent_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/tool"
)

type forkLog struct {
	agent.SessionHandle
	closeErr error
	id       string
	events   []core.Event
	closed   bool
}

func (l *forkLog) ID() string           { return l.id }
func (l *forkLog) Events() []core.Event { return slices.Clone(l.events) }
func (l *forkLog) Append(event core.Event) error {
	l.events = append(l.events, event)
	return nil
}
func (l *forkLog) Close() error {
	l.closed = true
	return l.closeErr
}

type forkStore struct {
	agent.SessionStore
	publish func(context.Context, agent.SessionHandle, int, ...core.Event) (agent.SessionHandle, error)
}

func (s forkStore) Fork(ctx context.Context, source agent.SessionHandle, cutoff int, tail ...core.Event) (agent.SessionHandle, error) {
	return s.publish(ctx, source, cutoff, tail...)
}

type forkModel struct {
	scriptedModel
	checks    int
	tokenized int
}

func (m *forkModel) CheckTurn(context.Context) (int, bool, error) {
	m.checks++
	return 18000, false, nil
}

func (m *forkModel) Tokenize(ctx context.Context, text string) ([]core.Piece, error) {
	m.tokenized++
	return m.scriptedModel.Tokenize(ctx, text)
}

func newForkAgent(t *testing.T, model agent.Model, source *forkLog, lifecycle agent.Lifecycle) *agent.Agent {
	t.Helper()
	runner := tool.New(t.TempDir(), nil)
	if lifecycle.Bind == nil {
		lifecycle.Bind = func(tool.Selection) (agent.Tools, []core.ToolSchema, error) {
			return runner, runner.Schemas(), nil
		}
	}
	const wq = 24576
	a := agent.New(model, source, runner, policy.PromptPolicy{}, agent.Options{Budget: ctxmgr.NewBudget(wq), IterationCap: 2})
	a.ConfigureLifecycle(lifecycle, source, "model alias", "Q4", wq)
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a
}

func TestForkUsesRecordedContextAtCutoff(t *testing.T) {
	t.Parallel()
	for _, schemas := range [][]core.ToolSchema{
		{{Name: "read", Description: "frozen read", Parameters: map[string]any{"type": "object"}}},
		{},
		nil,
	} {
		name := "recorded schema"
		if schemas == nil {
			name = "legacy schemas"
		} else if len(schemas) == 0 {
			name = "explicitly empty schemas"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkForkRecordedContext(t, schemas)
		})
	}
}

func checkForkRecordedContext(t *testing.T, schemas []core.ToolSchema) {
	t.Helper()
	settings := &core.RequestSettings{Params: core.Params{Slot: 7, ReasoningBudget: new(128)}, MaxTokens: 2176}
	done, pending := readCall("done"), writeCall()
	const cutoff = 7
	source := &forkLog{id: "source", events: []core.Event{
		&core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: "org/model", Wq: 12000},
		&core.User{Text: "first request"},
		&core.Assistant{ToolCalls: []core.ToolCall{done, pending}},
		&core.ToolResult{CallID: done.ID, Text: "unfolded result"},
		&core.Fold{Masks: []core.Mask{{EventIndex: 3, Text: "retained fold"}}},
		&core.Trace{Kind: "reload", Head: &core.HeadSnapshot{Head: "retained head", Wq: 16000, RequestSettings: settings, ToolSchemas: schemas}},
		&core.Trace{Kind: "stop", Text: "interrupted"},
		&core.User{Text: "excluded request"},
		&core.ToolResult{CallID: pending.ID, Text: "excluded result"},
		&core.Fold{Masks: []core.Mask{{EventIndex: 3, Text: "excluded fold"}}},
		&core.Trace{Kind: "reload", Head: &core.HeadSnapshot{
			Head: "excluded head", Wq: 24000, RequestSettings: &core.RequestSettings{MaxTokens: 42},
			ToolSchemas: []core.ToolSchema{{Name: "bash"}},
		}},
	}}
	original := source.Events()
	model := &forkModel{}
	model.steps = []modelStep{reply("new answer")}
	fork := &forkLog{id: "fork"}
	var wantSchemas []core.ToolSchema
	a := newForkAgent(t, model, source, agent.Lifecycle{
		Bind: func(selected tool.Selection) (agent.Tools, []core.ToolSchema, error) {
			runner := tool.NewSelected(t.TempDir(), nil, selected)
			bound := runner.Schemas()
			wantSchemas = schemas
			if schemas == nil {
				wantSchemas = tool.New(t.TempDir(), nil).Schemas()
			}
			if !slices.Equal(forkSchemaNames(bound), forkSchemaNames(wantSchemas)) {
				t.Fatalf("bound tools = %v, want %v", forkSchemaNames(bound), forkSchemaNames(wantSchemas))
			}
			return runner, bound, nil
		},
		Store: forkStore{publish: func(_ context.Context, handle agent.SessionHandle, index int, tail ...core.Event) (agent.SessionHandle, error) {
			if handle != source || source.closed || index != cutoff {
				t.Fatalf("fork storage called with source %v, closed %t, index %d", handle.ID(), source.closed, index)
			}
			fork.events = source.Events()[:index:index]
			fork.events = append(fork.events, tail...)
			return fork, nil
		}},
		Activate: func(handle agent.SessionHandle) {
			if handle != fork || source.closed {
				t.Fatal("activation must use the published writer while the source is held")
			}
		},
	})
	outcome, err := a.Fork(t.Context(), source.ID(), cutoff)
	if err != nil || !outcome.Committed {
		t.Fatalf("fork = %+v, %v", outcome, err)
	}
	view := outcome.View
	if view.ID != fork.ID() || view.ModelID != "org/model" || view.Model != "model alias" || view.Quant != "Q4" ||
		view.Wq != 16000 || view.PromptCap != ctxmgr.NewBudget(16000).PromptCap ||
		!slices.Equal(view.ToolNames, forkSchemaNames(wantSchemas)) {
		t.Fatalf("fork view = %+v", view)
	}
	if !source.closed || !slices.Equal(source.Events(), original) || len(view.Events) != cutoff+2 ||
		!slices.Equal(view.Events[:cutoff], original[:cutoff]) {
		t.Fatal("fork changed the source or shifted the retained records")
	}
	result, ok := view.Events[cutoff].(*core.ToolResult)
	if !ok || result.CallID != pending.ID || !result.IsError || !strings.Contains(result.Text, "interrupted before completion") {
		t.Fatalf("fork interruption result = %#v", view.Events[cutoff])
	}
	if trace, ok := view.Events[cutoff+1].(*core.Trace); !ok || *trace != (core.Trace{Kind: "fork", Text: "Forked from session source before turn 2"}) {
		t.Fatalf("fork trace = %#v", view.Events[cutoff+1])
	}
	if model.checks != 0 || model.tokenized != 0 || len(model.rendered) != 0 || len(model.streamed) != 0 {
		t.Fatal("fork contacted the model")
	}
	const next = "new request"
	submit(t, a, agent.Input{Text: next})
	turn := collectTurn(t, fixture{agent: a})
	if turn.done.Reason != agent.ModelFinished || len(turn.tools) != 0 {
		t.Fatalf("next turn = %+v", turn)
	}
	if model.checks != 1 || model.tokenized == 0 || len(model.rendered) != 1 || len(model.streamed) != 1 {
		t.Fatal("next turn did not follow normal admission and generation")
	}
	want := core.Request{Params: settings.Params, MaxTokens: settings.MaxTokens, Tools: wantSchemas, Messages: []core.Message{
		{Role: core.RoleSystem, Content: "retained head"},
		{Role: core.RoleUser, Content: "first request"},
		{Role: core.RoleAssistant, ToolCalls: []core.ToolCall{done, pending}},
		{Role: core.RoleTool, ToolCallID: done.ID, Content: "retained fold"},
		{Role: core.RoleTool, ToolCallID: pending.ID, Content: result.Text},
		{Role: core.RoleUser, Content: next},
	}}
	for _, got := range []core.Request{model.rendered[0], model.streamed[0]} {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("next request = %+v, want %+v", got, want)
		}
	}
}

func forkSchemaNames(schemas []core.ToolSchema) []string {
	names := make([]string, len(schemas))
	for i, schema := range schemas {
		names[i] = schema.Name
	}
	return names
}

func TestForkLifecycleBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		wantError string
		index     int
		commit    bool
		publish   bool
	}{
		{name: "stale source", index: 1, wantError: "no longer the active session"},
		{name: "negative index", index: -1, wantError: "out of range"},
		{name: "past the end", index: 2, wantError: "out of range"},
		{name: "non-user event", index: 0, wantError: "does not identify a user event"},
		{name: "storage failure", index: 1, publish: true, wantError: "publication failed"},
		{name: "canceled before publication", index: 1, publish: true, wantError: "context canceled"},
		{name: "canceled after publication", index: 1, publish: true, commit: true},
		{name: "source close failure", index: 1, publish: true, commit: true, wantError: "close failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			source := &forkLog{id: "source", events: []core.Event{
				&core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: "org/model", Wq: 16000}, &core.User{Text: "request"},
			}}
			if tc.name == "source close failure" {
				source.closeErr = errors.New(tc.wantError)
			}
			target := &forkLog{id: "fork"}
			var a *agent.Agent
			attempted, activated := false, false
			a = newForkAgent(t, nil, source, agent.Lifecycle{
				Store: forkStore{publish: func(ctx context.Context, _ agent.SessionHandle, index int, tail ...core.Event) (agent.SessionHandle, error) {
					attempted = true
					busy, err := a.Fork(ctx, source.ID(), index)
					if busy.Committed || err == nil || !strings.Contains(err.Error(), "busy") {
						t.Fatalf("concurrent fork = %+v, %v", busy, err)
					}
					switch tc.name {
					case "storage failure":
						return nil, errors.New(tc.wantError)
					case "canceled before publication":
						cancel()
						return nil, ctx.Err()
					case "canceled after publication":
						cancel()
					}
					target.events = source.Events()[:index:index]
					target.events = append(target.events, tail...)
					return target, nil
				}},
				Activate: func(agent.SessionHandle) { activated = true },
			})
			id := source.ID()
			if tc.name == "stale source" {
				id = "stale"
			}
			outcome, err := a.Fork(ctx, id, tc.index)
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Errorf("fork error = %v, want %q", err, tc.wantError)
			}
			if attempted != tc.publish || activated != tc.commit || outcome.Committed != tc.commit || source.closed != tc.commit {
				t.Fatalf("fork = %+v, attempted=%t, activated=%t, source closed=%t", outcome, attempted, activated, source.closed)
			}
			if tc.commit {
				if outcome.View.ID != target.ID() || a.CurrentSession().ID != target.ID() {
					t.Fatal("published fork was not returned as the active session")
				}
			} else if outcome.View.ID != "" || a.CurrentSession().ID != source.ID() || len(target.events) != 0 {
				t.Fatal("failed fork exposed a new session")
			}
		})
	}
}
