package server_test

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/server"
)

func TestLiveLlamaServer(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ServerURL = "http://192.168.122.1:9931"
	connect, cancelConnect := context.WithTimeout(t.Context(), 3*time.Second)
	router := server.New(cfg.ServerURL, "")
	catalog, err := router.DiscoverRouter(connect)
	cancelConnect()
	var connErr *net.OpError
	if errors.As(err, &connErr) && connErr.Op == "dial" {
		t.Skipf("cannot connect to llama-server at %s: %v", cfg.ServerURL, err)
	}
	if err != nil {
		t.Fatalf("DiscoverRouter() at %s: %v", cfg.ServerURL, err)
	}
	index := slices.IndexFunc(catalog, func(model server.CatalogModel) bool {
		return model.Status == server.ModelLoaded
	})
	if index < 0 {
		t.Skip("router has no loaded model")
	}
	client := router.WithModel(catalog[index].ID)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	req := toolRequest()
	req.MaxTokens = 1
	props, err := client.Props(ctx)
	if err != nil || props.Window < config.MinimumWindow {
		t.Fatalf("Props() = %+v, %v; want window of at least %d", props, err, config.MinimumWindow)
	}
	_, err = client.StartupProbeTimings(ctx, req, "")
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := client.Render(ctx, req)
	if err != nil || prompt == "" {
		t.Fatalf("Render() = %q, %v; want a prompt", prompt, err)
	}
	pieces, err := client.Tokenize(ctx, prompt)
	if err != nil || len(pieces) == 0 {
		t.Fatalf("Tokenize() returned %d pieces, %v; want a nonempty result", len(pieces), err)
	}
	completion, err := client.Stream(ctx, req, func(core.Delta) {})
	if err != nil {
		t.Fatal(err)
	}
	if completion.FinishReason == "" || completion.Usage.PromptTokens <= 0 {
		t.Fatalf("Stream() = %+v; want a finish reason and prompt usage", completion)
	}
}
