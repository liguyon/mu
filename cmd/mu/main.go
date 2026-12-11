// mu harness
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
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
	view, estimate := a.FinalSession()
	return reportSessionExit(os.Stderr, view, estimate, uiErr)
}

func reportSessionExit(stderr io.Writer, view agent.SessionView, estimate *agent.PrefillEstimate, uiErr error) error {
	folds := 0
	for _, event := range view.Events {
		if fold, ok := event.(*core.Fold); ok && fold != nil {
			folds++
		}
	}
	head := "unavailable"
	if d := view.HeadDiagnostics; d != nil {
		head = fmt.Sprintf("%s / %s tok · core %s · schemas %s · user %s · user allowance %s",
			groupCount(d.Total), groupCount(view.HeadCap), groupCount(d.Core), groupCount(d.SchemaTokens),
			groupCount(d.UserContent), groupCount(view.HeadCap-d.Core-d.SchemaTokens))
	}
	prompt := "unavailable"
	if estimate != nil {
		prompt = groupCount(estimate.Tokens) + " tok"
		if estimate.Seconds != nil {
			prompt += fmt.Sprintf(" · estimated re-prefill %.1fs", *estimate.Seconds)
		}
	}
	if _, err := fmt.Fprintf(stderr, "Session ID  · %s\nFolds       · %s\nHead        · %s\nExit prompt · %s\n",
		view.ID, groupCount(folds), head, prompt); err != nil {
		return errors.Join(uiErr, fmt.Errorf("report final session: %w", err))
	}
	return uiErr
}

func groupCount(count int) string {
	digits := strconv.Itoa(count)
	start := 0
	if count < 0 {
		start = 1
	}
	for i := len(digits) - 3; i > start; i -= 3 {
		digits = digits[:i] + "," + digits[i:]
	}
	return digits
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
