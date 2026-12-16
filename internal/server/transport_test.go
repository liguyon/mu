package server_test

import (
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/server"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestInjectedTransport(t *testing.T) {
	var paths []string
	var catalogRequests int
	router := server.NewWithTransport("http://router.invalid/", "", roundTripFunc(func(req *http.Request) (*http.Response, error) {
		path := req.URL.Path
		paths = append(paths, path)
		_, hasDeadline := req.Context().Deadline()
		if want := path == propsPath || path == "/models" || path == "/models/load"; hasDeadline != want {
			t.Errorf("%s request deadline present = %t; want %t", path, hasDeadline, want)
		}
		if req.Body != nil {
			defer req.Body.Close()
		}
		var payload string
		switch path {
		case propsPath:
			if id := req.URL.Query().Get("model"); id != "" {
				if id != modelID {
					t.Errorf("properties model = %q; want %q", id, modelID)
				}
				payload = string(fixture(t, "props.response.json"))
			} else {
				payload = `{"role":"router"}`
			}
		case "/models":
			catalogRequests++
			status := "loaded"
			if catalogRequests == 2 {
				status = "unloaded"
			}
			payload = `{"data":[{"id":"` + modelID + `","status":{"value":"` + status + `"}}]}`
		case "/models/load":
			payload = "{}"
		case renderPath:
			payload = `{"prompt":"hello"}`
		case tokenizePath:
			payload = `{"tokens":[{"id":1,"piece":"hello"}]}`
		case chatPath:
			payload = string(fixture(t, "chat-length.response.sse"))
		default:
			t.Errorf("unexpected request %s", path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload))}, nil
	}))

	ctx := t.Context()
	catalog, err := router.DiscoverRouter(ctx)
	if err != nil || len(catalog) != 1 || catalog[0].ID != modelID {
		t.Fatalf("DiscoverRouter() = %+v, %v; want model %q", catalog, err, modelID)
	}
	model := router.WithModel(catalog[0].ID)
	window, cold, err := model.CheckTurn(ctx)
	if err != nil || !cold || window != 32768 {
		t.Fatalf("CheckTurn() = %d, %t, %v; want 32768, true, nil", window, cold, err)
	}
	req := core.Request{}
	prompt, err := model.Render(ctx, req)
	if err != nil || prompt != "hello" {
		t.Fatalf("Render() = %q, %v; want hello", prompt, err)
	}
	pieces, err := model.Tokenize(ctx, prompt)
	checkPieces(t, pieces, err, []core.Piece{{ID: 1, Text: prompt}})
	if _, err := model.StartupProbeTimings(ctx, req, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Stream(ctx, req, nil); err != nil {
		t.Fatal(err)
	}
	want := []string{propsPath, "/models", "/models", "/models/load", "/models", propsPath, renderPath, tokenizePath, chatPath, chatPath}
	if !slices.Equal(paths, want) {
		t.Errorf("transport paths = %v; want %v", paths, want)
	}
}
