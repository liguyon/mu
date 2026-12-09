package config

// Supported context window and ceiling limits, in tokens.
const (
	MinimumWindow  = 16_384
	DefaultCeiling = 32_768
	MaximumCeiling = 65_536

	reserveLimit   = 4_096
	reserveDivisor = 8
	resultDivisor  = 16
	inputMultiple  = 2

	percentScale       = 100
	headPercent        = 15
	foldTriggerPercent = 80
	foldTargetPercent  = 55
	tailPercent        = 25
)

// ReasoningBudget returns B for this configuration and server window.
func (c Config) ReasoningBudget(window int) int {
	if c.Reasoning == ReasoningOff {
		return 0
	}

	budget := R(min(window, c.Ceiling))
	if c.ReasoningCap != nil {
		return min(budget, *c.ReasoningCap)
	}
	return budget
}

// Wq returns the working window after holding back the reasoning budget B.
func Wq(window, ceiling, reasoningBudget int) int {
	return min(window-reasoningBudget, ceiling)
}

// R returns the output reserve.
func R(workingWindow int) int {
	return min(reserveLimit, workingWindow/reserveDivisor)
}

// P returns the prompt ceiling.
func P(workingWindow int) int {
	return workingWindow - R(workingWindow)
}

// HeadCap returns the limit for the head and tool schemas.
func HeadCap(workingWindow int) int {
	return workingWindow * headPercent / percentScale
}

// PerResultCap returns the limit for one tool result.
func PerResultCap(workingWindow int) int {
	return workingWindow / resultDivisor
}

// InputCap returns the limit for one user message.
func InputCap(workingWindow int) int {
	return inputMultiple * PerResultCap(workingWindow)
}

// FoldTrigger returns the prompt size above which to attempt a fold.
func FoldTrigger(workingWindow int) int {
	return workingWindow*foldTriggerPercent/percentScale - R(workingWindow)
}

// FoldTarget returns the desired prompt size after a fold.
func FoldTarget(workingWindow int) int {
	return workingWindow*foldTargetPercent/percentScale - R(workingWindow)
}

// Tail returns the budget for protecting recent turn groups during a fold.
func Tail(workingWindow int) int {
	return min(workingWindow*tailPercent/percentScale, FoldTarget(workingWindow)-HeadCap(workingWindow))
}
