package server_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/server"
)

const (
	propsPath    = "/props"
	modelID      = "org/model +?#&:Q4"
	renderPath   = "/apply-template"
	tokenizePath = "/tokenize"
	chatPath     = "/v1/chat/completions"
	jsonContent  = "application/json"
	eventStream  = "text/event-stream"
)

func TestPropsReplay(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+propsPath, replay(t, nil, jsonContent, fixture(t, "props.response.json")))
	props, err := testClient(t, mux).Props(t.Context())
	want := server.Props{Window: 32768, Alias: "Qwen4-35B-A3B-GGUF:UD-IQ4_XS", Quant: "IQ4_XS - 4.25 bpw",
		ChatTemplateCaps: server.ChatTemplateCaps{SupportsReasoningEffort: true,
			ReasoningEffortLevels: []string{"low", "high", "xhigh"}, ReasoningEffortRejected: []string{"minimal", "medium", "max"}}}
	if err != nil || !reflect.DeepEqual(props, want) {
		t.Fatalf("Props() = %+v, %v; want %+v", props, err, want)
	}
}

func TestStartupProbeRejectsMissingFinishReason(t *testing.T) {
	client := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := io.WriteString(w, "data: [DONE]\n\n"); err != nil {
			t.Errorf("write probe response: %v", err)
		}
	}))
	err := client.StartupProbe(context.Background(), core.Request{}, "")
	if err == nil || !strings.Contains(err.Error(), "finish reason") {
		t.Fatalf("StartupProbe() error = %v, want missing finish reason", err)
	}
}

func TestStartupRejectsSmallWindow(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+propsPath, replay(t, nil, jsonContent, fixturePropsWindow(t, "16383")))
	mux.HandleFunc("POST "+chatPath, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("startup probed chat with a window below the minimum")
		w.WriteHeader(http.StatusBadRequest)
	})

	_, err := testClient(t, mux).CheckStartup(t.Context(), config.MinimumWindow, toolRequest())
	for _, part := range []string{"16383", "--ctx-size"} {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Errorf("CheckStartup() error = %v; want %q", err, part)
		}
	}
}

func TestStartupProbe(t *testing.T) {
	for _, tc := range []struct {
		name        string
		wantError   string
		contentType string
		response    []byte
		status      int
	}{
		{name: "accepted", status: http.StatusOK, contentType: eventStream, response: fixture(t, "chat-length.response.sse")},
		{
			name: "rejected", status: http.StatusBadRequest, contentType: jsonContent, wantError: "tool schemas disabled",
			response: []byte(`{"error":{"message":"tool schemas disabled"}}`),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := toolRequest()
			req.MaxTokens = 1
			req.Params.Slot = 1
			probe := fixture(t, "chat-tool-call.request.json")
			probe = bytes.Replace(probe, []byte(`"max_tokens": 96`), []byte(`"max_tokens": 1`), 1)
			probe = bytes.Replace(probe, []byte(`"id_slot": 0`), []byte(`"id_slot": 1`), 1)

			mux := http.NewServeMux()
			mux.HandleFunc("GET "+propsPath, replay(t, nil, jsonContent, fixturePropsWindow(t, "16384")))
			var calls atomic.Int32
			probeHandler := replayStatus(t, withLiveMetrics(probe), tc.contentType, tc.status, tc.response)
			mux.HandleFunc("POST "+chatPath, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				probeHandler(w, r)
			})

			props, err := testClient(t, mux).CheckStartup(t.Context(), config.MinimumWindow, req)
			if got := calls.Load(); got != 1 {
				t.Errorf("startup sent %d probes; want one", got)
			}
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("CheckStartup() error = %v; want %q", err, tc.wantError)
				}
				return
			}
			if err != nil || props.Window != config.MinimumWindow {
				t.Fatalf("CheckStartup() = %+v, %v; want window %d", props, err, config.MinimumWindow)
			}
		})
	}
}

func fixturePropsWindow(t *testing.T, window string) []byte {
	t.Helper()
	props := fixture(t, "props.response.json")
	props = bytes.Replace(props, []byte(`"n_ctx": 32768`), []byte(`"n_ctx": `+window), 1)
	return bytes.Replace(props, []byte(`"total_slots": 1`), []byte(`"total_slots": 2`), 1)
}

func TestRenderAndStreamReplay(t *testing.T) {
	// The captures predate live metrics. Both endpoints still share the
	// original prompt fields, including a zero slot.
	body := fixture(t, "apply-template.request.json")
	renderBody := fixture(t, "apply-template.response.json")
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+renderPath, replay(t, body, jsonContent, renderBody))
	mux.HandleFunc("POST "+chatPath, replay(t, withLiveMetrics(body), eventStream, fixture(t, "chat-tool-call.response.sse")))
	client := testClient(t, mux)
	req := toolRequest()

	wantPrompt := fixturePrompt(t, renderBody)
	prompt, err := client.Render(t.Context(), req)
	if err != nil || prompt != wantPrompt {
		t.Fatalf("Render() = %q, %v; want %q", prompt, err, wantPrompt)
	}
	completion, err := client.Stream(t.Context(), req, func(core.Delta) {})
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := []core.ToolCall{{
		ID: "JFnUdFTG8vVXyVVyQkWvXNA7pQsbyLJT", Name: "lookup_color", Arguments: `{"object":"sky"}`,
	}}
	if completion.FinishReason != "tool_calls" || completion.Content != "" || !slices.Equal(completion.ToolCalls, wantCalls) {
		t.Errorf("tool completion = %+v; want tool_calls, empty prose, and %+v", completion, wantCalls)
	}
	checkMetrics(t, completion,
		core.Usage{PromptTokens: 185, CompletionTokens: 27, TotalTokens: 212},
		core.Timings{
			PrefillTokens: 185, PrefillMillis: 3132.362, PrefillPerSec: 59.060862058727565,
			GeneratedTokens: 27, GenerationMillis: 2425.597, GenerationPerSec: 10.719010618829095,
		})
}

func TestRenderAndStreamSendStableJSON(t *testing.T) {
	bodies := make(chan []byte, 1)
	capture := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read %s request: %v", r.URL.Path, err)
			}
			bodies <- body
			next(w, r)
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST "+renderPath, capture(replay(t, nil, jsonContent, fixture(t, "apply-template.response.json"))))
	mux.HandleFunc("POST "+chatPath, capture(replay(t, nil, eventStream, fixture(t, "chat-tool-call.response.sse"))))
	client := testClient(t, mux)
	req := toolRequest()

	if _, err := client.Render(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	wantRender := <-bodies
	wantChat := withLiveMetrics(wantRender)

	// The chat template renders tool schema fields in their wire order.
	for range 12 {
		if _, err := client.Render(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if got := <-bodies; !bytes.Equal(got, wantRender) {
			t.Fatalf("Render sent different JSON for the same request:\nfirst: %s\nagain: %s", wantRender, got)
		}
		if _, err := client.Stream(t.Context(), req, nil); err != nil {
			t.Fatal(err)
		}
		if got := <-bodies; !bytes.Equal(got, wantChat) {
			t.Fatalf("Stream changed the shared prompt fields or live options:\nwant: %s\ngot: %s", wantChat, got)
		}
	}
}

func TestCounterReplay(t *testing.T) {
	renderBody := fixture(t, "apply-template.response.json")
	tokenizeBody := fixture(t, "tokenize.request.json")
	tokenizeResponse := fixture(t, "tokenize.response.json")
	var tokens struct {
		Tokens []struct {
			Piece string `json:"piece"`
			ID    int    `json:"id"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(tokenizeResponse, &tokens); err != nil {
		t.Fatal(err)
	}
	wantPieces := make([]core.Piece, 0, len(tokens.Tokens))
	for _, token := range tokens.Tokens {
		wantPieces = append(wantPieces, core.Piece{ID: token.ID, Text: token.Piece})
	}

	t.Run("Count", func(t *testing.T) {
		mux := http.NewServeMux()
		rendered := make(chan struct{}, 1)
		render := replay(t, fixture(t, "apply-template.request.json"), jsonContent, renderBody)
		tokenize := replay(t, tokenizeBody, jsonContent, tokenizeResponse)
		mux.HandleFunc("POST "+renderPath, func(w http.ResponseWriter, r *http.Request) {
			select {
			case rendered <- struct{}{}:
			default:
				t.Error("Count rendered the request more than once")
			}
			render(w, r)
		})
		tokenized := make(chan struct{}, 1)
		mux.HandleFunc("POST "+tokenizePath, func(w http.ResponseWriter, r *http.Request) {
			if len(rendered) == 0 {
				t.Error("Count tokenized before rendering")
			}
			select {
			case tokenized <- struct{}{}:
			default:
				t.Error("Count tokenized the prompt more than once")
			}
			tokenize(w, r)
		})
		count, err := testClient(t, mux).Counter().Count(toolRequest())
		if err != nil || count != len(wantPieces) || len(tokenized) == 0 {
			t.Fatalf("Count() = %d, %v; want %d from /tokenize", count, err, len(wantPieces))
		}
	})

	t.Run("Tokenize and Pieces", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("POST "+tokenizePath, replay(t, tokenizeBody, jsonContent, tokenizeResponse))
		client := testClient(t, mux)
		prompt := fixturePrompt(t, renderBody)
		pieces, err := client.Tokenize(t.Context(), prompt)
		checkPieces(t, pieces, err, wantPieces)
		pieces, err = client.Counter().Pieces(prompt)
		checkPieces(t, pieces, err, wantPieces)
	})
}

func TestTokenizeBytePieces(t *testing.T) {
	const input = "hello 🦄"
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+tokenizePath, replay(t,
		[]byte(`{"model":"org/model +?#&:Q4","content":"hello 🦄","add_special":true,"parse_special":true,"with_pieces":true}`),
		jsonContent,
		[]byte(`{"tokens":[{"id":14556,"piece":"hello"},{"id":10838,"piece":[32,240,159]},{"id":99,"piece":[166]},{"id":226,"piece":[132]}]}`),
	))

	pieces, err := testClient(t, mux).Tokenize(t.Context(), input)
	checkPieces(t, pieces, err, []core.Piece{
		{ID: 14556, Text: "hello"},
		{ID: 10838, Text: " \xf0\x9f"},
		{ID: 99, Text: "\xa6"},
		{ID: 226, Text: "\x84"},
	})
}

func TestStreamReplay(t *testing.T) {
	for _, tc := range []struct {
		fixture, input, finish, content string
		usage                           core.Usage
		timings                         core.Timings
		maxTokens                       int
		thinking                        bool
	}{
		{
			fixture: "chat-length", input: "Write a long paragraph about the sky.",
			finish: "length", content: "The", maxTokens: 1,
			usage: core.Usage{PromptTokens: 31, CompletionTokens: 1, TotalTokens: 32},
			timings: core.Timings{
				PrefillTokens: 31, PrefillMillis: 1327.63, PrefillPerSec: 23.34987910788397,
				GeneratedTokens: 1, GenerationMillis: 0.001, GenerationPerSec: 0,
			},
		},
		{
			fixture: "chat-reasoning-budget", input: "What is 2 + 2?",
			finish: "stop", content: "2 + 2 = 4.", maxTokens: 48, thinking: true,
			usage: core.Usage{PromptTokens: 30, CompletionTokens: 14, TotalTokens: 44},
			timings: core.Timings{
				PrefillTokens: 30, PrefillMillis: 1315.508, PrefillPerSec: 22.804878419591518,
				GeneratedTokens: 14, GenerationMillis: 1803.713, GenerationPerSec: 7.207355050387728,
			},
		},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			req := newRequest(tc.input, tc.maxTokens, tc.thinking)
			if tc.thinking {
				req.Params.ReasoningBudget = new(1)
				req.Params.ReasoningBudgetMessage = "Answer now."
			}
			mux := http.NewServeMux()
			mux.HandleFunc("POST "+chatPath, replay(t, withLiveMetrics(fixture(t, tc.fixture+".request.json")),
				eventStream, fixture(t, tc.fixture+".response.sse")))
			var prose strings.Builder
			completion, err := testClient(t, mux).Stream(t.Context(), req, func(delta core.Delta) { prose.WriteString(delta.Content) })
			if err != nil {
				t.Fatal(err)
			}
			if completion.FinishReason != tc.finish || completion.Content != tc.content || len(completion.ToolCalls) != 0 {
				t.Errorf("completion = %+v; want %q, %q, and no tool calls", completion, tc.finish, tc.content)
			}
			if prose.String() != tc.content {
				t.Errorf("streamed prose = %q; want %q", prose.String(), tc.content)
			}
			checkMetrics(t, completion, tc.usage, tc.timings)
		})
	}
}

func TestStreamReasoningReplay(t *testing.T) {
	const sample = "chat-reasoning-budget"
	req := newRequest("What is 2 + 2?", 48, true)
	req.Params.ReasoningBudget = new(1)
	req.Params.ReasoningBudgetMessage = "Answer now."
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+chatPath, replay(t, withLiveMetrics(fixture(t, sample+".request.json")),
		eventStream, fixture(t, sample+".response.sse")))
	var prose strings.Builder
	var reasoning []string
	completion, err := testClient(t, mux).Stream(t.Context(), req, func(delta core.Delta) {
		prose.WriteString(delta.Content)
		if delta.Reasoning != "" {
			reasoning = append(reasoning, delta.Reasoning)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"The", "Answer", " now", "."}; !slices.Equal(reasoning, want) {
		t.Errorf("streamed reasoning = %q; want %q", reasoning, want)
	}
	if prose.String() != "2 + 2 = 4." || completion.Content != prose.String() {
		t.Errorf("streamed prose = %q, completion = %+v; want only the answer", prose.String(), completion)
	}
}

func TestTokenizeReasoningWithoutSpecialTokens(t *testing.T) {
	const input = "still thinking"
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+tokenizePath, replay(t,
		[]byte(`{"model":"org/model +?#&:Q4","content":"still thinking","add_special":false,"parse_special":false,"with_pieces":true}`),
		jsonContent, []byte(`{"tokens":[{"id":11,"piece":"still"},{"id":22,"piece":" thinking"}]}`)))
	pieces, err := testClient(t, mux).TokenizeReasoning(t.Context(), input)
	want := []core.Piece{{ID: 11, Text: "still"}, {ID: 22, Text: " thinking"}}
	if err != nil || !slices.Equal(pieces, want) {
		t.Errorf("TokenizeReasoning() = %+v, %v; want %+v", pieces, err, want)
	}
}

func TestStreamCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	const deadline = 2 * time.Second
	waiting := make(chan struct{})
	disconnected := make(chan struct{})
	release := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+chatPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", eventStream)
		_, err := io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"The\"},\"finish_reason\":null}]}\n\n")
		if err != nil {
			t.Errorf("write first delta: %v", err)
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("flush first delta: %v", err)
			return
		}
		close(waiting)
		select {
		case <-r.Context().Done():
			close(disconnected)
		case <-release:
		}
	})
	client := testClient(t, mux)
	defer close(release)

	result := make(chan error, 1)
	go func() {
		_, err := client.Stream(ctx, newRequest("Write about the sky.", 96, false), func(delta core.Delta) {
			if delta.Content == "The" {
				cancel()
			}
		})
		result <- err
	}()

	select {
	case <-waiting:
	case <-time.After(deadline):
		t.Fatal("server did not flush the first delta")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Stream() error = %v; want context.Canceled", err)
		}
	case <-time.After(deadline):
		t.Fatal("Stream did not return promptly after the first delta triggered cancellation")
	}
	select {
	case <-disconnected:
	case <-time.After(deadline):
		t.Fatal("server's request context was not canceled")
	}
}

func testClient(t *testing.T, handler http.Handler) *server.Client {
	t.Helper()
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveRouterDiscovery(w, r) {
			return
		}
		if r.URL.Path == propsPath && r.URL.Query().Get("model") != modelID {
			t.Errorf("properties query = %q, want model %q", r.URL.RawQuery, modelID)
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(httpServer.Close)
	catalog, err := server.DiscoverRouter(t.Context(), httpServer.URL)
	if err != nil {
		t.Fatal(err)
	}
	return server.New(httpServer.URL, catalog[0].ID)
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "llama-server", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func replay(t *testing.T, request []byte, contentType string, response []byte) http.HandlerFunc {
	t.Helper()
	return replayStatus(t, request, contentType, http.StatusOK, response)
}

func replayStatus(t *testing.T, request []byte, contentType string, status int, response []byte) http.HandlerFunc {
	t.Helper()
	var want map[string]any
	if request != nil {
		if err := json.Unmarshal(request, &want); err != nil {
			t.Fatalf("decode fixture request: %v", err)
		}
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if want != nil {
			var got map[string]any
			if err := json.UnmarshalRead(r.Body, &got); err != nil {
				t.Errorf("%s request JSON: %v", r.URL.Path, err)
			} else if !reflect.DeepEqual(got, want) {
				t.Errorf("%s request body = %#v; want %#v", r.URL.Path, got, want)
			}
		}
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		if _, err := w.Write(response); err != nil {
			t.Errorf("write fixture response for %s: %v", r.URL.Path, err)
		}
	}
}

func withLiveMetrics(body []byte) []byte {
	return append(bytes.Clone(bytes.TrimSuffix(bytes.TrimSpace(body), []byte("}"))),
		[]byte(`,"return_progress":true,"timings_per_token":true}`)...)
}

func fixturePrompt(t *testing.T, body []byte) string {
	t.Helper()
	var rendered struct {
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(body, &rendered); err != nil {
		t.Fatal(err)
	}
	return rendered.Prompt
}

func newRequest(input string, maxTokens int, thinking bool) core.Request {
	return core.Request{
		Messages: []core.Message{{Role: core.RoleUser, Content: input}},
		Tools:    []core.ToolSchema{},
		Params: core.Params{
			Temperature:        new(0.0),
			Seed:               new(uint32(42)),
			ChatTemplateKwargs: map[string]any{"enable_thinking": thinking},
			Slot:               0,
		},
		MaxTokens: maxTokens,
	}
}

func toolRequest() core.Request {
	const object = "object"
	req := newRequest("Call lookup_color with object set to sky. Do not answer in prose.", 96, false)
	req.Tools = []core.ToolSchema{{
		Name:        "lookup_color",
		Description: "Look up the color associated with a named object.",
		Parameters: map[string]any{
			"type":       object,
			"properties": map[string]any{object: map[string]any{"type": "string"}},
			"required":   []string{object},
		},
	}}
	return req
}

func checkMetrics(t *testing.T, got core.Completion, usage core.Usage, timings core.Timings) {
	t.Helper()
	if got.Usage != usage {
		t.Errorf("usage = %+v; want %+v", got.Usage, usage)
	}
	if got.Timings != timings {
		t.Errorf("timings = %+v; want %+v", got.Timings, timings)
	}
}

func checkPieces(t *testing.T, got []core.Piece, err error, want []core.Piece) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d token pieces; want %d", len(got), len(want))
	}
	for i, piece := range want {
		if got[i] != piece {
			t.Fatalf("piece %d = %+v; want %+v", i, got[i], piece)
		}
	}
}
