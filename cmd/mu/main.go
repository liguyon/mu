// mu harness
package main

import (
	"bytes"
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
	"github.com/liguyon/mu/internal/server"
	"github.com/liguyon/mu/internal/tool"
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

	if err := run(os.Args[1:]); err != nil {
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

func run(args []string) error {
	ctx := context.Background()
	target, workspace, selection, err := discoverInteractive(ctx, args)
	if err != nil {
		return err
	}
	var active *startupRuntime
	uiErr := ui.RunStartup(ctx, workspace, target.id, target.startup(workspace, selection, func(rt *startupRuntime) {
		active = rt
	}))
	if active == nil {
		return uiErr
	}
	signal.Ignore(syscall.SIGPIPE)
	view, estimate := active.agent.FinalSession()
	return reportSessionExit(os.Stderr, view, estimate, uiErr)
}

type interactiveTarget struct {
	router  *server.Client
	id      string
	catalog []server.CatalogModel
	cfg     config.Config
}

func discoverInteractive(ctx context.Context, args []string) (interactiveTarget, string, tool.Selection, error) {
	selection, err := interactiveSelection(args)
	if err != nil {
		return interactiveTarget{}, "", tool.Selection{}, err
	}
	workspace, err := os.Getwd()
	if err != nil {
		return interactiveTarget{}, "", tool.Selection{}, fmt.Errorf("locate workspace: %w", err)
	}
	cfg, router, catalog, err := discoverStartupCatalog(ctx)
	if err != nil {
		return interactiveTarget{}, "", tool.Selection{}, err
	}
	id, err := selectStartupModel(catalog, cfg.Model)
	if err != nil && !errors.Is(err, errModelSelectionNeeded) {
		return interactiveTarget{}, "", tool.Selection{}, err
	}
	target := interactiveTarget{id: id, cfg: cfg, router: router, catalog: catalog}
	return target, workspace, selection.CatalogOrder(), nil
}

func (t interactiveTarget) startup(workspace string, selection tool.Selection, activated func(*startupRuntime)) ui.Startup {
	return ui.Startup{
		Models: uiModels(t.catalog),
		Catalog: func(ctx context.Context) ([]ui.ModelEntry, error) {
			models, err := t.router.ModelCatalog(ctx)
			return uiModels(models), err
		},
		WaitReady: func(ctx context.Context, id string) error {
			return bindStartupTarget(t.cfg, t.router, id).client.WaitReady(ctx)
		},
		Check: func(ctx context.Context, id string) (ui.PreparedStartup, error) {
			return prepareInteractive(ctx, bindStartupTarget(t.cfg, t.router, id), workspace, selection, activated)
		},
	}
}

func uiModels(catalog []server.CatalogModel) []ui.ModelEntry {
	models := make([]ui.ModelEntry, len(catalog))
	for i, entry := range catalog {
		models[i] = ui.ModelEntry{ID: entry.ID, Status: entry.Status}
	}
	return models
}

func prepareInteractive(ctx context.Context, target startupTarget, workspace string, selection tool.Selection, activated func(*startupRuntime)) (ui.PreparedStartup, error) {
	var diagnostics bytes.Buffer
	resolver := &startupResolver{}
	build, err := target.check(ctx, workspace, resolver, &diagnostics, nil, selection)
	prepared := ui.PreparedStartup{Diagnostics: diagnostics.String()}
	if err != nil {
		return prepared, err
	}
	prepared.Activate = func(ctx context.Context) (ui.Agent, ui.FooterInfo, ui.SkillSource, error) {
		rt, err := activateRuntime(ctx, workspace, resolver, build)
		if err != nil {
			return nil, ui.FooterInfo{}, nil, err
		}
		activated(rt)
		return rt.agent, runtimeFooter(rt), rt.resolver, nil
	}
	return prepared, nil
}

func interactiveSelection(args []string) (tool.Selection, error) {
	if len(args) == 0 {
		return tool.AllSelection(), nil
	}
	if args[0] != "--tools" {
		return tool.Selection{}, fmt.Errorf("unexpected argument %q", args[0])
	}
	selection, err := parseToolsOption(args)
	if err != nil {
		return tool.Selection{}, err
	}
	if len(args) > 2 {
		return tool.Selection{}, fmt.Errorf("unexpected argument %q after --tools LIST", args[2])
	}
	return selection, nil
}

func parseToolsOption(args []string) (tool.Selection, error) {
	if len(args) < 2 {
		return tool.Selection{}, errors.New("--tools requires a tool list")
	}
	selection, err := tool.ParseSelection(args[1])
	if err != nil {
		return tool.Selection{}, fmt.Errorf("--tools: %w", err)
	}
	return selection, nil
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
	return startWithSelection(ctx, workspace, diagnostics, tool.AllSelection())
}

func startWithSelection(ctx context.Context, workspace string, diagnostics io.Writer, selection tool.Selection) (*agent.Agent, ui.FooterInfo, ui.SkillSource, error) {
	rt, err := startRuntimeWithSelection(ctx, workspace, diagnostics, selection)
	if err != nil {
		return nil, ui.FooterInfo{}, nil, err
	}
	return rt.agent, runtimeFooter(rt), rt.resolver, nil
}

func runtimeFooter(rt *startupRuntime) ui.FooterInfo {
	view := rt.agent.CurrentSession()
	return ui.FooterInfo{
		Workspace: rt.workspace, Model: view.Model, ModelID: view.ModelID, Quant: view.Quant, Wq: view.Wq,
		ToolNames: view.ToolNames, PromptCap: view.PromptCap,
	}
}
