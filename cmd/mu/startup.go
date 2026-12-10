package main

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

const (
	propsTimeout = 5 * time.Second
	codingPrompt = "You are a coding agent working in the user's workspace. Inspect the relevant files, follow workspace instructions, and use the available tools to make and verify requested changes. Report the outcome briefly."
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
	skills, err := scanSkills(workspace, diagnostics)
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
	head, err := buildHead(workspace)
	if err != nil {
		return nil, ui.FooterInfo{}, err
	}
	schemas, err := json.Marshal(tool.New(workspace, nil).Schemas(), json.Deterministic(true))
	if err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("encode tool schemas: %w", err)
	}

	log, err := session.Create(workspace)
	if err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("create session: %w", err)
	}
	if err := log.Append(&core.SessionStart{
		Head:           head,
		ToolSchemaHash: fmt.Sprintf("%x", sha256.Sum256(schemas)),
		StartedAt:      time.Now().UTC(),
		Model:          props.Model,
		W:              props.Window,
		Ceiling:        cfg.Ceiling,
		Wq:             window,
	}); err != nil {
		return nil, ui.FooterInfo{}, fmt.Errorf("record session start: %w", err)
	}
	resolver := startupResolver{Session: log, Registry: skills}
	return agent.New(client, log, tool.New(workspace, resolver), policy.ForWorkspace(workspace), agent.Options{
		Params:       core.Params{ChatTemplateKwargs: map[string]any{"enable_thinking": false}},
		Budget:       budget,
		IterationCap: cfg.IterationCap,
		ToolCallCap:  cfg.ToolCallCap,
	}), ui.FooterInfo{
		Workspace: workspace, Model: props.Model, Quant: props.Quant, Wq: window,
		PromptCap: budget.PromptCap, FoldTrigger: config.FoldTrigger(window),
	}, nil
}

func scanSkills(workspace string, diagnostics io.Writer) (*skill.Registry, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("locate user skills: %w", err)
	}
	registry := skill.New(workspace, filepath.Join(home, ".config", "harness", "skills"))
	_, collisions, scanErr := registry.Scan()
	for _, collision := range collisions {
		if _, err := fmt.Fprintln(diagnostics, collision); err != nil {
			return nil, errors.Join(scanErr, fmt.Errorf("report skill collision: %w", err))
		}
	}
	return registry, scanErr
}

func buildHead(workspace string) (string, error) {
	data, err := os.ReadFile(filepath.Join(workspace, "AGENTS.md"))
	if errors.Is(err, os.ErrNotExist) {
		return codingPrompt, nil
	}
	if err != nil {
		return "", fmt.Errorf("read workspace instructions: %w", err)
	}
	return codingPrompt + "\n\n# Workspace AGENTS.md\n\n" + string(data), nil
}
