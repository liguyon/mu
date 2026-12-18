package agent

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/tool"
)

const admissionModelID = "org/model:Q4"
const admissionWindow = 16384

type admissionModel struct {
	check     func(context.Context) (int, bool, error)
	checks    int
	tokenized int
	streams   int
	fail      bool
}

func (m *admissionModel) CheckTurn(ctx context.Context) (int, bool, error) {
	m.checks++
	return m.check(ctx)
}

func (*admissionModel) Render(context.Context, core.Request) (string, error) {
	return "prompt", nil
}

func (m *admissionModel) Tokenize(context.Context, string) ([]core.Piece, error) {
	m.tokenized++
	return []core.Piece{{ID: 1, Text: "prompt"}}, nil
}

func (m *admissionModel) TokenizeReasoning(ctx context.Context, text string) ([]core.Piece, error) {
	return m.Tokenize(ctx, text)
}

func (m *admissionModel) Stream(_ context.Context, req core.Request, delta func(core.Delta)) (core.Completion, error) {
	m.streams++
	if req.Params.ReasoningBudget == nil || *req.Params.ReasoningBudget != 512 || req.Params.Slot != 7 {
		return core.Completion{}, errors.New("generation lost its recorded settings")
	}
	switch {
	case !m.fail:
		delta(core.Delta{Content: "answer"})
		return core.Completion{Content: "answer", FinishReason: "stop"}, nil
	case m.streams == 1:
		call := core.ToolCall{ID: "read-1", Name: "read", Arguments: `{"path":"note.txt"}`}
		return core.Completion{ToolCalls: []core.ToolCall{call}, FinishReason: "tool_calls"}, nil
	default:
		delta(core.Delta{Content: "partial response"})
		return core.Completion{}, errors.New("instance disappeared during generation")
	}
}

func newAdmissionAgent(t *testing.T, model *admissionModel) (*Agent, *session.Session) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte("example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	log, err := session.Create(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := tool.New(root, log)
	start := &core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: admissionModelID, W: 32768, Wq: admissionWindow}
	start.RequestSettings = &core.RequestSettings{Params: core.Params{ReasoningBudget: new(512), Slot: 7}, MaxTokens: 128}
	if err := log.Append(start); err != nil {
		t.Fatal(err)
	}
	a := New(model, log, runner, policy.PromptPolicy{}, Options{Budget: ctxmgr.NewBudget(admissionWindow), IterationCap: 4, InitialPrefillRate: 20})
	a.activeID = filepath.Base(log.Directory())
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	return a, log
}

func TestPreparedTurnReload(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		fail bool
	}{
		{name: "compatible reload"},
		{name: "generation failure", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := &admissionModel{fail: tc.fail, check: func(context.Context) (int, bool, error) {
				return admissionWindow + 512, true, nil
			}}
			a, log := newAdmissionAgent(t, model)
			a.lastCache = core.Timings{PrefillPerSec: 20}
			a.foldCounts["old artifact"] = 20
			start, err := a.PrepareTurn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if a.lastCache != (core.Timings{}) || len(a.foldCounts) != 0 || a.lastPrefillRate != 0 {
				t.Fatal("admission retained measurements from the evicted instance")
			}
			if err := start(Input{Text: "task"}); err != nil {
				t.Fatal(err)
			}
			want, streams, results := ModelFinished, 1, 0
			if tc.fail {
				want, streams, results = ServerError, 2, 1
			}
			waitAdmissionTurn(t, a, want)
			if err := start(Input{Text: "duplicate"}); err == nil {
				t.Fatal("prepared turn was accepted twice")
			}
			view := a.CurrentSession()
			var users, toolResults int
			for _, event := range view.Events {
				switch event.(type) {
				case *core.User:
					users++
				case *core.ToolResult:
					toolResults++
				}
			}
			if view.ID != filepath.Base(log.Directory()) || users != 1 || toolResults != results || model.streams != streams || model.checks != 1 {
				t.Fatalf("session = %q, users = %d, tool results = %d, generation requests = %d, readiness checks = %d",
					view.ID, users, toolResults, model.streams, model.checks)
			}
		})
	}
}

func waitAdmissionTurn(t *testing.T, a *Agent, want StopReason) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		select {
		case e := <-a.Events():
			if done, ok := e.(Done); ok {
				if done.Reason != want {
					t.Fatalf("turn stopped with %s, want %s", done.Reason, want)
				}
				return
			}
		case <-ctx.Done():
			t.Fatal("turn did not finish")
		}
	}
}

func TestAdmissionRejectsBeforeTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, diagnostic string
		phase            string
		window           int
	}{
		{name: "working window", window: admissionWindow - 1, diagnostic: "validate turn window for model"},
		{name: "reasoning reservation", window: admissionWindow, diagnostic: "and reasoning budget 512"},
		{name: "load refused", phase: "load", diagnostic: "request load"},
		{name: "cancel load", phase: "cancel check", diagnostic: "context canceled"},
		{name: "cancel before start", phase: "cancel start", diagnostic: "context canceled"},
		{name: "stale after lifecycle", phase: "lifecycle", diagnostic: "no longer current"},
		{name: "stale after preparation", phase: "prepare", diagnostic: "no longer current"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			model := &admissionModel{check: func(ctx context.Context) (int, bool, error) {
				switch tc.phase {
				case "load":
					return 0, true, errors.New("request load: refused")
				case "cancel check":
					cancel()
					return 0, true, ctx.Err()
				}
				if tc.window != 0 {
					return tc.window, true, nil
				}
				return admissionWindow + 512, false, nil
			}}
			a, log := newAdmissionAgent(t, model)
			path := filepath.Join(log.Directory(), "events.jsonl")
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			start, err := a.PrepareTurn(ctx)
			if err == nil {
				switch tc.phase {
				case "cancel start":
					cancel()
				case "lifecycle":
					if _, _, listErr := a.Sessions(t.Context()); listErr == nil {
						t.Fatal("expected unavailable session store")
					}
				case "prepare":
					if _, prepareErr := a.PrepareTurn(t.Context()); prepareErr != nil {
						t.Fatal(prepareErr)
					}
				}
				err = start(Input{Text: "must not be submitted"})
			}
			if err == nil || !strings.Contains(err.Error(), tc.diagnostic) {
				t.Fatalf("admission error = %v, want %q", err, tc.diagnostic)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			artifacts, err := os.ReadDir(filepath.Join(log.Directory(), "artifacts"))
			if err != nil || len(artifacts) != 0 || !bytes.Equal(before, after) || model.tokenized != 0 || model.streams != 0 {
				t.Fatalf("rejected admission changed the log or artifacts or invoked the model: artifacts = %v, error = %v", artifacts, err)
			}
		})
	}
}
