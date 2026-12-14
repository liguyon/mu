package server_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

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
	catalog, err := server.DiscoverRouter(t.Context(), srv.URL)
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
			_, err := server.DiscoverRouter(t.Context(), srv.URL)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("DiscoverRouter() error = %v; want %q", err, tc.want)
			}
		})
	}
}

func TestDiscoverUnreachableRouter(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, err := server.DiscoverRouter(t.Context(), srv.URL)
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
	_, err := server.DiscoverRouter(ctx, srv.URL)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("DiscoverRouter() error = %v; want context.Canceled", err)
	}
}
