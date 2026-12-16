package agent

import "github.com/liguyon/mu/internal/core"

// Event is a notification for the UI. Session records use core.Event instead.
type Event interface {
	isEvent()
}

// TextDelta carries streamed assistant prose.
type TextDelta struct{ Text string }

// ReasoningProgress carries a transient text fragment and the current
// completion's running token count and reasoning budget.
type ReasoningProgress struct {
	Text   string
	Tokens int
	Budget int
}

// ToolCall carries the prepared call and the tool's transcript description.
type ToolCall struct {
	Call        core.ToolCall
	Description string
}

// ToolDone carries the transcript summary for a call.
type ToolDone struct {
	CallID         string
	Summary        string
	DenialReason   string
	ArtifactID     string
	RetainedTokens int
	Counted        bool
	Denied         bool
	IsError        bool
}

// Trace carries a transcript notice and its kind, such as "stop".
type Trace struct {
	Kind string
	Text string
}

// Metrics carries turn speeds, cache measurements from the last completed
// request, and the active request's context usage.
type Metrics struct {
	UsedContext  *int
	Timings      core.Timings
	Usage        core.Usage
	PromptTokens int
	PromptCap    int
	FoldTrigger  int
}

// AskKind identifies a question for the UI.
type AskKind string

const (
	// Approval asks whether to execute a tool call.
	Approval AskKind = "approval"
	// Confirm asks whether to proceed with a session action.
	Confirm AskKind = "confirm"
)

// Answer approves an action once or permanently, or denies it with a reason.
type Answer struct {
	Reason      string
	Allow       bool
	AllowAlways bool
}

// Ask carries a question and a channel that accepts one answer.
type Ask struct {
	// Done closes when the owning work is canceled or finishes.
	Done           <-chan struct{}
	Reply          chan Answer
	Call           core.ToolCall
	Kind           AskKind
	Message        string
	CanAllowAlways bool
}

// ActivityPhase identifies what the agent is doing.
type ActivityPhase uint8

// Activity phases reported during a turn.
const (
	ActivityIdle ActivityPhase = iota
	ActivityGenerating
	ActivityAwaitingApproval
	ActivityRunningTool
	ActivityWaitingForToolResult
)

// State reports the current activity. ToolName identifies the tool being run.
type State struct {
	ToolName string
	Phase    ActivityPhase
}

// UserRecorded carries the display text after a user message has been saved.
type UserRecorded struct{ Display string }

// StopReason identifies the condition that ended a turn.
type StopReason string

// Reasons reported when a turn stops.
const (
	// ModelFinished marks the end of the turn. The answer may report unfinished work.
	ModelFinished      StopReason = "model finished"
	UserInterrupt      StopReason = "user interrupt"
	IterationCap       StopReason = "iteration cap"
	ContextFull        StopReason = "context full"
	ServerError        StopReason = "server error"
	TokenCountError    StopReason = "token-count failure"
	PersistenceError   StopReason = "persistence error"
	ToolLoop           StopReason = "tool loop"
	EmptyResponse      StopReason = "empty response"
	RepeatedTruncation StopReason = "repeated tool-call truncation"
	ReasoningOverrun   StopReason = "reasoning overrun"
	ApprovalRequired   StopReason = "approval_required"
)

// ApprovalRequirement describes the prepared call that stopped a delegated turn.
type ApprovalRequirement struct {
	Call        core.ToolCall
	Explanation string
}

// TurnAnswer contains the terminal completion text and whether it hit the output limit.
type TurnAnswer struct {
	Text      string
	Truncated bool
}

// Done reports the reason the turn ended and signals that input is accepted.
type Done struct {
	// Answer is set for ModelFinished, including output-limited completions
	// without visible text. It is nil for all other stop reasons.
	Answer   *TurnAnswer
	Approval *ApprovalRequirement
	Reason   StopReason
}

func (TextDelta) isEvent()         {}
func (ReasoningProgress) isEvent() {}
func (ToolCall) isEvent()          {}
func (ToolDone) isEvent()          {}
func (Trace) isEvent()             {}
func (Metrics) isEvent()           {}
func (Ask) isEvent()               {}
func (State) isEvent()             {}
func (UserRecorded) isEvent()      {}
func (Done) isEvent()              {}
