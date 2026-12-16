package agent_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/server"
)

const foldInput = "Review the results and compare with my initial request."

func TestAgentFoldsInPreflight(t *testing.T) {
	t.Parallel()
	trigger := config.FoldTrigger(config.MinimumWindow)
	for _, tc := range []struct {
		name      string
		stop      agent.StopReason
		groups    int
		original  int
		folded    int
		wantTurns int
		badFlags  bool
		recount   bool
	}{
		{name: "at trigger", groups: 1, original: trigger, folded: trigger, wantTurns: 1, stop: agent.ModelFinished},
		{name: "recount and continue masking", groups: 14, original: 11100, folded: 6500, wantTurns: 1, recount: true, stop: agent.ModelFinished},
		{name: "best effort and one warning", groups: 1, original: 13000, folded: 11500, wantTurns: 2, stop: agent.ModelFinished},
		{name: "ceiling still exceeded", groups: 1, original: 16000, folded: 15000, stop: agent.ContextFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			script := &foldHTTP{
				t: t,
				data: foldHTTPData{
					original: tc.original,
					folded:   tc.folded,
					recount:  tc.recount,
				},
			}
			httpServer := httptest.NewServer(http.HandlerFunc(script.serveHTTP))
			t.Cleanup(httpServer.Close)
			model := server.New(httpServer.URL, "fold-test")
			f := newFixture(t, model, 1)
			f.opts.InitialPrefillRate = 1000
			recordFoldHistory(t, f, tc.groups)
			f.log = reopenSession(t, f.log)
			f.agent = agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)

			var traces []agent.Trace
			for range max(1, tc.wantTurns) {
				submit(t, f.agent, agent.Input{Text: foldInput})
				traces = append(traces, collectFoldTurn(t, f.agent, tc.stop)...)
			}
			wire := script.snapshot()
			checkFoldHTTP(t, f, wire, tc.wantTurns)
			checkFoldLog(t, f, wire, tc.wantTurns, traces)
		})
	}
}

func recordFoldHistory(t *testing.T, f fixture, groups int) {
	t.Helper()
	appendEvent := func(event core.Event) {
		t.Helper()
		if err := f.log.Append(event); err != nil {
			t.Fatal(err)
		}
	}
	appendEvent(&core.User{Text: "Keep my first request."})
	for i := range groups {
		id := fmt.Sprintf("old-%d", i)
		call := core.ToolCall{ID: id, Name: "read", Arguments: fmt.Sprintf(`{"path":"old-%d.txt"}`, i)}
		text := fmt.Sprintf("1: ORIGINAL-RESULT-%d %s\n", i, strings.Repeat("r", 940))
		appendEvent(&core.Assistant{Content: strings.Repeat("p", 300), ToolCalls: []core.ToolCall{call}})
		appendEvent(&core.ToolResult{CallID: id, Text: text, Summary: "1 line · 966 tok"})
	}
	appendEvent(&core.Assistant{Content: strings.Repeat("x", 4500)})
	if groups == 1 {
		// The large prose-only group keeps the older result outside the tail.
		call := readCall("protected")
		appendEvent(&core.Assistant{Content: "Latest", ToolCalls: []core.ToolCall{call}})
		appendEvent(&core.ToolResult{CallID: call.ID, Text: "1: Protected result.\n", Summary: "1 line"})
	}
}

type foldWireMessage struct {
	Role       core.Role        `json:"role"`
	Content    string           `json:"content"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []map[string]any `json:"tool_calls,omitempty"`
}

type foldWireRequest struct {
	Template    map[string]any    `json:"chat_template_kwargs"`
	Messages    []foldWireMessage `json:"messages"`
	Tools       []map[string]any  `json:"tools"`
	MaxTokens   int               `json:"max_tokens"`
	Slot        int               `json:"id_slot"`
	CachePrompt bool              `json:"cache_prompt"`
}

type foldHTTPData struct {
	renders   []foldWireRequest
	streams   []foldWireRequest
	order     []string
	original  int
	folded    int
	lastCount int
	badFlags  bool
	recount   bool
}

type foldHTTP struct {
	t    *testing.T
	data foldHTTPData
	mu   sync.Mutex
}

func (s *foldHTTP) snapshot() foldHTTPData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data
}

func (s *foldHTTP) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.URL.Path {
	case "/models":
		s.writeJSON(w, map[string]any{"data": []any{
			map[string]any{"id": "fold-test", "status": map[string]string{"value": "loaded"}},
		}})
	case "/props":
		s.writeJSON(w, map[string]any{"default_generation_settings": map[string]int{"n_ctx": config.MinimumWindow}})
	case "/apply-template":
		var req foldWireRequest
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.data.renders = append(s.data.renders, req)
		s.data.order = append(s.data.order, "render")
		s.writeJSON(w, map[string]string{"prompt": s.render(req)})
	case "/tokenize":
		s.tokenize(w, r)
	case "/v1/chat/completions":
		var req foldWireRequest
		if err := json.UnmarshalRead(r.Body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.data.streams = append(s.data.streams, req)
		s.data.order = append(s.data.order, "stream")
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := fmt.Fprint(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"Checked.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"); err != nil {
			s.t.Error(err)
		}
	default:
		http.NotFound(w, r)
	}
}

func (s *foldHTTP) render(req foldWireRequest) string {
	masked := 0
	for _, msg := range req.Messages {
		if strings.HasPrefix(msg.ToolCallID, "old-") && !strings.Contains(msg.Content, "ORIGINAL-RESULT-") {
			masked++
		}
	}
	count := s.data.original
	changed := "o"
	if masked > 0 {
		changed = "f"
		count = s.data.folded
		if s.data.recount && masked < 8 {
			count = 9800
		}
	}
	return strings.Repeat("P", 1000) + strings.Repeat(changed, count-1000)
}

func (s *foldHTTP) tokenize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Content      string `json:"content"`
		AddSpecial   bool   `json:"add_special"`
		ParseSpecial bool   `json:"parse_special"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(req.Content, "PPPP") {
		s.data.order = append(s.data.order, "count")
		s.data.badFlags = s.data.badFlags || !req.AddSpecial || !req.ParseSpecial
		s.data.lastCount = len(req.Content)
	}
	tokens := make([]map[string]any, len(req.Content))
	for i := range len(req.Content) {
		tokens[i] = map[string]any{"id": int(req.Content[i]), "piece": req.Content[i : i+1]}
	}
	s.writeJSON(w, map[string]any{"tokens": tokens})
}

func (s *foldHTTP) writeJSON(w http.ResponseWriter, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if _, err := w.Write(data); err != nil {
		s.t.Error(err)
	}
}

func checkFoldHTTP(t *testing.T, f fixture, wire foldHTTPData, wantStreams int) {
	t.Helper()
	if wire.badFlags || wire.lastCount != wire.folded {
		t.Errorf("final wire count = %d, want %d with request tokenization flags", wire.lastCount, wire.folded)
	}
	if len(wire.streams) != wantStreams {
		t.Errorf("sent %d generation requests, want %d", len(wire.streams), wantStreams)
	}
	if wire.recount && len(wire.renders) < 3 {
		t.Errorf("rendered %d requests, want the original, an over-target recount, and a final recount", len(wire.renders))
	}
	assertStreamFollowsCount(t, wire)
	for _, req := range wire.streams {
		if req.Slot != 2 || req.MaxTokens != f.opts.Budget.Reserve || !req.CachePrompt || len(req.Tools) == 0 {
			t.Error("generation lost request defaults during fold")
		}
		if req.Messages[len(req.Messages)-1].Content != foldInput {
			t.Error("generation lost the current user request")
		}
	}
}

func assertStreamFollowsCount(t *testing.T, wire foldHTTPData) {
	t.Helper()
	renderIndex, streamIndex := -1, 0
	for i, action := range wire.order {
		if action == "render" {
			renderIndex++
		}
		if action == "stream" {
			if i == 0 || wire.order[i-1] != "count" || renderIndex < 0 ||
				!reflect.DeepEqual(wire.renders[renderIndex], wire.streams[streamIndex]) {
				t.Errorf("generation %d did not use the most recent counted request", streamIndex+1)
			}
			streamIndex++
		}
	}
}

func collectFoldTurn(t *testing.T, a *agent.Agent, stop agent.StopReason) []agent.Trace {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var traces []agent.Trace
	var generated bool
	for {
		switch event := nextEvent(ctx, t, a).(type) {
		case agent.Trace:
			if event.Kind == "fold" {
				if generated {
					t.Error("fold trace arrived after generation")
				}
				traces = append(traces, event)
			}
		case agent.TextDelta:
			generated = true
		case agent.Done:
			if event.Reason != stop {
				t.Errorf("turn stopped with %q, want %q", event.Reason, stop)
			}
			return traces
		}
	}
}

func checkFoldLog(t *testing.T, f fixture, wire foldHTTPData, wantStreams int, traces []agent.Trace) {
	t.Helper()
	log := reopenSession(t, f.log)
	folds, warnings := 0, 0
	for _, event := range log.Events() {
		switch rec := event.(type) {
		case *core.Fold:
			folds++
			if len(rec.Masks) == 0 {
				t.Error("empty fold record")
			}
		case *core.Trace:
			if rec.Kind == "warn" {
				warnings++
				checkFoldTraceNumber(t, rec.Text, f.opts.Budget.PromptCap-wire.folded)
			}
		case *core.RequestMetrics:
			if rec.PreflightTokens != wire.folded {
				t.Errorf("logged preflight count = %d, want recount %d", rec.PreflightTokens, wire.folded)
			}
		}
	}
	if wire.original == wire.folded {
		if folds != 0 || len(traces) != 0 || warnings != 0 || len(wire.renders) != 1 {
			t.Errorf("at the trigger got %d folds, %d fold traces, %d warnings and %d renders, want only one render",
				folds, len(traces), warnings, len(wire.renders))
		}
		return
	}
	if folds == 0 || len(traces) == 0 {
		t.Errorf("logged %d folds and received %d fold traces, want both", folds, len(traces))
	}
	checkReplayedTraces(t, log, "fold", traces)
	checkFoldSummary(t, f, wire, wantStreams, warnings, traces)
	checkOldestMaskReplayed(t, log.Events())
}

func checkOldestMaskReplayed(t *testing.T, events []core.Event) {
	t.Helper()
	for _, msg := range ctxmgr.Compile(events).Messages {
		if msg.ToolCallID == "old-0" && strings.Contains(msg.Content, "ORIGINAL-RESULT-") {
			t.Error("reopening the session did not retain the oldest result mask")
		}
	}
}

func checkFoldSummary(t *testing.T, f fixture, wire foldHTTPData, wantStreams, warnings int, traces []agent.Trace) {
	t.Helper()
	if want := wantStreams / 2; warnings != want {
		t.Errorf("logged %d warnings, want %d", warnings, want)
	}
	if wantStreams == 0 {
		events := f.log.Events()
		last, ok := events[len(events)-1].(*core.Trace)
		if !ok || !strings.Contains(last.Text, fmt.Sprintf("%d/%d tokens", wire.folded, f.opts.Budget.PromptCap)) {
			t.Errorf("ceiling stop does not report the final folded count: %#v", last)
		}
	}
	if len(traces) == 0 {
		return
	}
	initial, final := traces[0].Text, traces[len(traces)-1].Text
	checkFoldTraceNumber(t, initial, wire.original)
	checkFoldTraceNumber(t, final, wire.folded)
	_, costText, found := strings.Cut(final, "·")
	if !found || !strings.Contains(costText, "re-prefill") {
		t.Errorf("fold trace lacks cache cost: %q", final)
	}
	if !wire.recount {
		checkFoldTraceNumber(t, costText, wire.folded-1000)
		if !strings.Contains(costText, fmt.Sprintf("%.0fs", float64(wire.folded-1000)/1000)) &&
			!strings.Contains(costText, fmt.Sprintf("%.1fs", float64(wire.folded-1000)/1000)) {
			t.Errorf("fold trace lacks an estimated duration from the initial rate: %q", final)
		}
	}
}

func checkFoldTraceNumber(t *testing.T, text string, want int) {
	t.Helper()
	if !strings.Contains(text, strconv.Itoa(want)) &&
		!strings.Contains(text, strconv.FormatFloat(float64(want)/1000, 'f', -1, 64)+"k") &&
		!strings.Contains(text, fmt.Sprintf("%.1fk", float64(want)/1000)) {
		t.Errorf("trace %q does not report %d tokens", text, want)
	}
}
