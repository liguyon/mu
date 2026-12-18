package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/tool"
)

// SessionInfo is the metadata presented in the session picker.
type SessionInfo struct {
	StartedAt     time.Time
	ID            string
	Model         string
	FirstUserLine string
	PeakTokens    int
}

// SessionFailure identifies an unavailable session in a discovery result.
type SessionFailure struct {
	Err error
	ID  string
}

// SessionView contains the active session metadata and replayable events.
type SessionView struct {
	ID              string
	Model           string
	ModelID         string
	Quant           string
	HeadDiagnostics *core.HeadDiagnostics
	Events          []core.Event
	ToolNames       []string
	HeadCap         int
	Wq              int
	PromptCap       int
	FoldTrigger     int
}

// SessionOutcome describes a lifecycle operation's effect on the active session.
// View and any HeadReport are available when Committed is true, even if cleanup failed.
type SessionOutcome struct {
	HeadReport string
	View       SessionView
	Committed  bool
}

// SessionHandle combines the event log with writer ownership and its public ID.
type SessionHandle interface {
	Log
	Close() error
	ID() string
}

// SessionStore owns workspace session discovery and writer creation.
type SessionStore interface {
	Create() (SessionHandle, error)
	Open(id string) (SessionHandle, error)
	// Fork returns the published writer on success. The caller retains the source.
	Fork(ctx context.Context, source SessionHandle, cutoff int, tail ...core.Event) (SessionHandle, error)
	List() ([]SessionInfo, []SessionFailure, error)
}

// LifecycleBuild is a validated, measured candidate produced by the startup
// composition root. Activate updates workspace services to use the new log
// and skill registry after the candidate is accepted.
//
//nolint:govet // Its fields define an explicit validated lifecycle handoff.
type LifecycleBuild struct {
	HeadReport  string
	ModelAlias  string
	Quant       string
	Options     Options
	Start       *core.SessionStart
	Model       Model
	Runner      Tools
	Schemas     []core.ToolSchema
	SkillBodies func() ([]SkillBody, error)
	Activate    func(SessionHandle)
}

// LifecycleProbe resolves the given catalog ID and returns the model and its current window.
type LifecycleProbe func(context.Context, string) (Model, string, string, int, error)

// Lifecycle contains the workspace-specific services needed for session
// changes. Build always uses the same validation path as initial startup.
type Lifecycle struct {
	Store       SessionStore
	Build       func(context.Context, string, tool.Selection) (LifecycleBuild, error)
	Rebuild     func(context.Context, string, core.HeadSnapshot, tool.Selection) (LifecycleBuild, error)
	Bind        func(tool.Selection) (Tools, []core.ToolSchema, error)
	Probe       LifecycleProbe
	MeasureHead func(context.Context, Model, core.HeadSnapshot) (core.HeadSnapshot, error)
	SkillBodies func() ([]SkillBody, error)
	Activate    func(SessionHandle)
}

// ConfigureLifecycle wires workspace session operations after initial startup.
func (a *Agent) ConfigureLifecycle(l Lifecycle, current SessionHandle, modelAlias, quant string, wq int) {
	a.mu.Lock()
	a.admissionVersion++
	a.lifecycle = l
	a.statsSkillBodies = l.SkillBodies
	events := current.Events()
	if start, ok := firstStart(events); ok {
		a.activeModelID = start.Model
	}
	if schemas := ctxmgr.Compile(events).Tools; schemas != nil {
		a.schemas = schemas
	}
	a.activeID, a.activeModelAlias, a.activeQuant, a.activeWq = current.ID(), modelAlias, quant, wq
	a.mu.Unlock()
}

func (a *Agent) beginLifecycle(parent context.Context) (context.Context, func(), error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.cancel != nil || a.lifecycleBusy {
		return nil, nil, errors.New("agent is busy")
	}
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	a.admissionVersion++
	a.lifecycleBusy = true
	a.lifecycleCancel = cancel
	done := make(chan struct{})
	a.lifecycleDone = done
	return ctx, func() {
		cancel()
		a.mu.Lock()
		a.lifecycleBusy = false
		a.lifecycleCancel = nil
		a.lifecycleDone = nil
		close(done)
		a.mu.Unlock()
	}, nil
}

func (a *Agent) lifecycleConfig() Lifecycle {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lifecycle
}

func (a *Agent) snapshotState() (SessionHandle, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var active SessionHandle
	if handle, ok := a.log.(SessionHandle); ok {
		active = handle
	}
	return active, a.activeModelID
}

// New creates and activates a fresh session while idle and reports the committed view and head budget.
func (a *Agent) New(parent context.Context) (SessionOutcome, error) {
	return a.newSession(parent, nil, nil)
}

// SwitchModel prepares the exact model ID and activates a fresh session with the active tools.
func (a *Agent) SwitchModel(parent context.Context, id string) (SessionOutcome, error) {
	return a.newSession(parent, &id, nil)
}

// ToolSelection is a validated set of tools for a fresh session.
type ToolSelection = tool.Selection

// ValidateToolSelection parses a tool list without changing the active session.
func ValidateToolSelection(list string) (ToolSelection, error) {
	const maxListBytes = 256
	if len(list) > maxListBytes {
		return ToolSelection{}, errors.New("tool selection is too long")
	}
	return tool.ParseSelection(list)
}

// NewWithSelection creates a fresh session with the supplied validated tools.
func (a *Agent) NewWithSelection(parent context.Context, selection ToolSelection) (SessionOutcome, error) {
	return a.newSession(parent, nil, &selection)
}

func (a *Agent) newSession(parent context.Context, switchID *string, selection *ToolSelection) (SessionOutcome, error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return SessionOutcome{}, err
	}
	defer finish()
	active, modelID := a.snapshotState()
	if switchID != nil {
		if *switchID == modelID {
			return SessionOutcome{}, nil
		}
		modelID = *switchID
	}
	l := a.lifecycleConfig()
	if l.Build == nil || l.Store == nil {
		return SessionOutcome{}, errors.New("session lifecycle is unavailable")
	}
	selected, err := freshSessionSelection(active, selection)
	if err != nil {
		return SessionOutcome{}, err
	}
	candidate, err := l.Build(ctx, modelID, selected.CatalogOrder())
	if err != nil {
		return SessionOutcome{}, err
	}
	return a.commitFreshSession(ctx, l.Store, active, candidate)
}

func freshSessionSelection(active SessionHandle, selection *ToolSelection) (ToolSelection, error) {
	if selection != nil {
		return *selection, nil
	}
	if active != nil {
		return selectionForSchemas(ctxmgr.Compile(active.Events()).Tools)
	}
	return tool.AllSelection(), nil
}

func (a *Agent) commitFreshSession(ctx context.Context, store SessionStore, active SessionHandle, candidate LifecycleBuild) (SessionOutcome, error) {
	if ctx.Err() != nil {
		return SessionOutcome{}, ctx.Err()
	}
	log, err := store.Create()
	if err != nil {
		return SessionOutcome{}, err
	}
	if err := log.Append(candidate.Start); err != nil {
		return SessionOutcome{}, errors.Join(err, log.Close())
	}
	a.activate(log, candidate, candidate.Start.Wq)
	outcome := SessionOutcome{Committed: true, View: a.CurrentSession(), HeadReport: candidate.HeadReport}
	if active != nil {
		return outcome, active.Close()
	}
	return outcome, nil
}

// Resume prepares a workspace session and waits for cache cost confirmation.
func (a *Agent) Resume(parent context.Context, id string) (SessionOutcome, error) {
	return a.resume(parent, id, true, ResumeIntent{})
}

// StartResumed activates an existing session using the supplied ID as authorization.
func StartResumed(ctx context.Context, id string, lifecycle Lifecycle, policy policy.Approval, options Options) (*Agent, error) {
	return StartResumedWithIntent(ctx, id, lifecycle, policy, options, ResumeIntent{})
}

// StartResumedWithIntent activates a session for a task or starts a delegated
// continuation after the requested approval decision has been committed.
func StartResumedWithIntent(ctx context.Context, id string, lifecycle Lifecycle, policy policy.Approval, options Options, intent ResumeIntent) (*Agent, error) {
	a := newAgent(nil, policy, options)
	a.lifecycle = lifecycle
	a.statsSkillBodies = lifecycle.SkillBodies
	if _, err := a.resume(ctx, id, false, intent); err != nil {
		return nil, err
	}
	return a, nil
}

//nolint:gocognit,cyclop // The ordered validation and commit steps are part of the lifecycle boundary.
func (a *Agent) resume(parent context.Context, id string, confirm bool, intent ResumeIntent) (_ SessionOutcome, result error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return SessionOutcome{}, err
	}
	defer finish()
	l := a.lifecycleConfig()
	if l.Store == nil || l.Probe == nil || l.Bind == nil {
		return SessionOutcome{}, errors.New("session lifecycle is unavailable")
	}
	active, _ := a.snapshotState()
	target, err := l.Store.Open(id)
	if err != nil {
		return SessionOutcome{}, err
	}
	keep := false
	defer func() {
		if !keep {
			if closeErr := target.Close(); closeErr != nil {
				result = errors.Join(result, fmt.Errorf("%w: %w", ErrSessionClose, closeErr))
			}
		}
		if result != nil {
			result = &OpenedSessionError{ID: target.ID(), Err: result}
		}
	}()
	events := target.Events()
	pending, err := session.ReadApproval(target.ID(), events)
	if err != nil {
		return SessionOutcome{}, err
	}
	if intentErr := intent.validate(pending); intentErr != nil {
		return SessionOutcome{}, intentErr
	}
	head, err := narrowedResumeHead(events, intent.Selection, pending, intent.Mode)
	if err != nil {
		return SessionOutcome{}, err
	}
	recorded, err := prepareRecordedSession(events, head, l.Bind, pending != nil)
	if err != nil {
		return SessionOutcome{}, err
	}
	modelID := recorded.start.Model
	model, modelAlias, quant, serverWindow, err := l.Probe(ctx, modelID)
	if err != nil {
		return SessionOutcome{}, err
	}
	if model == nil {
		return SessionOutcome{}, errors.New("resume model is unavailable")
	}
	if ctx.Err() != nil {
		return SessionOutcome{}, ctx.Err()
	}
	if windowErr := validateSessionWindow(serverWindow, recorded.wq, recorded.request.Params.ReasoningBudget); windowErr != nil {
		return SessionOutcome{}, fmt.Errorf("validate resume window for model %q: %w", modelID, windowErr)
	}
	head, err = measureResumeHead(ctx, model, l, head)
	if err != nil {
		return SessionOutcome{}, err
	}
	a.mu.Lock()
	options := a.options
	a.mu.Unlock()
	build := recorded.build(options, model, modelAlias, quant)
	if pending != nil {
		if build.Runner == nil || a.policy == nil {
			return SessionOutcome{}, errors.New("delegated continuation services are unavailable")
		}
		decision := core.ApprovalDecision{ID: pending.Stop.ID, Allow: intent.Mode == ResumeApprove, Reason: intent.Reason}
		if commitErr := commitApprovalDecision(ctx, target, recorded, build, head, decision); commitErr != nil {
			return SessionOutcome{}, commitErr
		}
		a.activate(target, build, recorded.wq)
		keep = true
		a.startDelegatedContinuation(parent, pending, decision)
		return SessionOutcome{Committed: true}, nil
	}
	committed, err := a.commitOrdinaryResume(ctx, target, recorded, build, head, confirm)
	if !committed {
		return SessionOutcome{}, err
	}
	keep = true
	outcome := SessionOutcome{Committed: true, View: a.CurrentSession()}
	if active != nil && active.ID() != id {
		return outcome, active.Close()
	}
	return outcome, nil
}

func (a *Agent) commitOrdinaryResume(ctx context.Context, target SessionHandle, recorded recordedSession, build LifecycleBuild, head *core.HeadSnapshot, confirm bool) (bool, error) {
	modelID := recorded.start.Model
	estimateCtx, cancelEstimate := context.WithTimeout(ctx, 30*time.Second)
	estimate, err := a.estimate(estimateCtx, modelID, build.Model, nil, recorded.request)
	cancelEstimate()
	if err != nil {
		return false, fmt.Errorf("estimate resume prefill for model %q: %w", modelID, err)
	}
	message := estimateMessage("Resume", estimate)
	if confirm && !awaitConfirm(ctx, a.events, message) {
		return false, ctx.Err()
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if !confirm {
		message = fmt.Sprintf("Activated session by ID · %d prefill tokens", estimate.Tokens)
	}
	for i := range recorded.results {
		if err := target.Append(&recorded.results[i]); err != nil {
			return false, err
		}
	}
	if err := target.Append(&core.Trace{Kind: "resume", Text: message, Head: head}); err != nil {
		return false, err
	}
	a.activate(target, build, recorded.wq)
	return true, nil
}

// Fork activates a copy of the active session before the selected user event.
// eventIndex is the zero-based position in the raw log.
func (a *Agent) Fork(parent context.Context, sourceID string, eventIndex int) (SessionOutcome, error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return SessionOutcome{}, err
	}
	defer finish()
	l := a.lifecycleConfig()
	if l.Store == nil || l.Bind == nil {
		return SessionOutcome{}, errors.New("session lifecycle is unavailable")
	}
	active, _ := a.snapshotState()
	if active == nil || active.ID() != sourceID {
		return SessionOutcome{}, errors.New("fork source is no longer the active session")
	}
	events := active.Events()
	turn, err := forkTurn(events, eventIndex)
	if err != nil {
		return SessionOutcome{}, err
	}
	recorded, err := prepareRecordedSession(events[:eventIndex], nil, l.Bind, false)
	if err != nil {
		return SessionOutcome{}, err
	}
	tail := make([]core.Event, 0, len(recorded.results)+1)
	for i := range recorded.results {
		tail = append(tail, &recorded.results[i])
	}
	tail = append(tail, &core.Trace{Kind: "fork", Text: fmt.Sprintf("Forked from session %s before turn %d", sourceID, turn)})
	a.mu.Lock()
	build := recorded.build(a.options, a.model, a.activeModelAlias, a.activeQuant)
	a.mu.Unlock()
	if ctx.Err() != nil {
		return SessionOutcome{}, ctx.Err()
	}
	fork, err := l.Store.Fork(ctx, active, eventIndex, tail...)
	if err != nil {
		return SessionOutcome{}, err
	}
	// Storage has published the fork. Finish activation even if ctx was canceled.
	a.activate(fork, build, recorded.wq)
	outcome := SessionOutcome{Committed: true, View: a.CurrentSession()}
	return outcome, active.Close()
}

func forkTurn(events []core.Event, index int) (int, error) {
	if index < 0 || index >= len(events) {
		return 0, fmt.Errorf("fork cutoff %d is out of range", index)
	}
	if user, ok := events[index].(*core.User); !ok || user == nil {
		return 0, fmt.Errorf("fork cutoff %d does not identify a user event", index)
	}
	turn := 0
	for _, event := range events[:index+1] {
		if user, ok := event.(*core.User); ok && user != nil {
			turn++
		}
	}
	return turn, nil
}

type recordedSession struct {
	start   *core.SessionStart
	runner  Tools
	results []core.ToolResult
	request core.Request
	wq      int
}

func prepareRecordedSession(events []core.Event, head *core.HeadSnapshot, bind func(tool.Selection) (Tools, []core.ToolSchema, error), deciding bool) (recordedSession, error) {
	start, ok := firstStart(events)
	if !ok {
		return recordedSession{}, errors.New("session has no start record")
	}
	if start.Model == "" {
		return recordedSession{}, errors.New("session has no recorded model ID")
	}
	wq := recordedWq(events, start)
	var request core.Request
	var results []core.ToolResult
	if deciding {
		request = ctxmgr.Compile(sessionHeadEvents(events, head))
	} else {
		request, results = prepareResume(events)
		if head != nil {
			request.Tools = head.ToolSchemas
		}
	}
	selection, err := selectionForSchemas(request.Tools)
	if err != nil {
		return recordedSession{}, err
	}
	runner, schemas, err := bind(selection)
	if err != nil {
		return recordedSession{}, err
	}
	if request.Tools == nil {
		request.Tools = schemas
	}
	if request.MaxTokens <= 0 {
		request.MaxTokens = config.R(wq)
	}
	return recordedSession{request: request, start: start, runner: runner, results: results, wq: wq}, nil
}

func (r recordedSession) build(options Options, model Model, modelAlias, quant string) LifecycleBuild {
	options.Params = r.request.Params
	options.Budget = ctxmgr.NewBudget(r.wq)
	options.MaxTokens = r.request.MaxTokens
	options.InitialPrefillRate = 0
	return LifecycleBuild{
		Start: r.start, Options: options, Model: model, ModelAlias: modelAlias, Quant: quant,
		Runner: r.runner, Schemas: r.request.Tools,
	}
}

func validateSessionWindow(serverWindow, workingWindow int, reasoningBudget *int) error {
	reserved := 0
	if reasoningBudget != nil {
		reserved = *reasoningBudget
	}
	if workingWindow <= 0 || reserved < 0 {
		return fmt.Errorf("invalid recorded working window %d or reasoning budget %d", workingWindow, reserved)
	}
	if serverWindow < workingWindow || serverWindow-workingWindow < reserved {
		return fmt.Errorf("server window %d cannot fit recorded working window %d and reasoning budget %d", serverWindow, workingWindow, reserved)
	}
	return nil
}

func prepareResume(events []core.Event) (core.Request, []core.ToolResult) {
	results := pendingInterruptResults(events)
	previewEvents := append([]core.Event(nil), events...)
	for i := range results {
		previewEvents = append(previewEvents, &results[i])
	}
	return ctxmgr.Compile(previewEvents), results
}

func schemaNames(schemas []core.ToolSchema) []string {
	names := make([]string, len(schemas))
	for i, schema := range schemas {
		names[i] = schema.Name
	}
	return names
}

func selectionForSchemas(schemas []core.ToolSchema) (tool.Selection, error) {
	if schemas == nil {
		return tool.AllSelection(), nil
	}
	return tool.SelectionFromNames(schemaNames(schemas))
}

// Reload prepares a new head and waits for cache cost confirmation.
func (a *Agent) Reload(parent context.Context) (SessionOutcome, error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return SessionOutcome{}, err
	}
	defer finish()
	l := a.lifecycleConfig()
	active, modelID := a.snapshotState()
	if active == nil {
		return SessionOutcome{}, errors.New("active session is unavailable")
	}
	events := active.Events()
	if pendingErr := checkActiveHistory(events); pendingErr != nil {
		return SessionOutcome{}, pendingErr
	}
	if l.Build == nil {
		return SessionOutcome{}, errors.New("session lifecycle is unavailable")
	}
	previous := ctxmgr.Compile(events)
	selection, err := selectionForSchemas(previous.Tools)
	if err != nil {
		return SessionOutcome{}, err
	}
	a.applyActiveDefaults(&previous, events)
	candidate, err := rebuildHead(ctx, l, modelID, events, previous, selection.CatalogOrder())
	if err != nil {
		return SessionOutcome{}, err
	}
	next := ctxmgr.Compile([]core.Event{candidate.Start})
	// Include the conversation when estimating the shared prefix after a head change.
	if len(previous.Messages) > 0 {
		next.Messages = append(next.Messages, previous.Messages[1:]...)
	}
	estimate, err := a.estimate(ctx, modelID, candidate.Model, &previous, next)
	if err != nil {
		return SessionOutcome{}, err
	}
	message := estimateMessage("Reload", estimate)
	if !awaitConfirm(ctx, a.events, message) {
		return SessionOutcome{}, ctx.Err()
	}
	if ctx.Err() != nil {
		return SessionOutcome{}, ctx.Err()
	}
	snapshot := candidate.Start.HeadSnapshot
	snapshot.W, snapshot.Ceiling, snapshot.Wq = candidate.Start.W, candidate.Start.Ceiling, candidate.Start.Wq
	if err := active.Append(&core.Trace{Kind: "reload", Text: message, Head: &snapshot}); err != nil {
		return SessionOutcome{}, err
	}
	a.activate(active, candidate, candidate.Start.Wq)
	return SessionOutcome{Committed: true, View: a.CurrentSession()}, nil
}

func rebuildHead(ctx context.Context, l Lifecycle, modelID string, events []core.Event, previous core.Request, selection tool.Selection) (LifecycleBuild, error) {
	start, ok := firstStart(events)
	if !ok || l.Rebuild == nil || !hasRecordedSettings(events) {
		return l.Build(ctx, modelID, selection)
	}
	ceiling := start.Ceiling
	for _, event := range events {
		if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Head != nil && trace.Head.Ceiling > 0 {
			ceiling = trace.Head.Ceiling
		}
	}
	return l.Rebuild(ctx, modelID, core.HeadSnapshot{
		Wq: recordedWq(events, start), Ceiling: ceiling,
		RequestSettings: &core.RequestSettings{Params: previous.Params, MaxTokens: previous.MaxTokens},
	}, selection)
}

// Sessions lists the workspace sessions.
func (a *Agent) Sessions(parent context.Context) ([]SessionInfo, []SessionFailure, error) {
	ctx, finish, err := a.beginLifecycle(parent)
	if err != nil {
		return nil, nil, err
	}
	defer finish()
	l := a.lifecycleConfig()
	if l.Store == nil {
		return nil, nil, errors.New("session lifecycle is unavailable")
	}
	sessions, failures, err := l.Store.List()
	return sessions, failures, errors.Join(err, ctx.Err())
}

// CurrentSession returns a view of the active session.
func (a *Agent) CurrentSession() SessionView {
	a.mu.Lock()
	defer a.mu.Unlock()
	events := a.log.Events()
	return SessionView{
		ID: a.activeID, Model: a.activeModelAlias, ModelID: a.activeModelID, Quant: a.activeQuant, Wq: a.activeWq, Events: events, ToolNames: schemaNames(a.schemas),
		HeadDiagnostics: latestHeadSnapshot(events).Diagnostics, HeadCap: a.options.Budget.HeadCap,
		PromptCap: a.options.Budget.PromptCap, FoldTrigger: config.FoldTrigger(a.activeWq),
	}
}

// Close finishes pending work and releases the active session.
func (a *Agent) Close() error {
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		if a.cancel != nil {
			a.cancel()
		}
		if a.lifecycleCancel != nil {
			a.lifecycleCancel()
		}
		turnDone, lifecycleDone := a.notified, a.lifecycleDone
		a.mu.Unlock()

		for turnDone != nil || lifecycleDone != nil {
			select {
			case <-a.events:
			case <-turnDone:
				turnDone = nil
			case <-lifecycleDone:
				lifecycleDone = nil
			}
		}

		a.mu.Lock()
		active, ok := a.log.(interface{ Close() error })
		a.mu.Unlock()
		if ok && active != nil {
			a.closeErr = active.Close()
		}
	})
	return a.closeErr
}

// FinalSession returns the session and its estimated resume cost after Close completes.
func (a *Agent) FinalSession() (SessionView, *PrefillEstimate) {
	view := a.CurrentSession()
	if unavailableWhilePending(view.Events) != nil {
		return view, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := prepareResume(view.Events)
	a.applyActiveDefaults(&req, view.Events)
	estimate, err := a.estimate(ctx, view.ModelID, a.model, nil, req)
	if err != nil || ctx.Err() != nil {
		return view, nil
	}
	return view, &estimate
}

func (a *Agent) activate(log SessionHandle, candidate LifecycleBuild, wq int) {
	a.mu.Lock()
	if candidate.Activate != nil {
		a.lifecycle.Activate = candidate.Activate
	}
	if a.lifecycle.Activate != nil {
		a.lifecycle.Activate(log)
	}
	a.tools, a.schemas = candidate.Runner, candidate.Schemas
	rate := a.lastPrefillRate
	if candidate.Start.Model != a.activeModelID {
		rate = candidate.Options.InitialPrefillRate
	}
	a.model, a.options = candidate.Model, candidate.Options
	a.initSession(log)
	if candidate.SkillBodies != nil {
		a.statsSkillBodies = candidate.SkillBodies
	}
	if a.options.InitialPrefillRate <= 0 {
		a.options.InitialPrefillRate = rate
	}
	a.lastPrefillRate = rate
	a.lastCache = core.Timings{}
	a.activeModelID = candidate.Start.Model
	a.activeID, a.activeModelAlias, a.activeQuant, a.activeWq = log.ID(), candidate.ModelAlias, candidate.Quant, wq
	a.mu.Unlock()
}

func (a *Agent) estimate(ctx context.Context, modelID string, model Model, previous *core.Request, next core.Request) (PrefillEstimate, error) {
	var old []core.Piece
	var err error
	if previous != nil {
		old, err = countWithModel(ctx, model, *previous)
		if err != nil {
			return PrefillEstimate{}, err
		}
	}
	current, err := countWithModel(ctx, model, next)
	if err != nil {
		return PrefillEstimate{}, err
	}
	tokens := len(current) - sharedPrefix(old, current)
	if previous == nil {
		tokens = len(current)
	}
	estimate := PrefillEstimate{Tokens: tokens}
	a.mu.Lock()
	var rate float64
	if modelID == a.activeModelID {
		rate = a.lastPrefillRate
	}
	a.mu.Unlock()
	if tokens == 0 {
		seconds := 0.0
		estimate.Seconds = &seconds
	} else if validPrefillRate(rate) {
		seconds := float64(tokens) / rate
		estimate.Seconds = &seconds
	}
	return estimate, nil
}

func countWithModel(ctx context.Context, model Model, req core.Request) ([]core.Piece, error) {
	prompt, err := model.Render(ctx, req)
	if err != nil {
		return nil, err
	}
	return model.Tokenize(ctx, prompt)
}

func sharedPrefix(a, b []core.Piece) int {
	i := 0
	for i < len(a) && i < len(b) && a[i].ID == b[i].ID {
		i++
	}
	return i
}

func estimateMessage(action string, estimate PrefillEstimate) string {
	message := fmt.Sprintf("%s session? Re-prefill cost: %d tok", action, estimate.Tokens)
	if estimate.Seconds != nil {
		message += fmt.Sprintf(" · %.1fs", *estimate.Seconds)
	}
	return message
}

func awaitConfirm(ctx context.Context, events chan Event, message string) bool {
	reply := make(chan Answer, 1)
	select {
	case events <- Ask{Kind: Confirm, Done: ctx.Done(), Message: message, Reply: reply}:
	case <-ctx.Done():
		return false
	}
	select {
	case answer, ok := <-reply:
		return ok && answer.Allow
	case <-ctx.Done():
		return false
	}
}

func firstStart(events []core.Event) (*core.SessionStart, bool) {
	if len(events) == 0 {
		return nil, false
	}
	start, ok := events[0].(*core.SessionStart)
	return start, ok && start != nil
}

func recordedWq(events []core.Event, start *core.SessionStart) int {
	wq := start.Wq
	for _, event := range events {
		if trace, ok := event.(*core.Trace); ok && trace != nil && trace.Head != nil {
			if trace.Head.Wq > 0 {
				wq = trace.Head.Wq
			}
		}
	}
	return wq
}

func pendingInterruptResults(events []core.Event) []core.ToolResult {
	var pending []core.ToolResult
	for i, event := range events {
		if assistant, ok := event.(*core.Assistant); ok && assistant != nil && len(assistant.ToolCalls) != 0 {
			pending = append(pending, interruptedBatch(assistant.ToolCalls, events[i+1:])...)
		}
	}
	return pending
}

func interruptedBatch(calls []core.ToolCall, events []core.Event) []core.ToolResult {
	const message = "interrupted before completion; the command may or may not have run"
	answered, pause, decision := interruptedBatchState(events, len(calls))
	var pending []core.ToolResult
	for index, call := range calls {
		if answered[call.ID] {
			continue
		}
		result := failedToolResult(call.ID, message)
		if decision != nil && index >= pause.CallIndex {
			result = interruptedApprovalResult(call.ID, decision, index > pause.CallIndex)
		}
		pending = append(pending, result)
		answered[call.ID] = true
	}
	return pending
}

func interruptedBatchState(events []core.Event, callCount int) (map[string]bool, *core.ApprovalStop, *core.ApprovalDecision) {
	answered := make(map[string]bool, callCount)
	var pause *core.ApprovalStop
	var decision *core.ApprovalDecision
scan:
	for _, event := range events {
		switch record := event.(type) {
		case *core.Assistant:
			break scan
		case *core.ToolResult:
			if record != nil {
				answered[record.CallID] = true
			}
		case *core.Trace:
			if record != nil && record.Approval != nil {
				pause = record.Approval
			}
			if record != nil && record.Decision != nil && pause != nil && record.Decision.ID == pause.ID {
				decision = record.Decision
			}
		}
	}
	return answered, pause, decision
}

func interruptedApprovalResult(id string, decision *core.ApprovalDecision, skipped bool) core.ToolResult {
	switch {
	case skipped:
		return skippedAfterApproval(id)
	case decision.Allow:
		const uncertain = "The approved call was interrupted and may or may not have run. Ask the user to inspect its side effects before requesting more work."
		return failedToolResult(id, uncertain)
	default:
		result := failedToolResult(id, denialMessage(decision.Reason))
		result.Outcome = core.ToolDenied
		result.DenialReason = decision.Reason
		return result
	}
}
