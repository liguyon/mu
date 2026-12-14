package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const discoveryTimeout = 5 * time.Second

// CatalogModel describes a model advertised by the router.
type CatalogModel struct {
	ID     string
	Status string
}

// ModelLoaded is the status of an instance ready to receive requests.
const ModelLoaded = "loaded"

// DiscoverRouter verifies router mode and fetches the current model catalog.
func DiscoverRouter(ctx context.Context, baseURL string) ([]CatalogModel, error) {
	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()
	baseURL = strings.TrimRight(baseURL, "/")
	var props struct {
		Role string `json:"role"`
	}
	if err := readJSON(ctx, baseURL, http.MethodGet, "/props", nil, &props); err != nil {
		return nil, fmt.Errorf("connect to llama-server router at %s: %w", baseURL, err)
	}
	if props.Role != "router" {
		return nil, fmt.Errorf("llama-server at %s must run in router mode (reported role %q)", baseURL, props.Role)
	}
	var catalog struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value string `json:"value"`
			} `json:"status"`
		} `json:"data"`
	}
	if err := readJSON(ctx, baseURL, http.MethodGet, "/models", nil, &catalog); err != nil {
		return nil, fmt.Errorf("read model catalog at %s: %w", baseURL, err)
	}
	models := make([]CatalogModel, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		if entry.ID != "" {
			models = append(models, CatalogModel{ID: entry.ID, Status: entry.Status.Value})
		}
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("llama-server router at %s has an empty model catalog", baseURL)
	}
	return models, nil
}
