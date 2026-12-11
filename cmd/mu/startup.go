package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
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
	log, err := session.OpenByID(s.workspace, id)
	if err != nil {
		return nil, err
	}
	return &workspaceLog{Session: log, id: id}, nil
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

type startupRuntime struct {
	agent     *agent.Agent
	resolver  *startupResolver
	workspace string
	model     string
	quant     string
	window    int
}

type startupOutput struct {
	diagnostics io.Writer
	reportHead  bool
}

func startRuntime(ctx context.Context, workspace string, output startupOutput) (*startupRuntime, error) {
	resolver := &startupResolver{}
	build, runner, err := prepareRuntime(ctx, workspace, resolver, output.diagnostics)
	if err != nil {
		return nil, err
	}
	if output.reportHead {
		if _, err = fmt.Fprintln(output.diagnostics, build.HeadReport); err != nil {
			return nil, fmt.Errorf("report session head budget: %w", err)
		}
	}

	store := workspaceSessionStore{workspace: workspace}
	current, err := store.Create()
	if err != nil {
		return nil, fmt.Errorf("create session: %w", err)
	}
	if err := current.Append(build.Start); err != nil {
		return nil, errors.Join(fmt.Errorf("record session start: %w", err), current.Close())
	}
	build.Activate(current)
	a := agent.New(build.Model, current, runner, policy.ForWorkspace(workspace), build.Options)
	a.ConfigureLifecycle(workspaceLifecycle(workspace, resolver, build.SkillBodies, build.Activate), current, build.ModelName, build.Quant, build.Start.Wq)
	return &startupRuntime{
		agent: a, workspace: workspace, model: build.ModelName, quant: build.Quant,
		window: build.Start.Wq, resolver: resolver,
	}, nil
}

func startResumedRuntime(ctx context.Context, workspace, id string) (*startupRuntime, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	userDir, err := userHeadDir()
	if err != nil {
		return nil, err
	}
	registry := skill.New(workspace, filepath.Join(userDir, "skills"))
	resolver := &startupResolver{}
	lifecycle := workspaceLifecycle(workspace, resolver, captureSkillBodies(registry), activateResolver(resolver, registry))
	options := agent.Options{IterationCap: cfg.IterationCap, ToolCallCap: cfg.ToolCallCap}
	a, err := agent.StartResumed(ctx, id, lifecycle, tool.New(workspace, resolver), policy.ForWorkspace(workspace), options)
	if err != nil {
		return nil, err
	}
	view := a.CurrentSession()
	return &startupRuntime{agent: a, workspace: workspace, model: view.Model, quant: view.Quant, window: view.Wq, resolver: resolver}, nil
}

func workspaceLifecycle(workspace string, resolver *startupResolver, bodies func() ([]agent.SkillBody, error), activate func(agent.SessionHandle)) agent.Lifecycle {
	return agent.Lifecycle{
		Store:       workspaceSessionStore{workspace: workspace},
		SkillBodies: bodies,
		Activate:    activate,
		Build: func(ctx context.Context) (agent.LifecycleBuild, error) {
			fresh, _, err := prepareRuntime(ctx, workspace, resolver, io.Discard)
			return fresh, err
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
	}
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

func prepareRuntime(ctx context.Context, workspace string, resolver *startupResolver, diagnostics io.Writer) (agent.LifecycleBuild, *tool.Runner, error) {
	cfg, err := config.Load()
	if err != nil {
		return agent.LifecycleBuild{}, nil, err
	}
	client := server.New(cfg.ServerURL)
	propsCtx, cancel := context.WithTimeout(ctx, propsTimeout)
	props, err := client.Props(propsCtx)
	cancel()
	if err != nil {
		return agent.LifecycleBuild{}, nil, fmt.Errorf("connect to llama-server at %s: %w", cfg.ServerURL, err)
	}
	if props.Window < config.MinimumWindow {
		return agent.LifecycleBuild{}, nil, fmt.Errorf("per-slot context window %d is below the required %d; increase --ctx-size or use fewer slots", props.Window, config.MinimumWindow)
	}
	window, reasoningBudget, err := startupWindow(cfg, props.Window)
	if err != nil {
		return agent.LifecycleBuild{}, nil, err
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
	// Normalize schema values so startup and replay fingerprint the same JSON.
	schemaData, err := json.Marshal(req.Tools)
	if err != nil {
		return agent.LifecycleBuild{}, nil, fmt.Errorf("encode tool schemas: %w", err)
	}
	if err = json.Unmarshal(schemaData, &req.Tools); err != nil {
		return agent.LifecycleBuild{}, nil, fmt.Errorf("normalize tool schemas: %w", err)
	}
	head, err := buildHead(ctx, client, workspace, req, diagnostics)
	if err != nil {
		return agent.LifecycleBuild{}, nil, err
	}
	headLimit := config.HeadCap(window)
	if head.tokens.total > headLimit {
		return agent.LifecycleBuild{}, nil, fmt.Errorf("session head exceeds its token cap (%s)", head.tokens.report(headLimit))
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
		return agent.LifecycleBuild{}, nil, fmt.Errorf("startup probe: %w", err)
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
		Activate:    activateResolver(resolver, head.skills)}, runner, nil
}

func activateResolver(resolver *startupResolver, registry *skill.Registry) func(agent.SessionHandle) {
	return func(handle agent.SessionHandle) {
		if wrapped, ok := handle.(*workspaceLog); ok {
			resolver.Set(wrapped.Session, registry)
		}
	}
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
