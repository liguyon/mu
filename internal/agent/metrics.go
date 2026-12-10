package agent

import "github.com/liguyon/mu/internal/core"

type phaseTiming struct {
	millis       float64
	weightedRate float64
}

func (p *phaseTiming) add(millis, rate float64) {
	p.millis += millis
	p.weightedRate += rate * millis
}

func (p *phaseTiming) rate() float64 {
	if p.millis == 0 {
		return 0
	}
	return p.weightedRate / p.millis
}

type turnTimings struct {
	prefill, generation phaseTiming
}

func (t *turnTimings) add(request core.Timings) {
	t.prefill.add(request.PrefillMillis, request.PrefillPerSec)
	t.generation.add(request.GenerationMillis, request.GenerationPerSec)
}

type requestMetrics struct {
	timings  core.Timings
	usage    core.Usage
	rendered int
	prompt   int
	used     int
}

func (r *requestMetrics) update(delta core.Delta) {
	if t := delta.Timings; t != nil {
		r.timings = *t
	}
	if p := delta.PromptProgress; p != nil {
		r.prompt = p.Total
		r.used = p.Processed
	}
	if u := delta.Usage; u != nil {
		r.usage = *u
		r.useGenerated()
	} else if delta.PromptProgress == nil && delta.Timings != nil && r.timings.GeneratedTokens > 0 {
		r.useGenerated()
	}
}

func (r *requestMetrics) useGenerated() {
	prompt := r.prompt
	if r.usage.PromptTokens > 0 {
		prompt = r.usage.PromptTokens
	}
	if prompt == 0 {
		prompt = r.timings.PrefillTokens + r.timings.CachedTokens
	}
	if prompt == 0 {
		prompt = r.rendered
	}
	generated := r.timings.GeneratedTokens
	if r.usage.CompletionTokens > 0 {
		generated = r.usage.CompletionTokens
	}
	r.used = prompt + generated
	if r.usage.TotalTokens > 0 {
		r.used = r.usage.TotalTokens
	}
}

func (r *requestMetrics) finish(completion core.Completion) {
	if !completion.TimingsProvisional && completion.Timings != (core.Timings{}) {
		r.timings = completion.Timings
	}
	if completion.Usage != (core.Usage{}) {
		r.usage = completion.Usage
	}
	r.useGenerated()
}

func (r *requestMetrics) record() core.RequestMetrics {
	return core.RequestMetrics{
		Usage: r.usage, Timings: r.timings, PreflightTokens: r.rendered, UsedContext: r.used,
	}
}

func (r *requestMetrics) event(metrics Metrics, totals turnTimings, cache core.Timings) Metrics {
	totals.add(r.timings)
	metrics.Timings = r.timings
	metrics.Timings.PrefillPerSec = totals.prefill.rate()
	metrics.Timings.GenerationPerSec = totals.generation.rate()
	metrics.Timings.CachedTokens = cache.CachedTokens
	metrics.Timings.PrefillTokens = cache.PrefillTokens
	metrics.Usage = r.usage
	metrics.UsedContext = new(r.used)
	return metrics
}
