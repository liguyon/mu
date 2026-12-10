// Package agent coordinates a model, session log, and workspace tools for the UI.
package agent

import (
	"context"
	"errors"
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
	Params             core.Params
	Budget             ctxmgr.Budget
	MaxTokens          int
	IterationCap       int
	ToolCallCap        int
	InitialPrefillRate float64
}

// Input contains the model text and optional distinct transcript text.
type Input struct {
	Text    string
	Display string
}

// Agent is the UI-facing turn facade.
type Agent struct {
	model           Model
	log             Log
	tools           Tools
	policy          Policy
	events          chan Event
	schemas         []core.ToolSchema
	cancel          context.CancelFunc
	notified        <-chan struct{}
	options         Options
	mu              sync.Mutex
	lastCache       core.Timings
	lastPrefillRate float64
}

// New attaches the agent to an initialized session.
func New(model Model, log Log, tools Tools, policy Policy, options Options) *Agent {
	if options.ToolCallCap <= 0 {
		options.ToolCallCap = config.Defaults().ToolCallCap
	}
	return &Agent{
		model: model, log: log, tools: tools, policy: policy, options: options,
		events: make(chan Event, 1), schemas: tools.Schemas(),
		lastPrefillRate: options.InitialPrefillRate,
	}
}

// Events returns the event channel for a single consumer.
func (a *Agent) Events() <-chan Event {
	return a.events
}

// Submit starts a turn when the agent is idle.
func (a *Agent) Submit(input Input) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		return errors.New("agent is busy")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	previous := a.notified
	notified := make(chan struct{})
	a.notified = notified
	go a.run(ctx, input, previous, notified)
	return nil
}

// Interrupt cancels the active turn, if any.
func (a *Agent) Interrupt() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}
