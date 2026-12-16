package agent_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/server"
)

func TestManualModeGeneration(t *testing.T) {
	t.Parallel()
	window := config.MinimumWindow
	for _, count := range []int{config.FoldTrigger(window) + 1, config.P(window), config.P(window) + 1} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			t.Parallel()
			model := &scriptedModel{promptCount: count, steps: []modelStep{reply("Checked.")}}
			f := newFixture(t, model, 1)
			recordFoldHistory(t, f, 1)
			f.opts.FoldMode = config.FoldManual
			a := agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)
			submit(t, a, agent.Input{Text: foldInput})
			stop, streams := agent.ModelFinished, 1
			if count > config.P(window) {
				stop, streams = agent.ContextFull, 0
			}
			if traces := collectFoldTurn(t, a, stop); len(traces) != 0 || len(model.rendered) != 1 || len(model.streamed) != streams {
				t.Fatalf("got %d folds, %d renders, and %d completions", len(traces), len(model.rendered), len(model.streamed))
			}
			if streams == 0 {
				events := f.log.Events()
				last, ok := events[len(events)-1].(*core.Trace)
				detail := fmt.Sprintf("%d/%d tokens · run /fold", count, config.P(window))
				if !ok || !strings.Contains(last.Text, detail) {
					t.Errorf("missing manual context-full hint: %#v", last)
				}
			}
		})
	}
}

func TestIdleFold(t *testing.T) {
	t.Parallel()
	target := config.FoldTarget(config.MinimumWindow)
	for _, tc := range []struct {
		name, mode, noOp string
		before, after    int
		groups, folds    int
	}{
		{name: "auto", mode: config.FoldAuto, before: target + 500, after: target, groups: 1, folds: 1},
		{name: "manual", mode: config.FoldManual, before: target + 500, after: target, groups: 1, folds: 1},
		{name: "best effort", mode: config.FoldManual, before: target + 500, after: target + 100, groups: 1, folds: 1},
		{name: "at target", mode: config.FoldManual, before: target, after: target, groups: 1, noOp: "already at or below target"},
		{name: "no eligible masks", mode: config.FoldManual, before: target + 500, after: target + 500, noOp: "no eligible history can be folded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			script := &foldHTTP{t: t, data: foldHTTPData{original: tc.before, folded: tc.after}}
			httpServer := httptest.NewServer(http.HandlerFunc(script.serveHTTP))
			t.Cleanup(httpServer.Close)
			model := server.New(httpServer.URL, "fold-test")
			f := newFixture(t, model, 1)
			recordFoldHistory(t, f, tc.groups)
			f.opts.FoldMode = tc.mode
			a := agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)
			before := len(f.log.Events())
			report, err := a.Fold(t.Context())
			want := agent.FoldReport{Before: tc.before, After: tc.after, Target: target, Folds: tc.folds, NoOp: tc.noOp}
			if err != nil || report != want {
				t.Fatalf("Fold() = %+v, %v, want %+v", report, err, want)
			}
			if len(script.snapshot().streams) != 0 {
				t.Fatal("idle fold sent a completion request")
			}
			checkManualFoldRecords(t, f.log.Events()[before:], tc.folds)
			if tc.folds != 0 {
				f.log = reopenSession(t, f.log)
				f.opts.FoldMode = config.FoldAuto
				if tc.mode == config.FoldAuto {
					f.opts.FoldMode = config.FoldManual
				}
				a = agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)
				submit(t, a, agent.Input{Text: foldInput})
				collectFoldTurn(t, a, agent.ModelFinished)
				checkFoldHTTP(t, f, script.snapshot(), 1)
			}
		})
	}
}

func checkManualFoldRecords(t *testing.T, events []core.Event, folds int) {
	t.Helper()
	if len(events) != 2*folds {
		t.Fatalf("idle fold appended %d events, want %d", len(events), 2*folds)
	}
	for i := 0; i < len(events); i += 2 {
		fold, ok := events[i].(*core.Fold)
		if !ok || len(fold.Masks) == 0 {
			t.Errorf("invalid fold event: %#v", events[i])
		}
		trace, ok := events[i+1].(*core.Trace)
		if !ok || trace.Kind != "fold" || !strings.Contains(trace.Text, "re-prefill") {
			t.Errorf("invalid fold trace: %#v", events[i+1])
		}
	}
}

type foldFaultModel struct {
	*scriptedModel
	afterRecount func()
}

func (m *foldFaultModel) Tokenize(ctx context.Context, text string) ([]core.Piece, error) {
	pieces, err := m.scriptedModel.Tokenize(ctx, text)
	if text == renderedPrompt && len(m.rendered) == 2 {
		m.afterRecount()
	}
	return pieces, err
}

type foldFaultLog struct {
	agent.Log
	appendEvent func(core.Event) error
}

func (l foldFaultLog) Append(event core.Event) error {
	return l.appendEvent(event)
}

func TestIdleFoldFailures(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"cancel", "measurement", "persistence"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			failure := errors.New("fold failed")
			model := &foldFaultModel{scriptedModel: &scriptedModel{promptCount: config.FoldTarget(config.MinimumWindow) + 1}}
			f := newFixture(t, model, 1)
			recordFoldHistory(t, f, 1)
			log := foldFaultLog{Log: f.log, appendEvent: f.log.Append}
			want := failure
			model.afterRecount = func() {}
			switch name {
			case "cancel":
				model.afterRecount = cancel
				want = context.Canceled
			case "measurement":
				model.tokenErr = failure
			case "persistence":
				log.appendEvent = func(core.Event) error { return failure }
			}
			a := agent.New(model, log, f.tools, policy.PromptPolicy{}, f.opts)
			before := len(f.log.Events())
			report, err := a.Fold(ctx)
			if !errors.Is(err, want) || report != (agent.FoldReport{}) {
				t.Errorf("Fold() = %+v, %v, want zero report and %v", report, err, want)
			}
			if len(f.log.Events()) != before {
				t.Error("failed operation appended session records")
			}
		})
	}
}

func TestIdleFoldFinishesCommitAfterCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	script := &foldHTTP{t: t, data: foldHTTPData{original: 11100, folded: 6500, recount: true}}
	httpServer := httptest.NewServer(http.HandlerFunc(script.serveHTTP))
	t.Cleanup(httpServer.Close)
	model := server.New(httpServer.URL, "fold-test")
	f := newFixture(t, model, 1)
	recordFoldHistory(t, f, 14)
	log := foldFaultLog{Log: f.log, appendEvent: func(event core.Event) error {
		if _, ok := event.(*core.Fold); ok {
			cancel()
		}
		return f.log.Append(event)
	}}
	a := agent.New(model, log, f.tools, policy.PromptPolicy{}, f.opts)

	before := len(f.log.Events())
	report, err := a.Fold(ctx)
	if err != nil || report.Folds < 2 || report.After != 6500 {
		t.Fatalf("Fold() = %+v, %v, want the completed batch", report, err)
	}
	checkManualFoldRecords(t, f.log.Events()[before:], report.Folds)
}
