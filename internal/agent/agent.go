// Package agent coordinates a model, session log, and workspace tools for the UI.
package agent

import (
	"context"
	"sync"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

// Model renders, tokenizes, and streams a model request.
type Model interface {
	Render(context.Context, core.Request) (string, error)
	Tokenize(context.Context, string) ([]core.Piece, error)
	TokenizeReasoning(context.Context, string) ([]core.Piece, error)
	Stream(context.Context, core.Request, func(core.Delta)) (core.Completion, error)
}

// Log owns the session history and artifact storage.
type Log interface {
	Append(core.Event) error
	Events() []core.Event
	ReserveArtifact() (string, error)
	WriteArtifact(string, []byte) error
	ArtifactPath(string) string
}

// Tools prepares, describes, and executes the available tool calls.
type Tools interface {
	Schemas() []core.ToolSchema
	Repair(core.ToolCall) (core.ToolCall, []string, error)
	Describe(core.ToolCall) string
	Run(context.Context, core.ToolCall) core.ToolOutput
}

// Verdict decides whether a call needs approval.
type Verdict uint8

const (
	// Prompt requires approval from the event consumer.
	Prompt Verdict = iota
	// Allow lets the call run immediately.
	Allow
)

// Policy decides if the agent should prompt before executing a call.
type Policy interface {
	Check(core.ToolCall) Verdict
}

// permanentApprovalPolicy adds the option of saving a pending approval.
type permanentApprovalPolicy interface {
	Policy
	CanAllowAlways(core.ToolCall) bool
	AllowAlways(core.ToolCall) error
}

// PromptPolicy is the temporary policy for the MVP tools.
type PromptPolicy struct{}

// Check reports the approval requirement for a call.
func (PromptPolicy) Check(call core.ToolCall) Verdict {
	switch call.Name {
	case "read", "grep", "glob":
		return Allow
	default:
		return Prompt
	}
}

// Options contains the fixed settings used to build requests and bound turns.
type Options struct {
	FoldMode           string
	Params             core.Params
	Budget             ctxmgr.Budget
	MaxTokens          int
	IterationCap       int
	ToolCallCap        int
	InitialPrefillRate float64
}

// Input contains the model text and optional distinct transcript text.
type Input struct {
	Text       string
	Display    string
	Invocation string
}

// SkillBody is a current winning skill body used by diagnostics.
type SkillBody struct {
	Name string
	Text string
}

// Agent is the UI-facing turn facade.
//
//nolint:govet // Request and lifecycle state are kept grouped for safe handoffs.
type Agent struct {
	closeOnce        sync.Once
	closeErr         error
	closed           bool
	foldWarned       bool
	lifecycleBusy    bool
	admissionVersion uint64
	activeWq         int
	lastPrefillRate  float64
	lastCache        core.Timings
	options          Options
	mu               sync.Mutex
	model            Model
	policy           Policy
	tools            Tools
	log              Log
	events           chan Event
	cancel           context.CancelFunc
	notified         <-chan struct{}
	foldCounts       map[string]int
	schemas          []core.ToolSchema
	lifecycleCancel  context.CancelFunc
	lifecycleDone    chan struct{}
	lifecycle        Lifecycle
	statsSkillBodies func() ([]SkillBody, error)
	activeID         string
	activeModelID    string
	activeModelAlias string
	activeQuant      string
}

// New attaches the agent to an initialized session.
func New(model Model, log Log, tools Tools, policy Policy, options Options) *Agent {
	a := newAgent(tools, policy, options)
	a.model = model
	a.initSession(log)
	return a
}

func (a *Agent) initSession(log Log) {
	a.log = log
	a.foldCounts = make(map[string]int)
	a.foldWarned = false
	for _, event := range log.Events() {
		if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Notice != nil && trace.Notice.Type == core.TraceFoldExhausted {
			a.foldWarned = true
			break
		}
	}
}

func newAgent(tools Tools, policy Policy, options Options) *Agent {
	if options.ToolCallCap <= 0 {
		options.ToolCallCap = config.Defaults().ToolCallCap
	}
	var schemas []core.ToolSchema
	if tools != nil {
		schemas = tools.Schemas()
	}
	return &Agent{
		tools: tools, policy: policy, options: options,
		events: make(chan Event, 1), schemas: schemas,
		lastPrefillRate: options.InitialPrefillRate,
	}
}

// Events returns the event channel for a single consumer.
func (a *Agent) Events() <-chan Event {
	return a.events
}

// Interrupt cancels the active turn or lifecycle operation, if any.
func (a *Agent) Interrupt() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.admissionVersion++
	if a.cancel != nil {
		a.cancel()
	}
	if a.lifecycleCancel != nil {
		a.lifecycleCancel()
	}
}
