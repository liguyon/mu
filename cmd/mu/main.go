// mu harness
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/ui"
)

func main() {
	if help := commandHelp(os.Args[1:]); help != "" {
		// Report a broken stdout pipe through the write-error path.
		signal.Ignore(syscall.SIGPIPE)
		if _, err := io.WriteString(os.Stdout, help); err != nil {
			fmt.Fprintf(os.Stderr, "write help: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if len(os.Args) > 1 && os.Args[1] == "run" {
		os.Exit(runDelegatedCommand(os.Args[2:]))
	}

	if len(os.Args) > 1 && os.Args[1] == "generate-config" {
		signal.Ignore(syscall.SIGPIPE)
		if err := generateConfig(os.Args[2:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runDelegatedCommand(args []string) int {
	// Report a broken stdout pipe through the normal write-error path.
	signal.Ignore(syscall.SIGPIPE)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runDelegated(ctx, args, os.Stdin, os.Stdout, os.Stderr)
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
	uiErr := ui.Run(a, footer, skills)
	signal.Ignore(syscall.SIGPIPE)
	return reportSessionExit(os.Stderr, a.CurrentSession(), uiErr)
}

func reportSessionExit(stderr io.Writer, view agent.SessionView, uiErr error) error {
	metrics := "token metrics unavailable"
	if d := view.HeadDiagnostics; d != nil {
		metrics = formatHeadMetrics(d.Core, d.SchemaTokens, d.UserContent, d.Total, view.HeadCap)
	}
	if _, err := fmt.Fprintf(stderr, "Session ID: %s\nSession head (%s)\n", view.ID, metrics); err != nil {
		return errors.Join(uiErr, fmt.Errorf("report final session: %w", err))
	}
	return uiErr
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
