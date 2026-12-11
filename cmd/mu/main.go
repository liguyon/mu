// mu harness
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/ui"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	workspace, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("locate workspace: %w", err)
	}
	a, footer, skills, err := start(context.Background(), workspace)
	if err != nil {
		return err
	}
	return ui.Run(a, footer, skills)
}

func start(ctx context.Context, workspace string) (*agent.Agent, ui.FooterInfo, ui.SkillSource, error) {
	return startWithDiagnostics(ctx, workspace, os.Stderr)
}

func startWithDiagnostics(ctx context.Context, workspace string, diagnostics io.Writer) (*agent.Agent, ui.FooterInfo, ui.SkillSource, error) {
	rt, err := startRuntime(ctx, workspace, diagnostics)
	if err != nil {
		return nil, ui.FooterInfo{}, nil, err
	}
	return rt.agent, ui.FooterInfo{
		Workspace: rt.workspace, Model: rt.model, Quant: rt.quant, Wq: rt.window,
		PromptCap: ctxmgr.NewBudget(rt.window).PromptCap, FoldTrigger: config.FoldTrigger(rt.window),
	}, rt.resolver, nil
}
