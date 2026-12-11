package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/server"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/skill"
	"github.com/liguyon/mu/internal/tool"
	"github.com/liguyon/mu/internal/ui"
)

const propsTimeout = 5 * time.Second
const startupProbeTimeout = 30 * time.Second

const (
	startupProbeInput = "What is 2 + 2?"
	answerNowMessage  = "Answer now."
)

type startupResolver struct {
	log      *session.Session
	registry *skill.Registry
	mu       sync.RWMutex
}

func (r *startupResolver) Set(log *session.Session, registry *skill.Registry) {
	r.mu.Lock()
	r.log, r.registry = log, registry
	r.mu.Unlock()
}
func (r *startupResolver) ArtifactPath(id string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.log == nil {
		return ""
	}
	return r.log.ArtifactPath(id)
}
func (r *startupResolver) SkillBody(name string) (string, string, error) {
	r.mu.RLock()
	registry := r.registry
	r.mu.RUnlock()
	if registry == nil {
		return "", "", errors.New("skill registry is unavailable")
	}
	return registry.SkillBody(name)
}

func (r *startupResolver) SkillEntries() ([]skill.Entry, error) {
	r.mu.RLock()
	registry := r.registry
	r.mu.RUnlock()
	if registry == nil {
		return nil, errors.New("skill registry is unavailable")
	}
	return registry.Entries()
}

type workspaceLog struct {
	*session.Session
	id string
}

func (l *workspaceLog) ID() string { return l.id }

type workspaceSessionStore struct{ workspace string }

func (s workspaceSessionStore) Create() (agent.SessionHandle, error) {
	log, err := session.Create(s.workspace)
	if err != nil {
		return nil, err
	}
	return &workspaceLog{Session: log, id: filepath.Base(logDir(log))}, nil
}
func (s workspaceSessionStore) Open(id string) (agent.SessionHandle, error) {
	list, err := session.List(s.workspace)
	if err != nil {
		return nil, err
	}
	for _, info := range list {
		if filepath.Base(info.Dir) == id {
			log, openErr := session.Open(info.Dir)
			if openErr != nil {
				return nil, openErr
			}
			return &workspaceLog{Session: log, id: id}, nil
		}
	}
	return nil, fmt.Errorf("session %q not found", id)
}
func (s workspaceSessionStore) List() ([]agent.SessionInfo, error) {
	list, err := session.List(s.workspace)
	if err != nil {
		return nil, err
	}
	result := make([]agent.SessionInfo, 0, len(list))
	for _, info := range list {
		result = append(result, agent.SessionInfo{ID: filepath.Base(info.Dir), StartedAt: info.StartedAt, Model: info.Model, FirstUserLine: info.FirstUserLine, PeakTokens: info.PeakTokens})
	}
	return result, nil
}

func logDir(log *session.Session) string { return log.Directory() }

func start(ctx context.Context, workspace string) (*agent.Agent, ui.FooterInfo, ui.SkillSource, error) {
	return startWithDiagnostics(ctx, workspace, os.Stderr)
}

//nolint:cyclop // Startup validates and wires the complete session boundary.
func startWithDiagnostics(ctx context.Context, workspace string, diagnostics io.Writer) (*agent.Agent, ui.FooterInfo, ui.SkillSource, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, ui.FooterInfo{}, nil, err
	}
	client := server.New(cfg.ServerURL)
	propsCtx, cancel := context.WithTimeout(ctx, propsTimeout)
	props, err := client.Props(propsCtx)
	cancel()
	if err != nil {
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("connect to llama-server at %s: %w", cfg.ServerURL, err)
	}
	if props.Window < config.MinimumWindow {
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("per-slot context window %d is below the required %d; increase --ctx-size or use fewer slots", props.Window, config.MinimumWindow)
	}

	window, reasoningBudget, err := startupWindow(cfg, props.Window)
	if err != nil {
		return nil, ui.FooterInfo{}, nil, err
	}
	budget := ctxmgr.NewBudget(window)
	reasoningEnabled := cfg.Reasoning == config.ReasoningBudget
	params := core.Params{ChatTemplateKwargs: map[string]any{"enable_thinking": reasoningEnabled}}
	if reasoningEnabled {
		params.ReasoningBudget = &reasoningBudget
		params.ReasoningBudgetMessage = answerNowMessage
	}
	resolver := &startupResolver{}
	runner := tool.New(workspace, resolver)
	completionLimit := budget.Reserve + reasoningBudget
	req := core.Request{Params: params, Tools: runner.Schemas(), MaxTokens: completionLimit}
	// Normalize nested schema values to their persisted JSON representation so
	// startup fingerprints and replay fingerprints cover the same bytes.
	schemaData, err := json.Marshal(req.Tools)
	if err != nil {
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("encode tool schemas: %w", err)
	}
	if err = json.Unmarshal(schemaData, &req.Tools); err != nil {
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("normalize tool schemas: %w", err)
	}
	head, err := buildHead(ctx, client, workspace, req, diagnostics)
	if err != nil {
		return nil, ui.FooterInfo{}, nil, err
	}
	headLimit := config.HeadCap(window)
	report := head.tokens.report(headLimit)
	if head.tokens.total > headLimit {
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("session head exceeds its token cap (%s)", report)
	}
	probe := req
	probe.Messages = []core.Message{{Role: core.RoleSystem, Content: head.system}, {Role: core.RoleUser, Content: startupProbeInput}}
	probe.MaxTokens = 1
	if reasoningEnabled {
		probe.Params.ReasoningBudget = new(1)
		probe.MaxTokens = 48
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, startupProbeTimeout)
	probeTimings, probeErr := startupProbe(probeCtx, client, probe, reasoningEnabled)
	if probeErr != nil {
		cancelProbe()
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("startup probe: %w", probeErr)
	}
	cancelProbe()
	if _, reportErr := fmt.Fprintf(diagnostics, "Session head (%s)\n", report); reportErr != nil {
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("report session head budget: %w", reportErr)
	}

	log, err := session.Create(workspace)
	if err != nil {
		return nil, ui.FooterInfo{}, nil, fmt.Errorf("create session: %w", err)
	}
	if err := log.Append(&core.SessionStart{
		Head:            head.system,
		ToolSchemaHash:  head.schemaHash,
		ToolSchemas:     req.Tools,
		RequestSettings: &core.RequestSettings{Params: params, MaxTokens: completionLimit},
		Diagnostics:     head.tokens.diagnostics(head.index),
		StartedAt:       time.Now().UTC(),
		Model:           props.Model,
		W:               props.Window,
		Ceiling:         cfg.Ceiling,
		Wq:              window,
	}); err != nil {
		return nil, ui.FooterInfo{}, nil, errors.Join(fmt.Errorf("record session start: %w", err), log.Close())
	}
	resolver.Set(log, head.skills)
	initialPrefillRate := probeTimings.PrefillPerSec
	current := &workspaceLog{Session: log, id: filepath.Base(log.Directory())}
	a := agent.New(client, current, runner, policy.ForWorkspace(workspace), agent.Options{
		Params:             params,
		Budget:             budget,
		MaxTokens:          completionLimit,
		IterationCap:       cfg.IterationCap,
		ToolCallCap:        cfg.ToolCallCap,
		InitialPrefillRate: initialPrefillRate,
	})
	a.ConfigureLifecycle(agent.Lifecycle{
		Store:       workspaceSessionStore{workspace: workspace},
		SkillBodies: captureSkillBodies(head.skills),
		Build: func(buildCtx context.Context) (agent.LifecycleBuild, error) {
			return buildLifecycle(buildCtx, workspace, resolver)
		},
		Probe: func(probeCtx context.Context) (agent.Model, string, string, int, error) {
			currentCfg, cfgErr := config.Load()
			if cfgErr != nil {
				return nil, "", "", 0, cfgErr
			}
			probeClient := server.New(currentCfg.ServerURL)
			propsCtx, cancel := context.WithTimeout(probeCtx, propsTimeout)
			defer cancel()
			freshProps, probeErr := probeClient.Props(propsCtx)
			if probeErr != nil {
				return nil, "", "", 0, probeErr
			}
			return probeClient, freshProps.Model, freshProps.Quant, freshProps.Window, nil
		},
		Activate: func(handle agent.SessionHandle) {
			if wrapped, ok := handle.(*workspaceLog); ok {
				resolver.Set(wrapped.Session, head.skills)
			}
		},
	}, current, props.Model, props.Quant, window)
	return a, ui.FooterInfo{
		Workspace: workspace, Model: props.Model, Quant: props.Quant, Wq: window,
		PromptCap: budget.PromptCap, FoldTrigger: config.FoldTrigger(window),
	}, resolver, nil
}

func startupWindow(cfg config.Config, serverWindow int) (int, int, error) {
	reasoningBudget := cfg.ReasoningBudget(serverWindow)
	window := config.Wq(serverWindow, cfg.Ceiling, reasoningBudget)
	if cfg.Reasoning != config.ReasoningBudget || window >= config.MinimumWindow {
		return window, reasoningBudget, nil
	}
	neededWindow := config.MinimumWindow + cfg.ReasoningBudget(config.MinimumWindow)
	for {
		next := config.MinimumWindow + cfg.ReasoningBudget(neededWindow)
		if next == neededWindow {
			break
		}
		neededWindow = next
	}
	return 0, 0, fmt.Errorf("reported per-slot context window %d leaves working window %d after reserving reasoning budget %d; need at least %d raw tokens to leave the required %d-token working window (increase --ctx-size or use fewer slots)", serverWindow, window, reasoningBudget, neededWindow, config.MinimumWindow)
}

func buildLifecycle(ctx context.Context, workspace string, resolver *startupResolver) (agent.LifecycleBuild, error) {
	cfg, err := config.Load()
	if err != nil {
		return agent.LifecycleBuild{}, err
	}
	client := server.New(cfg.ServerURL)
	propsCtx, cancel := context.WithTimeout(ctx, propsTimeout)
	props, err := client.Props(propsCtx)
	cancel()
	if err != nil {
		return agent.LifecycleBuild{}, fmt.Errorf("connect to llama-server at %s: %w", cfg.ServerURL, err)
	}
	if props.Window < config.MinimumWindow {
		return agent.LifecycleBuild{}, fmt.Errorf("per-slot context window %d is below the required %d", props.Window, config.MinimumWindow)
	}
	window, reasoningBudget, err := startupWindow(cfg, props.Window)
	if err != nil {
		return agent.LifecycleBuild{}, err
	}
	budget := ctxmgr.NewBudget(window)
	reasoningEnabled := cfg.Reasoning == config.ReasoningBudget
	params := core.Params{ChatTemplateKwargs: map[string]any{"enable_thinking": reasoningEnabled}}
	if reasoningEnabled {
		params.ReasoningBudget = &reasoningBudget
		params.ReasoningBudgetMessage = answerNowMessage
	}
	runner := tool.New(workspace, resolver)
	completionLimit := budget.Reserve + reasoningBudget
	req := core.Request{Params: params, Tools: runner.Schemas(), MaxTokens: completionLimit}
	schemaData, err := json.Marshal(req.Tools)
	if err != nil {
		return agent.LifecycleBuild{}, fmt.Errorf("encode tool schemas: %w", err)
	}
	if err = json.Unmarshal(schemaData, &req.Tools); err != nil {
		return agent.LifecycleBuild{}, fmt.Errorf("normalize tool schemas: %w", err)
	}
	head, err := buildHead(ctx, client, workspace, req, io.Discard)
	if err != nil {
		return agent.LifecycleBuild{}, err
	}
	headLimit := config.HeadCap(window)
	if head.tokens.total > headLimit {
		return agent.LifecycleBuild{}, fmt.Errorf("session head exceeds its token cap (%s)", head.tokens.report(headLimit))
	}
	probe := req
	probe.Messages = []core.Message{{Role: core.RoleSystem, Content: head.system}, {Role: core.RoleUser, Content: startupProbeInput}}
	probe.MaxTokens = 1
	if reasoningEnabled {
		probe.Params.ReasoningBudget = new(1)
		probe.MaxTokens = 48
	}
	probeCtx, cancelProbe := context.WithTimeout(ctx, startupProbeTimeout)
	timings, err := startupProbe(probeCtx, client, probe, reasoningEnabled)
	cancelProbe()
	if err != nil {
		return agent.LifecycleBuild{}, fmt.Errorf("startup probe: %w", err)
	}
	start := &core.SessionStart{Head: head.system, ToolSchemaHash: head.schemaHash, ToolSchemas: req.Tools,
		Diagnostics:     head.tokens.diagnostics(head.index),
		RequestSettings: &core.RequestSettings{Params: params, MaxTokens: completionLimit}, StartedAt: time.Now().UTC(),
		Model: props.Model, W: props.Window, Ceiling: cfg.Ceiling, Wq: window}
	options := agent.Options{Params: params, Budget: budget, MaxTokens: completionLimit, IterationCap: cfg.IterationCap,
		ToolCallCap: cfg.ToolCallCap, InitialPrefillRate: timings.PrefillPerSec}
	return agent.LifecycleBuild{Start: start, Options: options, Model: client, ModelName: props.Model, Quant: props.Quant,
		HeadReport:  fmt.Sprintf("Session head (%s)", head.tokens.report(headLimit)),
		SkillBodies: captureSkillBodies(head.skills),
		Activate: func(handle agent.SessionHandle) {
			if wrapped, ok := handle.(*workspaceLog); ok {
				resolver.Set(wrapped.Session, head.skills)
			}
		}}, nil
}

func captureSkillBodies(registry *skill.Registry) func() ([]agent.SkillBody, error) {
	return func() ([]agent.SkillBody, error) {
		bodies, err := registry.Bodies()
		if err != nil {
			return nil, err
		}
		result := make([]agent.SkillBody, len(bodies))
		for i, body := range bodies {
			result[i] = agent.SkillBody{Name: body.Name, Text: body.Text}
		}
		return result, nil
	}
}

func startupProbe(ctx context.Context, client *server.Client, probe core.Request, requireReasoning bool) (core.Timings, error) {
	prompt, err := client.Render(ctx, probe)
	if err != nil {
		return core.Timings{}, fmt.Errorf("render: %w", err)
	}
	if _, tokenErr := client.Tokenize(ctx, prompt); tokenErr != nil {
		return core.Timings{}, fmt.Errorf("tokenize: %w", tokenErr)
	}
	marker := ""
	if requireReasoning {
		marker = answerNowMessage
	}
	timings, err := client.StartupProbeTimings(ctx, probe, marker)
	if err != nil {
		return core.Timings{}, fmt.Errorf("completion: %w", err)
	}
	return timings, nil
}
