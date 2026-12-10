package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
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
	*session.Session
	*skill.Registry
}

func start(ctx context.Context, workspace string) (*agent.Agent, ui.FooterInfo, error) {
	return startWithDiagnostics(ctx, workspace, os.Stderr)
}

func startWithDiagnostics(ctx context.Context, workspace string, diagnostics io.Writer) (*agent.Agent, ui.FooterInfo, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, ui.FooterInfo{}, err
	}
	client := server.New(cfg.ServerURL)
	propsCtx, cancel := context.WithTimeout(ctx, propsTimeout)
	props, err := client.Props(propsCtx)
	cancel()
	if err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("connect to llama-server at %s: %w", cfg.ServerURL, err)
	}
	if props.Window < config.MinimumWindow {
		return nil, ui.FooterInfo{}, fmt.Errorf("per-slot context window %d is below the required %d; increase --ctx-size or use fewer slots", props.Window, config.MinimumWindow)
	}

	window, reasoningBudget, err := startupWindow(cfg, props.Window)
	if err != nil {
		return nil, ui.FooterInfo{}, err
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
		return nil, ui.FooterInfo{}, fmt.Errorf("encode tool schemas: %w", err)
	}
	if err = json.Unmarshal(schemaData, &req.Tools); err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("normalize tool schemas: %w", err)
	}
	head, err := buildHead(ctx, client, workspace, req, diagnostics)
	if err != nil {
		return nil, ui.FooterInfo{}, err
	}
	headLimit := config.HeadCap(window)
	report := head.tokens.report(headLimit)
	if head.tokens.total > headLimit {
		return nil, ui.FooterInfo{}, fmt.Errorf("session head exceeds its token cap (%s)", report)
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
		return nil, ui.FooterInfo{}, fmt.Errorf("startup probe: %w", probeErr)
	}
	cancelProbe()
	if _, reportErr := fmt.Fprintf(diagnostics, "Session head (%s)\n", report); reportErr != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("report session head budget: %w", reportErr)
	}

	log, err := session.Create(workspace)
	if err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("create session: %w", err)
	}
	if err := log.Append(&core.SessionStart{
		Head:            head.system,
		ToolSchemaHash:  head.schemaHash,
		ToolSchemas:     req.Tools,
		RequestSettings: &core.RequestSettings{Params: params, MaxTokens: completionLimit},
		StartedAt:       time.Now().UTC(),
		Model:           props.Model,
		W:               props.Window,
		Ceiling:         cfg.Ceiling,
		Wq:              window,
	}); err != nil {
		return nil, ui.FooterInfo{}, errors.Join(fmt.Errorf("record session start: %w", err), log.Close())
	}
	*resolver = startupResolver{Session: log, Registry: head.skills}
	initialPrefillRate := probeTimings.PrefillPerSec
	return agent.New(client, log, runner, policy.ForWorkspace(workspace), agent.Options{
		Params:             params,
		Budget:             budget,
		MaxTokens:          completionLimit,
		IterationCap:       cfg.IterationCap,
		ToolCallCap:        cfg.ToolCallCap,
		InitialPrefillRate: initialPrefillRate,
	}), ui.FooterInfo{
		Workspace: workspace, Model: props.Model, Quant: props.Quant, Wq: window,
		PromptCap: budget.PromptCap, FoldTrigger: config.FoldTrigger(window),
	}, nil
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
