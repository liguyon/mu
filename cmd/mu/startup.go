package main

import (
	"context"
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

	window := config.Wq(props.Window, cfg.Ceiling, 0)
	budget := ctxmgr.NewBudget(window)
	params := core.Params{ChatTemplateKwargs: map[string]any{"enable_thinking": false}}
	resolver := &startupResolver{}
	runner := tool.New(workspace, resolver)
	req := core.Request{Params: params, Tools: runner.Schemas(), MaxTokens: budget.Reserve}
	head, err := buildHead(ctx, client, workspace, req, diagnostics)
	if err != nil {
		return nil, ui.FooterInfo{}, err
	}
	headLimit := config.HeadCap(window)
	report := head.tokens.report(headLimit)
	if head.tokens.total > headLimit {
		return nil, ui.FooterInfo{}, fmt.Errorf("session head exceeds its token cap (%s)", report)
	}
	if _, reportErr := fmt.Fprintf(diagnostics, "Session head (%s)\n", report); reportErr != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("report session head budget: %w", reportErr)
	}

	log, err := session.Create(workspace)
	if err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("create session: %w", err)
	}
	if err := log.Append(&core.SessionStart{
		Head:           head.system,
		ToolSchemaHash: head.schemaHash,
		StartedAt:      time.Now().UTC(),
		Model:          props.Model,
		W:              props.Window,
		Ceiling:        cfg.Ceiling,
		Wq:             window,
	}); err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("record session start: %w", err)
	}
	*resolver = startupResolver{Session: log, Registry: head.skills}
	return agent.New(client, log, runner, policy.ForWorkspace(workspace), agent.Options{
		Params:       params,
		Budget:       budget,
		IterationCap: cfg.IterationCap,
		ToolCallCap:  cfg.ToolCallCap,
	}), ui.FooterInfo{
		Workspace: workspace, Model: props.Model, Quant: props.Quant, Wq: window,
		PromptCap: budget.PromptCap, FoldTrigger: config.FoldTrigger(window),
	}, nil
}
