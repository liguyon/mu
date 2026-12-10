package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

type turnStop struct {
	reason StopReason
	detail string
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

func (a *Agent) run(ctx context.Context, input Input, previous <-chan struct{}, notified chan<- struct{}) {
	if previous != nil {
		<-previous
	}
	stop := a.turn(ctx, input)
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
	a.events <- Done{Reason: stop.reason}
	close(notified)
}

func (a *Agent) turn(ctx context.Context, input Input) turnStop {
	if stop := a.recordInput(ctx, input); stop.reason != "" {
		return stop
	}
	var totals turnTimings
	for range a.options.IterationCap {
		if stop := a.iterate(ctx, &totals); stop.reason != "" {
			return stop
		}
	}
	return turnStop{reason: IterationCap}
}

func (a *Agent) iterate(ctx context.Context, totals *turnTimings) turnStop {
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	budget := a.options.Budget
	req := ctxmgr.Compile(a.log.Events())
	req.Params, req.Tools, req.MaxTokens = a.options.Params, a.schemas, budget.Reserve
	a.events <- State{Activity: "generating"}
	prompt, err := a.model.Render(ctx, req)
	if err != nil {
		return modelFailure(ctx, TokenCountError, err)
	}
	pieces, err := a.model.Tokenize(ctx, prompt)
	if err != nil {
		return modelFailure(ctx, TokenCountError, err)
	}
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	if len(pieces) > budget.PromptCap {
		return turnStop{reason: ContextFull, detail: fmt.Sprintf("%d/%d tokens · start a new session", len(pieces), budget.PromptCap)}
	}

	completion, err := a.stream(ctx, req, len(pieces), totals)
	if err != nil {
		return modelFailure(ctx, ServerError, err)
	}
	calls := a.prepareCalls(completion.ToolCalls)
	assistant := &core.Assistant{Content: completion.Content, RawToolCalls: completion.ToolCalls}
	for _, prepared := range calls {
		assistant.ToolCalls = append(assistant.ToolCalls, prepared.call)
	}
	if err := a.log.Append(assistant); err != nil {
		return failed(PersistenceError, fmt.Errorf("append assistant: %w", err))
	}
	if stop := a.processCalls(ctx, calls); stop.reason != "" {
		return stop
	}
	if ctx.Err() != nil {
		return turnStop{reason: UserInterrupt}
	}
	if len(calls) == 0 {
		return turnStop{reason: ModelFinished}
	}
	return turnStop{}
}

func (a *Agent) stream(ctx context.Context, req core.Request, renderedTokens int, totals *turnTimings) (core.Completion, error) {
	budget := a.options.Budget
	metrics := Metrics{
		PromptTokens: renderedTokens, PromptCap: budget.PromptCap,
		FoldTrigger: config.FoldTrigger(budget.PromptCap + budget.Reserve),
	}
	request := requestMetrics{rendered: renderedTokens, used: renderedTokens}
	emit := func(event Event) {
		select {
		case a.events <- event:
		case <-ctx.Done():
		}
	}
	completion, err := a.model.Stream(ctx, req, func(delta core.Delta) {
		if delta.PromptProgress != nil || delta.Timings != nil || delta.Usage != nil {
			request.update(delta)
			emit(request.event(metrics, *totals, a.lastCache))
		}
		if delta.Content != "" {
			emit(TextDelta{Text: delta.Content})
		}
	})
	if err != nil {
		return completion, err
	}
	request.finish(completion)
	if !completion.TimingsProvisional && completion.Timings.CachedTokens+completion.Timings.PrefillTokens > 0 {
		a.lastCache = completion.Timings
	}
	emit(request.event(metrics, *totals, a.lastCache))
	totals.add(request.timings)
	return completion, nil
}
