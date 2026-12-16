package server_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/server"
)

const loadedCatalog = `{"data":[{"id":"` + modelID + `","status":{"value":"loaded"}}]}`

func serveRouterDiscovery(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.Method == http.MethodGet && r.URL.Path == propsPath && r.URL.RawQuery == "":
		_, _ = io.WriteString(w, `{"role":"router"}`)
	case r.Method == http.MethodGet && r.URL.Path == "/models" && r.URL.RawQuery == "":
		_, _ = io.WriteString(w, loadedCatalog)
	default:
		return false
	}
	return true
}

func TestDiscoverRouter(t *testing.T) {
	requests := make(chan string, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case requests <- r.RequestURI:
		default:
			t.Errorf("unexpected extra request %s", r.RequestURI)
		}
		if !serveRouterDiscovery(w, r) {
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	catalog, err := server.New(srv.URL, "").DiscoverRouter(t.Context())
	want := []server.CatalogModel{{ID: modelID, Status: server.ModelLoaded}}
	if err != nil || !reflect.DeepEqual(catalog, want) {
		t.Fatalf("DiscoverRouter() = %+v, %v; want %+v", catalog, err, want)
	}
	var paths []string
	for len(requests) > 0 {
		paths = append(paths, <-requests)
	}
	if !reflect.DeepEqual(paths, []string{"/props", "/models"}) {
		t.Errorf("discovery requests = %v; want unqualified /props and /models", paths)
	}
}

func TestDiscoverRouterFailures(t *testing.T) {
	for _, tc := range []struct {
		name, props, catalog, want string
	}{
		{name: "single model", props: `{"role":"model"}`, want: "router mode"},
		{name: "missing role", props: `{"model_alias":"model"}`, want: "router mode"},
		{name: "empty", props: `{"role":"router"}`, catalog: `{"data":[]}`, want: "empty model catalog"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.RequestURI {
				case "/props":
					_, _ = io.WriteString(w, tc.props)
				case "/models":
					if tc.catalog == "" {
						t.Error("catalog requested before router verification")
					}
					_, _ = io.WriteString(w, tc.catalog)
				default:
					t.Errorf("unexpected discovery request %s", r.RequestURI)
				}
			}))
			defer srv.Close()
			_, err := server.New(srv.URL, "").DiscoverRouter(t.Context())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("DiscoverRouter() error = %v; want %q", err, tc.want)
			}
		})
	}
}

func TestDiscoverUnreachableRouter(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, err := server.New(srv.URL, "").DiscoverRouter(t.Context())
	if err == nil || !strings.Contains(err.Error(), "connect to llama-server router at "+srv.URL) {
		t.Fatalf("DiscoverRouter() error = %v; want direct connection error", err)
	}
}

func TestDiscoverRouterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == propsPath {
			_, _ = io.WriteString(w, `{"role":"router"}`)
			return
		}
		cancel()
	}))
	defer srv.Close()
	_, err := server.New(srv.URL, "").DiscoverRouter(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DiscoverRouter() error = %v; want context.Canceled", err)
	}
}

func TestCheckTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, want string
		statuses   []string
		loadStatus int
	}{
		{name: "already loaded", statuses: []string{"loaded"}},
		{name: "already loading", statuses: []string{"loading", "loaded"}},
		{name: "explicit cold load", statuses: []string{"unloaded", "unloaded", "loading", "loaded"}, loadStatus: http.StatusAccepted},
		{name: "concurrent load", statuses: []string{"unloaded", "loading", "loaded"}, loadStatus: http.StatusConflict},
		{name: "concurrently loaded", statuses: []string{"unloaded", "loaded"}, loadStatus: http.StatusConflict},
		{name: "load refused", statuses: []string{"unloaded", "unloaded"}, loadStatus: http.StatusServiceUnavailable, want: "request load"},
		{name: "load stopped", statuses: []string{"unloaded", "loading", "unloaded"}, loadStatus: http.StatusAccepted, want: "returned to unloaded"},
		{name: "disappeared", statuses: []string{"loading", ""}, want: "missing from the router catalog"},
		{name: "unsupported status", statuses: []string{"unknown"}, want: "unsupported status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gets, posts, props atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == propsPath {
					props.Add(1)
					query := r.URL.Query()
					if r.Method != http.MethodGet || query.Get("model") != modelID || query.Get("autoload") != "false" ||
						int(gets.Load()) != len(tc.statuses) || tc.want != "" {
						t.Errorf("unexpected properties request %s %s", r.Method, r.RequestURI)
					}
					_, _ = io.WriteString(w, `{"default_generation_settings":{"n_ctx":32768}}`)
					return
				}
				if r.Method == http.MethodPost && r.RequestURI == "/models/load" {
					posts.Add(1)
					var body map[string]string
					if err := json.UnmarshalRead(r.Body, &body); err != nil || len(body) != 1 || body["model"] != modelID {
						t.Errorf("load payload = %v, %v; want canonical ID %q", body, err, modelID)
					}
					if tc.loadStatus == 0 {
						t.Error("unexpected load request")
						http.NotFound(w, r)
						return
					}
					w.WriteHeader(tc.loadStatus)
					return
				}
				poll := int(gets.Add(1)) - 1
				if r.Method != http.MethodGet || r.RequestURI != "/models" || poll >= len(tc.statuses) {
					t.Errorf("unexpected readiness request %s %s", r.Method, r.RequestURI)
					http.NotFound(w, r)
					return
				}
				const alias = `{"id":"alias","status":{"value":"loaded"}}`
				if status := tc.statuses[poll]; status != "" {
					fmt.Fprintf(w, `{"data":[%s,{"id":%q,"status":{"value":%q}}]}`, alias, modelID, status)
				} else {
					fmt.Fprintf(w, `{"data":[%s]}`, alias)
				}
			}))
			defer srv.Close()
			window, cold, err := server.New(srv.URL, modelID).CheckTurn(t.Context())
			if want := tc.statuses[0] == "loading" || tc.statuses[0] == "unloaded"; cold != want {
				t.Errorf("cold = %t, want %t", cold, want)
			}
			if tc.want == "" {
				if err != nil || window != 32768 || props.Load() != 1 {
					t.Fatalf("CheckTurn() window = %d, error = %v, properties requests = %d", window, err, props.Load())
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), modelID) {
				t.Fatalf("CheckTurn error = %v; want model ID and %q", err, tc.want)
			}
			if got := int(gets.Load()); got != len(tc.statuses) {
				t.Errorf("catalog requests = %d; want %d", got, len(tc.statuses))
			}
			if got := posts.Load(); (tc.loadStatus == 0 && got != 0) || (tc.loadStatus != 0 && got != 1) {
				t.Errorf("load requests = %d with load status %d", got, tc.loadStatus)
			}
		})
	}
}

func TestCheckTurnPropertiesFailure(t *testing.T) {
	t.Parallel()
	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/models" {
				_, _ = io.WriteString(w, loadedCatalog)
				return
			}
			if canceled {
				cancel()
				<-r.Context().Done()
				return
			}
			http.Error(w, "instance evicted", http.StatusServiceUnavailable)
		}))
		_, cold, err := server.New(srv.URL, modelID).CheckTurn(ctx)
		cancel()
		srv.Close()
		if cold || err == nil || !strings.Contains(err.Error(), modelID) || !strings.Contains(err.Error(), "read properties") {
			t.Fatalf("CheckTurn cold = %t, error = %v; want model and properties phase", cold, err)
		}
		if canceled && !errors.Is(err, context.Canceled) {
			t.Fatalf("CheckTurn error = %v; want context.Canceled", err)
		}
	}
}

func TestWaitReadyCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != "/models" {
			t.Errorf("unexpected request %s", r.RequestURI)
			http.NotFound(w, r)
			return
		}
		// Readiness must also cancel requests that are in flight.
		cancel()
		<-r.Context().Done()
	}))
	defer srv.Close()
	if err := server.New(srv.URL, modelID).WaitReady(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("WaitReady error = %v; want context.Canceled", err)
	}
}

func TestWaitReadyDeadline(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.RequestURI != "/models" {
			t.Errorf("unexpected request %s %s", r.Method, r.RequestURI)
		}
		_, _ = io.WriteString(w, strings.ReplaceAll(loadedCatalog, `"loaded"`, `"loading"`))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := server.New(srv.URL, modelID).WaitReady(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WaitReady error = %v; want context.DeadlineExceeded", err)
	}
}
