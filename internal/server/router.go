package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const discoveryTimeout = 5 * time.Second

const (
	readinessTimeout      = 5 * time.Minute
	routerRequestTimeout  = 5 * time.Second
	readinessPollInterval = 250 * time.Millisecond
	modelLoading          = "loading"
	modelUnloaded         = "unloaded"
)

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
	return ModelCatalog(ctx, baseURL)
}

// ModelCatalog fetches the router's current catalog without forcing a refresh.
func ModelCatalog(ctx context.Context, baseURL string) ([]CatalogModel, error) {
	baseURL = strings.TrimRight(baseURL, "/")
	models, err := readCatalog(ctx, baseURL)
	if err != nil {
		return nil, fmt.Errorf("read model catalog at %s: %w", baseURL, err)
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("llama-server router at %s has an empty model catalog", baseURL)
	}
	return models, nil
}

func readCatalog(ctx context.Context, baseURL string) ([]CatalogModel, error) {
	ctx, cancel := context.WithTimeout(ctx, routerRequestTimeout)
	defer cancel()
	var catalog struct {
		Data []struct {
			ID     string `json:"id"`
			Status struct {
				Value string `json:"value"`
			} `json:"status"`
		} `json:"data"`
	}
	if err := readJSON(ctx, baseURL, http.MethodGet, "/models", nil, &catalog); err != nil {
		return nil, err
	}
	models := make([]CatalogModel, 0, len(catalog.Data))
	for _, entry := range catalog.Data {
		if entry.ID != "" {
			models = append(models, CatalogModel{ID: entry.ID, Status: entry.Status.Value})
		}
	}
	return models, nil
}

// WaitReady explicitly loads the bound model if needed and waits for loaded status.
func (c *Client) WaitReady(ctx context.Context) error {
	_, err := c.waitReady(ctx)
	return err
}

// CheckTurn returns the current per-slot window and whether readiness observed
// an unloaded or loading instance. The observation is preserved on failure.
func (c *Client) CheckTurn(ctx context.Context) (window int, cold bool, err error) {
	cold, err = c.waitReady(ctx)
	if err != nil {
		return 0, cold, err
	}
	propsCtx, cancel := context.WithTimeout(ctx, routerRequestTimeout)
	defer cancel()
	props, err := c.props(propsCtx, url.Values{"model": {c.modelID}, "autoload": {"false"}})
	if err != nil {
		return 0, cold, fmt.Errorf("read properties for model %q: %w", c.modelID, err)
	}
	return props.Window, cold, nil
}

func (c *Client) waitReady(ctx context.Context) (cold bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, readinessTimeout)
	defer cancel()
	status, err := c.catalogStatus(ctx)
	if err != nil {
		return false, err
	}
	cold = status == modelUnloaded || status == modelLoading
	if status == modelUnloaded {
		status, err = c.requestLoad(ctx)
		if err != nil {
			return cold, err
		}
	}
	return cold, c.waitLoaded(ctx, status)
}

func (c *Client) catalogStatus(ctx context.Context) (string, error) {
	models, err := readCatalog(ctx, c.baseURL)
	if err != nil {
		return "", fmt.Errorf("check catalog for model %q: %w", c.modelID, err)
	}
	for _, entry := range models {
		if entry.ID == c.modelID {
			return entry.Status, nil
		}
	}
	return "", fmt.Errorf("check catalog: model ID %q is missing from the router catalog", c.modelID)
}

func (c *Client) requestLoad(ctx context.Context) (string, error) {
	loadCtx, cancel := context.WithTimeout(ctx, routerRequestTimeout)
	defer cancel()
	response, err := open(loadCtx, c.baseURL, http.MethodPost, "/models/load", map[string]string{"model": c.modelID})
	if err == nil {
		_ = response.Body.Close()
		return modelUnloaded, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", fmt.Errorf("request load for model %q: %w", c.modelID, ctxErr)
	}
	loadErr := fmt.Errorf("request load for model %q: %w", c.modelID, err)
	status, checkErr := c.catalogStatus(ctx)
	if checkErr == nil && (status == modelLoading || status == ModelLoaded) {
		return status, nil
	}
	return "", errors.Join(loadErr, checkErr)
}

func (c *Client) waitLoaded(ctx context.Context, status string) error {
	seenLoading := false
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("wait for model %q to load: %w", c.modelID, err)
		}
		switch status {
		case ModelLoaded:
			return nil
		case modelLoading:
			seenLoading = true
		case modelUnloaded:
			if seenLoading {
				return fmt.Errorf("wait for model %q to load: status returned to unloaded", c.modelID)
			}
		default:
			return fmt.Errorf("wait for model %q to load: unsupported status %q", c.modelID, status)
		}
		timer := time.NewTimer(readinessPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("wait for model %q to load: %w", c.modelID, ctx.Err())
		case <-timer.C:
		}
		var err error
		status, err = c.catalogStatus(ctx)
		if err != nil {
			return fmt.Errorf("wait for model %q to load: %w", c.modelID, err)
		}
	}
}
