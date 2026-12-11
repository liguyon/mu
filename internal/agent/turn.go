package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

type turnStop struct {
	answer   *TurnAnswer
	approval *ApprovalRequirement
	reason   StopReason
	detail   string
}

type turnState struct {
	toolLoop     toolLoop
	timings      turnTimings
	retriedEmpty bool
	cutToolCalls bool
	delegated    bool
}

func (s turnStop) text() string {
	if s.detail == "" {
		return string(s.reason)
	}
	return string(s.reason) + ": " + s.detail
}

func failed(reason StopReason, err error) turnStop {
	return turnStop{reason: reason, detail: strings.Join(strings.Fields(err.Error()), " ")}
}

func modelFailure(ctx context.Context, reason StopReason, err error) turnStop {
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	return failed(reason, err)
}

func (a *Agent) run(ctx context.Context, input Input, delegated bool, previous <-chan struct{}, notified chan<- struct{}) {
	if previous != nil {
		<-previous
	}
	stop := a.turn(ctx, input, delegated)
	trace := Trace{Kind: "stop", Text: stop.text()}
	if err := a.log.Append(&core.Trace{Kind: trace.Kind, Text: trace.Text}); err != nil {
		stop = failed(PersistenceError, fmt.Errorf("append stop trace: %w", err))
		trace.Text += ". " + stop.text()
	}
	a.events <- trace
	a.events <- State{Activity: "idle"}

	a.mu.Lock()
	a.cancel()
	a.cancel = nil
	a.mu.Unlock()
	// A submission during this handoff waits for Done before it can emit events.
	a.events <- Done{Reason: stop.reason, Answer: stop.answer, Approval: stop.approval}
	close(notified)
}

func (a *Agent) turn(ctx context.Context, input Input, delegated bool) turnStop {
	if stop := a.recordInput(ctx, input); stop.reason != "" {
		return stop
	}
	state := turnState{delegated: delegated}
	for range a.options.IterationCap {
		if stop := a.iterate(ctx, &state); stop.reason != "" {
			return stop
		}
	}
	return turnStop{reason: IterationCap}
}

//nolint:gocognit,cyclop // Preflight and stream sequencing are intentionally kept together.
func (a *Agent) iterate(ctx context.Context, state *turnState) turnStop {
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	budget := a.options.Budget
	events := a.log.Events()
	req := ctxmgr.Compile(events)
	applyRequestDefaults(&req, events, a.options.Params, a.options.MaxTokens, budget.Reserve, a.schemas)
	a.events <- State{Activity: "generating"}
	pieces, err := a.countRequest(ctx, req)
	if err != nil {
		return modelFailure(ctx, TokenCountError, err)
	}
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	//nolint:nestif // Folding is conditional on the exact measured prompt.
	if len(pieces) > config.FoldTrigger(budget.PromptCap+budget.Reserve) {
		var folds []core.Fold
		var foldCounts []int
		var foldPieces [][]core.Piece
		originalPieces := pieces
		before := len(pieces)
		working := append([]core.Event(nil), events...)
		for len(pieces) > config.FoldTarget(budget.PromptCap+budget.Reserve) {
			meter := ctxmgr.FoldMeter{Counts: a.foldCounts, ArtifactPath: a.log.ArtifactPath, Pieces: func(text string) ([]core.Piece, error) { return a.model.Tokenize(ctx, text) }}
			fold, planErr := ctxmgr.PlanFold(working, budget, len(pieces), meter)
			if planErr != nil {
				return modelFailure(ctx, TokenCountError, planErr)
			}
			if len(fold.Masks) == 0 {
				break
			}
			working = append(working, &fold)
			folds = append(folds, fold)
			candidate := ctxmgr.Compile(working)
			applyRequestDefaults(&candidate, working, a.options.Params, a.options.MaxTokens, budget.Reserve, a.schemas)
			pieces, err = a.countRequest(ctx, candidate)
			if err != nil {
				return modelFailure(ctx, TokenCountError, err)
			}
			req = candidate
			foldCounts = append(foldCounts, len(pieces))
			foldPieces = append(foldPieces, pieces)
			if ctx.Err() != nil {
				return turnStop{reason: UserInterrupt}
			}
		}
		for i, fold := range folds {
			if appendErr := a.log.Append(&fold); appendErr != nil {
				return failed(PersistenceError, fmt.Errorf("append fold: %w", appendErr))
			}
			from := before
			if i > 0 {
				from = foldCounts[i-1]
			}
			cost := newSuffixTokens(originalPieces, foldPieces[i])
			text := fmt.Sprintf("prompt %d → %d tokens", from, foldCounts[i])
			text += fmt.Sprintf(" · %d tokens re-prefill", cost)
			rate := a.lastPrefillRate
			if validPrefillRate(rate) {
				text += fmt.Sprintf(" · %.1fs", float64(cost)/rate)
			}
			if stop := a.recordTrace("fold", text); stop != nil {
				return failed(PersistenceError, fmt.Errorf("append fold trace: %w", stop))
			}
		}
		if len(pieces) > config.FoldTarget(budget.PromptCap+budget.Reserve) && len(pieces) <= budget.PromptCap && !a.foldWarned {
			room := max(0, budget.PromptCap-len(pieces))
			if traceErr := a.recordTrace("warn", fmt.Sprintf("fold exhausted; %d tokens of prompt room remain", room)); traceErr != nil {
				return failed(PersistenceError, fmt.Errorf("append fold warning: %w", traceErr))
			}
			a.foldWarned = true
		}
	}
	if len(pieces) > budget.PromptCap {
		return turnStop{reason: ContextFull, detail: fmt.Sprintf("%d/%d tokens · start a new session", len(pieces), budget.PromptCap)}
	}

	completion, metrics, stop, err := a.stream(ctx, req, len(pieces), &state.timings)
	if stop.reason != "" {
		return stop
	}
	if err != nil {
		return modelFailure(ctx, ServerError, err)
	}
	if err := a.log.Append(&metrics); err != nil {
		return failed(PersistenceError, fmt.Errorf("append request metrics: %w", err))
	}
	if prompt := metrics.Usage.PromptTokens; prompt > metrics.PreflightTokens {
		warning := fmt.Sprintf("server prompt usage %d tokens exceeds preflight count of %d tokens", prompt, metrics.PreflightTokens)
		if err := a.recordTrace("warn", warning); err != nil {
			return failed(PersistenceError, fmt.Errorf("append prompt usage warning: %w", err))
		}
	}
	return a.handleCompletion(ctx, completion, state, req.MaxTokens)
}

func applyRequestDefaults(req *core.Request, events []core.Event, params core.Params, maxTokens, reserve int, schemas []core.ToolSchema) {
	if !hasRecordedSettings(events) {
		req.Params = params
		req.MaxTokens = maxTokens
		if req.MaxTokens <= 0 {
			req.MaxTokens = reserve
		}
	}
	if req.Tools == nil {
		req.Tools = schemas
	}
}

func hasRecordedSettings(events []core.Event) bool {
	for _, event := range events {
		switch event := event.(type) {
		case *core.SessionStart:
			if event != nil && event.RequestSettings != nil {
				return true
			}
		case *core.Trace:
			if event != nil && event.Head != nil && event.Head.RequestSettings != nil {
				return true
			}
		}
	}
	return false
}

func (a *Agent) handleCompletion(ctx context.Context, completion core.Completion, state *turnState, outputLimit int) turnStop {
	if completion.FinishReason == "length" {
		return a.handleTruncation(ctx, completion, state, outputLimit)
	}
	state.cutToolCalls = false
	if len(completion.ToolCalls) == 0 && strings.TrimSpace(completion.Content) == "" {
		if ctx.Err() != nil {
			return turnStop{reason: UserInterrupt}
		}
		if state.retriedEmpty {
			return turnStop{reason: EmptyResponse}
		}
		state.retriedEmpty = true
		return turnStop{}
	}
	state.retriedEmpty = false
	calls := a.prepareCalls(completion.ToolCalls)
	assistant := &core.Assistant{Content: completion.Content, RawToolCalls: completion.ToolCalls}
	for _, prepared := range calls {
		assistant.ToolCalls = append(assistant.ToolCalls, prepared.call)
	}
	if err := a.log.Append(assistant); err != nil {
		return failed(PersistenceError, fmt.Errorf("append assistant: %w", err))
	}
	if stop := a.processCalls(ctx, calls, state); stop.reason != "" {
		return stop
	}
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	if len(calls) == 0 {
		return turnStop{reason: ModelFinished, answer: &TurnAnswer{Text: completion.Content}}
	}
	return turnStop{}
}

func (a *Agent) handleTruncation(ctx context.Context, completion core.Completion, state *turnState, outputLimit int) turnStop {
	tokens := completion.Usage.CompletionTokens
	if tokens <= 0 {
		tokens = completion.Timings.GeneratedTokens
	}
	if tokens <= 0 {
		tokens = outputLimit
	}
	cut := fmt.Sprintf("output cut off at %d tokens", tokens)
	if len(completion.ToolCalls) == 0 {
		if strings.TrimSpace(completion.Content) != "" {
			if err := a.log.Append(&core.Assistant{Content: completion.Content}); err != nil {
				return failed(PersistenceError, fmt.Errorf("append assistant: %w", err))
			}
		}
		if stop := a.recordOutputCut(cut); stop.reason != "" {
			return stop
		}
		return turnStop{reason: ModelFinished, answer: &TurnAnswer{Text: completion.Content, Truncated: true}}
	}

	if stop := a.recordTruncatedCalls(completion, cut); stop.reason != "" {
		return stop
	}
	if state.cutToolCalls {
		return turnStop{reason: RepeatedTruncation}
	}
	state.cutToolCalls = true
	state.retriedEmpty = false
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	return turnStop{}
}

func (a *Agent) recordTruncatedCalls(completion core.Completion, cut string) turnStop {
	assistant := &core.Assistant{
		Content: completion.Content, RawToolCalls: completion.ToolCalls, ToolCalls: slices.Clone(completion.ToolCalls),
	}
	message := cut + " before the arguments were complete; split the content across smaller calls"
	results := make([]core.ToolResult, 0, len(completion.ToolCalls))
	// Store the fragments before publishing calls that require paired results.
	for i, raw := range completion.ToolCalls {
		ref, err := a.storeArtifact(raw.Arguments)
		if err != nil {
			return failed(PersistenceError, fmt.Errorf("store truncated arguments for %q: %w", raw.ID, err))
		}
		assistant.ToolCalls[i].Arguments = "{}"
		results = append(results, core.ToolResult{
			CallID: raw.ID, Text: message + "\nRaw arguments saved to @" + ref.ID,
			Summary: message, ArtifactID: ref.ID, IsError: true,
		})
	}
	if err := a.log.Append(assistant); err != nil {
		return failed(PersistenceError, fmt.Errorf("append assistant: %w", err))
	}
	for i, call := range assistant.ToolCalls {
		a.events <- ToolCall{CallID: call.ID, Description: a.tools.Describe(call)}
		if stop := a.recordResult(&results[i], ToolDone{}); stop.reason != "" {
			return stop
		}
	}
	for _, result := range results {
		if stop := a.recordOutputCut(fmt.Sprintf("%s · call %q · raw arguments @%s", cut, result.CallID, result.ArtifactID)); stop.reason != "" {
			return stop
		}
	}
	return turnStop{}
}

func (a *Agent) recordOutputCut(text string) turnStop {
	if err := a.recordTrace("cut", text); err != nil {
		return failed(PersistenceError, fmt.Errorf("append output cut trace: %w", err))
	}
	return turnStop{}
}

func (a *Agent) recordTrace(kind, text string) error {
	trace := Trace{Kind: kind, Text: text}
	if err := a.log.Append(&core.Trace{Kind: trace.Kind, Text: trace.Text}); err != nil {
		return err
	}
	a.events <- trace
	return nil
}

func (a *Agent) stream(ctx context.Context, req core.Request, renderedTokens int, totals *turnTimings) (core.Completion, core.RequestMetrics, turnStop, error) {
	budget := a.options.Budget
	metrics := Metrics{
		PromptTokens: renderedTokens, PromptCap: budget.PromptCap,
		FoldTrigger: config.FoldTrigger(budget.PromptCap + budget.Reserve),
	}
	request := requestMetrics{rendered: renderedTokens, used: renderedTokens}
	streamCtx := ctx
	streamCancel := func() {}
	reasoningBudget := req.Params.ReasoningBudget
	var reasoning strings.Builder
	var overrun *turnStop
	meterErr := false
	if reasoningBudget != nil {
		streamCtx, streamCancel = context.WithCancel(ctx)
	}
	defer streamCancel()
	emit := func(event Event) {
		select {
		case a.events <- event:
		case <-streamCtx.Done():
		}
	}
	completion, err := a.model.Stream(streamCtx, req, func(delta core.Delta) {
		if delta.Reasoning != "" && reasoningBudget != nil && overrun == nil && !meterErr {
			stop, failed := a.measureReasoning(streamCtx, ctx, delta.Reasoning, *reasoningBudget, &reasoning, emit)
			if failed {
				meterErr = true
				streamCancel()
				return
			}
			if stop != nil {
				overrun = stop
				streamCancel()
				return
			}
		}
		a.streamDelta(delta, &request, metrics, totals, emit)
	})
	if stop, done, streamErr := stoppedStream(ctx, err, overrun, meterErr); done {
		return core.Completion{}, core.RequestMetrics{}, stop, streamErr
	}
	request.finish(completion)
	if !completion.TimingsProvisional && validPrefillRate(completion.Timings.PrefillPerSec) {
		a.mu.Lock()
		a.lastPrefillRate = completion.Timings.PrefillPerSec
		a.mu.Unlock()
	}
	if !completion.TimingsProvisional && completion.Timings.CachedTokens+completion.Timings.PrefillTokens > 0 {
		a.lastCache = completion.Timings
	}
	emit(request.event(metrics, *totals, a.lastCache))
	totals.add(request.timings)
	return completion, request.record(), turnStop{}, nil
}

func (a *Agent) streamDelta(delta core.Delta, request *requestMetrics, metrics Metrics, totals *turnTimings, emit func(Event)) {
	if delta.PromptProgress != nil || delta.Timings != nil || delta.Usage != nil {
		request.update(delta)
		emit(request.event(metrics, *totals, a.lastCache))
	}
	if delta.Content != "" {
		emit(TextDelta{Text: delta.Content})
	}
}

func stoppedStream(ctx context.Context, err error, overrun *turnStop, meterErr bool) (turnStop, bool, error) {
	switch {
	case overrun != nil:
		return *overrun, true, nil
	case meterErr:
		return turnStop{reason: TokenCountError, detail: "reasoning meter failed"}, true, nil
	case err != nil && ctx.Err() != nil:
		return turnStop{reason: UserInterrupt}, true, err
	case err != nil:
		return turnStop{}, true, err
	default:
		return turnStop{}, false, nil
	}
}

func (a *Agent) measureReasoning(streamCtx, turnCtx context.Context, fragment string, budget int, reasoning *strings.Builder, emit func(Event)) (*turnStop, bool) {
	if turnCtx.Err() != nil {
		return nil, false
	}
	reasoning.WriteString(fragment)
	pieces, err := a.model.TokenizeReasoning(streamCtx, reasoning.String())
	if err != nil {
		if turnCtx.Err() != nil {
			return nil, false
		}
		return nil, true
	}
	if turnCtx.Err() != nil {
		return nil, false
	}
	tokens := len(pieces)
	emit(ReasoningProgress{Text: fragment, Tokens: tokens, Budget: budget})
	if tokens > (budget*5)/4 {
		stop := turnStop{reason: ReasoningOverrun, detail: fmt.Sprintf("%d tokens with budget %d", tokens, budget)}
		return &stop, false
	}
	return nil, false
}
