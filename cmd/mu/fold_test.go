package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
)

func TestFoldTerminal(t *testing.T) {
	f := startStats(t)
	f.submit("/fold extra")
	if view := f.m.View().Content; !strings.Contains(view, "usage: /fold") {
		t.Errorf("missing /fold usage: %s", view)
	}
	f.submit("/fold")
	view := f.m.View().Content
	if strings.Count(view, "already at or below target") != 1 || !strings.Contains(view, "prompt 66 tokens") {
		t.Errorf("missing single measured /fold result: %s", view)
	}
	if len(f.a.CurrentSession().Events) != 1 || len(f.turns) != 0 {
		t.Error("/fold appended history or sent a completion request")
	}
}

func TestManualFoldModeSurvivesStartupAndResume(t *testing.T) {
	const prompt = "Count this prompt above the ceiling."
	ceiling := config.P(config.MinimumWindow)
	turns := make(chan turnRequest, 2)
	router := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"default_generation_settings":{"n_ctx":16384}}`)
		case "/apply-template":
			renderHeadFixture(t, w, r, func(req headRequest) int {
				if req.Messages[len(req.Messages)-1].Content == prompt {
					return ceiling + 1
				}
				return statsRenderCount(req)
			})
		case "/tokenize":
			tokenizeStatsFixture(t, w, r)
		case "/v1/chat/completions":
			streamLifecycleFixture(t, w, r, turns)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(router.Close)
	setStartupConfig(t, router.URL, "fold_mode = \"manual\"\n")
	workspace := t.TempDir()
	fresh, _, _, err := activateTestInteractive(t.Context(), workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeFoldAgent(t, fresh) })
	checkManualCeiling(t, fresh, prompt, ceiling)
	id := fresh.CurrentSession().ID
	closeFoldAgent(t, fresh)
	resumed, err := startResumedRuntime(t.Context(), workspace, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeFoldAgent(t, resumed.agent) })
	checkManualCeiling(t, resumed.agent, prompt, ceiling)
	if len(turns) != 0 {
		t.Error("over-ceiling turns sent completion requests")
	}
}

func checkManualCeiling(t *testing.T, a *agent.Agent, prompt string, ceiling int) {
	t.Helper()
	if err := a.Submit(agent.Input{Text: prompt}); err != nil {
		t.Fatal(err)
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case event := <-a.Events():
			if done, ok := event.(agent.Done); ok {
				if done.Reason != agent.ContextFull {
					t.Fatalf("stop = %q, want %q", done.Reason, agent.ContextFull)
				}
				return
			}
			if trace, ok := event.(agent.Trace); ok && trace.Kind == "stop" {
				want := fmt.Sprintf("%d/%d tokens · run /fold", ceiling+1, ceiling)
				if !strings.Contains(trace.Text, want) {
					t.Errorf("stop trace = %q, want %q", trace.Text, want)
				}
			}
		case <-timeout.C:
			t.Fatal("turn did not stop")
		}
	}
}

func closeFoldAgent(t *testing.T, a *agent.Agent) {
	t.Helper()
	if err := a.Close(); err != nil {
		t.Error(err)
	}
}
