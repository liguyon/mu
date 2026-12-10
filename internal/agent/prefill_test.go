package agent_test

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

type prefillModel struct {
	*scriptedModel
}

func (m prefillModel) Render(ctx context.Context, req core.Request) (string, error) {
	if len(req.Tools) == 1 {
		if mode, ok := req.Params.ChatTemplateKwargs["mode"].(string); ok {
			return req.Tools[0].Name + mode, ctx.Err()
		}
	}
	return m.scriptedModel.Render(ctx, req)
}

func (m prefillModel) Tokenize(ctx context.Context, prompt string) ([]core.Piece, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	prefix := []core.Piece{{ID: 1}, {ID: 2, Text: "head "}}
	switch prompt {
	case "head abcX!":
		return append(prefix, core.Piece{ID: 3, Text: "abcX"}, core.Piece{ID: 5, Text: "!"}), nil
	case "head abcY!":
		return append(prefix, core.Piece{ID: 4, Text: "abcY"}, core.Piece{ID: 5, Text: "!"}), nil
	case "head abcY!?":
		return append(prefix, core.Piece{ID: 4, Text: "abcY"}, core.Piece{ID: 5, Text: "!"}, core.Piece{ID: 6, Text: "?"}), nil
	case "head abc":
		return append(prefix, core.Piece{ID: 7, Text: "abc"}), nil
	case "different abcY!":
		return []core.Piece{{ID: 8}, {ID: 4, Text: "abcY"}, {ID: 5, Text: "!"}}, nil
	default:
		return m.scriptedModel.Tokenize(ctx, prompt)
	}
}

func prefillRequest(toolName, mode string) core.Request {
	return core.Request{
		Messages: []core.Message{{Role: core.RoleUser, Content: "Same user input"}},
		Tools:    []core.ToolSchema{{Name: toolName}},
		Params:   core.Params{ChatTemplateKwargs: map[string]any{"mode": mode}},
	}
}

func TestEstimatePrefillUsesRenderedTokenPrefix(t *testing.T) {
	t.Parallel()
	old := prefillRequest("head ", "abcX!")
	changed := prefillRequest("head ", "abcY!")
	longer := prefillRequest("head ", "abcY!?")
	schemaChange := prefillRequest("different ", "abcY!")
	samePrompt := changed
	samePrompt.MaxTokens = 100
	for _, tc := range []struct {
		name     string
		previous *core.Request
		next     core.Request
		tokens   int
	}{
		{name: "change within a token with equal suffix", previous: &old, next: changed, tokens: 2},
		{name: "pure extension", previous: &changed, next: longer, tokens: 1},
		{name: "pure shortening", previous: &longer, next: changed},
		{name: "same rendered prompt", previous: &changed, next: samePrompt},
		{name: "divergence at the first token", previous: &changed, next: schemaChange, tokens: 3},
		{name: "full prefill", next: changed, tokens: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := prefillModel{scriptedModel: &scriptedModel{}}
			f := newFixture(t, model, 1)
			var seconds *float64
			if tc.tokens == 0 {
				seconds = new(0.0)
			}
			checkPrefillEstimate(t, f.agent, tc.previous, tc.next, tc.tokens, seconds)
			if len(model.streamed) != 0 || len(f.log.Events()) != 1 {
				t.Error("estimating sent a generation request or modified the session log")
			}
		})
	}
}

func TestEstimatePrefillUsesLatestFinalRate(t *testing.T) {
	t.Parallel()
	provisional := core.Timings{PrefillTokens: 50, PrefillMillis: 100, PrefillPerSec: 500}
	model := prefillModel{scriptedModel: &scriptedModel{steps: []modelStep{
		func(context.Context, func(core.Delta)) (core.Completion, error) {
			return core.Completion{ToolCalls: []core.ToolCall{readCall("read-1")}, Timings: core.Timings{
				PrefillTokens: 10, PrefillMillis: 1000, PrefillPerSec: 10,
			}}, nil
		},
		func(context.Context, func(core.Delta)) (core.Completion, error) {
			return core.Completion{Content: "Measured", Timings: core.Timings{
				PrefillTokens: 20, PrefillMillis: 1000, PrefillPerSec: 20,
			}}, nil
		},
		func(context.Context, func(core.Delta)) (core.Completion, error) {
			return core.Completion{Content: "Cached", Timings: core.Timings{CachedTokens: 20}}, nil
		},
		func(_ context.Context, delta func(core.Delta)) (core.Completion, error) {
			delta(core.Delta{Timings: &provisional})
			return core.Completion{Content: "Provisional", Timings: provisional, TimingsProvisional: true}, nil
		},
		func(_ context.Context, delta func(core.Delta)) (core.Completion, error) {
			delta(core.Delta{Timings: &provisional})
			return core.Completion{}, errors.New("stream disconnected")
		},
	}}}
	f := newFixture(t, model, 2)
	old := prefillRequest("head ", "abcX!")
	next := prefillRequest("head ", "abcY!")
	for _, step := range []struct {
		input string
		stop  agent.StopReason
	}{
		{input: "Read note.txt", stop: agent.ModelFinished},
		{input: "Continue from cache", stop: agent.ModelFinished},
		{input: "Continue without final timings", stop: agent.ModelFinished},
		{input: "Try a failing stream", stop: agent.ServerError},
	} {
		submit(t, f.agent, agent.Input{Text: step.input})
		if got := collectTurn(t, f).done.Reason; got != step.stop {
			t.Fatalf("turn %q stopped with %q, want %q", step.input, got, step.stop)
		}
		checkPrefillEstimate(t, f.agent, &old, next, 2, new(0.1))
		checkPrefillEstimate(t, f.agent, nil, next, 4, new(0.2))
	}
}

func TestEstimatePrefillReturnsCountingErrors(t *testing.T) {
	t.Parallel()
	failure := errors.New("count unavailable")
	for _, tc := range []struct {
		renderErr error
		tokenErr  error
		wantErr   error
		name      string
		cancel    bool
	}{
		{name: "render", renderErr: failure, wantErr: failure},
		{name: "tokenize", tokenErr: failure, wantErr: failure},
		{name: "canceled", cancel: true, wantErr: context.Canceled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{renderErr: tc.renderErr, tokenErr: tc.tokenErr}
			f := newFixture(t, model, 1)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.cancel {
				cancel()
			}
			_, err := f.agent.EstimatePrefill(ctx, nil, core.Request{})
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("EstimatePrefill error = %v, want %v", err, tc.wantErr)
			}
			if len(model.streamed) != 0 || len(f.log.Events()) != 1 {
				t.Error("failed estimate sent a generation request or modified the session log")
			}
		})
	}
}

func checkPrefillEstimate(t *testing.T, a *agent.Agent, previous *core.Request, next core.Request, tokens int, seconds *float64) {
	t.Helper()
	got, err := a.EstimatePrefill(t.Context(), previous, next)
	if err != nil {
		t.Fatalf("EstimatePrefill failed: %v", err)
	}
	if got.Tokens != tokens {
		t.Errorf("Estimated tokens = %d, want %d", got.Tokens, tokens)
	}
	if seconds == nil {
		if got.Seconds != nil {
			t.Errorf("Estimated seconds = %g, want an unknown duration", *got.Seconds)
		}
		return
	}
	if got.Seconds == nil {
		t.Errorf("Estimated duration is unknown, want %g seconds", *seconds)
	} else if math.IsNaN(*got.Seconds) || math.Abs(*got.Seconds-*seconds) > 1e-9 {
		t.Errorf("Estimated seconds = %g, want %g", *got.Seconds, *seconds)
	}
}
