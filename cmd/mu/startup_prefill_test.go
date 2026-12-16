package main

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"reflect"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
)

func TestStartupMakesFullPrefillEstimateAvailable(t *testing.T) {
	const finish = "data: " + `{"choices":[{"index":0,"finish_reason":"stop"}]}` + "\n\n"
	const timing = "data: " + `{"timings":{"prompt_n":20,"prompt_ms":2000,"prompt_per_second":10}}` + "\n\n"
	for _, tc := range []struct {
		wantSeconds *float64
		name        string
		probeChunks string
	}{
		{name: "final probe speed", probeChunks: finish + timing, wantSeconds: new(0.5)},
		{name: "provisional probe speed", probeChunks: timing + finish},
		{name: "absent probe speed", probeChunks: finish},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setStartupConfig(t, prefillStartupServer(t, tc.probeChunks))
			a, _, _, err := activateTestInteractive(t.Context(), t.TempDir(), io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			req := core.Request{Messages: []core.Message{{Role: core.RoleSystem, Content: "replayed head"}}}
			got, err := a.EstimatePrefill(t.Context(), nil, req)
			if err != nil {
				t.Fatalf("EstimatePrefill failed: %v", err)
			}
			if got.Tokens != 5 {
				t.Errorf("Estimated tokens = %d, want all 5 rendered prompt tokens", got.Tokens)
			}
			if !reflect.DeepEqual(got.Seconds, tc.wantSeconds) {
				t.Errorf("Estimated seconds = %v, want %v", durationValue(got.Seconds), durationValue(tc.wantSeconds))
			}
			checkStartupExitEstimate(t, a, tc.wantSeconds != nil)
		})
	}
}

func checkStartupExitEstimate(t *testing.T, a *agent.Agent, hasRate bool) {
	t.Helper()
	id := a.CurrentSession().ID
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	view, estimate := a.FinalSession()
	var wantExitSeconds *float64
	if hasRate {
		wantExitSeconds = new(0.1)
	}
	if view.ID != id || id == "" || estimate == nil || estimate.Tokens != 1 ||
		!reflect.DeepEqual(estimate.Seconds, wantExitSeconds) {
		t.Errorf("final view ID = %q, estimate = %+v, want ID %q and one token with duration %v",
			view.ID, estimate, id, durationValue(wantExitSeconds))
	}
}

func durationValue(seconds *float64) any {
	if seconds == nil {
		return nil
	}
	return *seconds
}

func prefillStartupServer(t *testing.T, probeChunks string) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /props", func(w http.ResponseWriter, _ *http.Request) {
		writeResponse(t, w, "application/json", `{"model_alias":"prefill-test","default_generation_settings":{"n_ctx":24576}}`)
	})
	mux.HandleFunc("POST /apply-template", func(w http.ResponseWriter, r *http.Request) {
		req, ok := readTurnRequest(w, r)
		if !ok {
			return
		}
		if len(req.Messages) == 1 && req.Messages[0].Content == "replayed head" {
			writeResponse(t, w, "application/json", `{"prompt":"rendered resumed prompt"}`)
			return
		}
		writeResponse(t, w, "application/json", `{"prompt":"startup"}`)
	})
	mux.HandleFunc("POST /tokenize", func(w http.ResponseWriter, r *http.Request) {
		prefillStartupTokens(t, w, r)
	})
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		req, ok := readTurnRequest(w, r)
		if !ok {
			return
		}
		if !isStartupProbe(req.Messages) {
			t.Error("prefill estimate sent a generation request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeResponse(t, w, "text/event-stream", probeChunks+"data: [DONE]\n\n")
	})
	server := newRouterFixture(t, mux)
	t.Cleanup(server.Close)
	return server.URL
}

func prefillStartupTokens(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var req struct {
		Content      string `json:"content"`
		AddSpecial   bool   `json:"add_special"`
		ParseSpecial bool   `json:"parse_special"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		t.Errorf("decode tokenize request: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if req.Content != "rendered resumed prompt" {
		writeResponse(t, w, "application/json", `{"tokens":[{"id":1,"piece":"startup"}]}`)
		return
	}
	if !req.AddSpecial || !req.ParseSpecial {
		t.Error("prefill estimate used different tokenization flags from request counting")
	}
	writeResponse(t, w, "application/json", `{"tokens":[{"id":1},{"id":2},{"id":3},{"id":4},{"id":5}]}`)
}
