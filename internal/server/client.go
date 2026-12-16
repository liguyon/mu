// Package server provides an HTTP client for llama-server.
package server

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/liguyon/mu/internal/core"
)

// Client sends requests to a single model on a llama-server router.
type Client struct {
	http    *http.Client
	baseURL string
	modelID string
}

// New binds a client to the given router URL and canonical model ID.
func New(baseURL, modelID string) *Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
	}
	return NewWithTransport(baseURL, modelID, transport)
}

// NewWithTransport constructs a client using the supplied transport. A nil
// transport creates the same owned transport as New.
func NewWithTransport(baseURL, modelID string, transport http.RoundTripper) *Client {
	if transport == nil {
		return New(baseURL, modelID)
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		modelID: modelID,
		http:    &http.Client{Transport: transport},
	}
}

// WithModel binds the same router connection pool to a model.
func (c *Client) WithModel(modelID string) *Client {
	return &Client{baseURL: c.baseURL, modelID: modelID, http: c.http}
}

// Props describes the loaded model and its per-slot context window.
type Props struct {
	Alias            string
	Quant            string
	ChatTemplateCaps ChatTemplateCaps
	Window           int
}

// ChatTemplateCaps describes reasoning effort support reported by the template.
type ChatTemplateCaps struct {
	ReasoningEffortLevels   []string `json:"reasoning_effort_levels"`
	ReasoningEffortRejected []string `json:"reasoning_effort_rejected"`
	SupportsReasoningEffort bool     `json:"supports_reasoning_effort"`
}

// Props fetches the server's model and context settings.
func (c *Client) Props(ctx context.Context) (Props, error) {
	return c.props(ctx, url.Values{"model": {c.modelID}})
}

func (c *Client) props(ctx context.Context, query url.Values) (Props, error) {
	var result struct {
		Alias            string           `json:"model_alias"`
		Quant            string           `json:"model_ftype"`
		ChatTemplateCaps ChatTemplateCaps `json:"chat_template_caps"`
		Defaults         struct {
			Window int `json:"n_ctx"`
		} `json:"default_generation_settings"`
	}
	err := c.readJSON(ctx, http.MethodGet, "/props?"+query.Encode(), nil, &result)
	return Props{Alias: result.Alias, Quant: result.Quant, Window: result.Defaults.Window, ChatTemplateCaps: result.ChatTemplateCaps}, err
}

// Render returns the prompt produced by the server's chat template.
func (c *Client) Render(ctx context.Context, req core.Request) (string, error) {
	var result struct {
		Prompt string `json:"prompt"`
	}
	err := c.readJSON(ctx, http.MethodPost, "/apply-template", requestBody(c.modelID, req, false), &result)
	return result.Prompt, err
}

// StartupProbeTimings validates the bounded completion probe and returns its
// final timing sample when one was included in the stream.
func (c *Client) StartupProbeTimings(ctx context.Context, req core.Request, marker string) (core.Timings, error) {
	response, err := c.open(ctx, http.MethodPost, "/v1/chat/completions", requestBody(c.modelID, req, false))
	if err != nil {
		return core.Timings{}, err
	}
	defer closeBody(response.Body)
	completion, reasoning, err := readStreamWithReasoning(ctx, response.Body, nil, nil)
	if err != nil {
		return core.Timings{}, fmt.Errorf("chat stream failed with reasoning context %q: %w", reasoning, err)
	}
	if completion.FinishReason == "" {
		return core.Timings{}, fmt.Errorf("probe stream completed without a finish reason (reasoning context %q)", reasoning)
	}
	if marker != "" && !strings.Contains(reasoning, marker) {
		return core.Timings{}, fmt.Errorf("reasoning marker %q missing from probe reasoning %q", marker, reasoning)
	}
	if completion.TimingsProvisional {
		return core.Timings{}, nil
	}
	return completion.Timings, nil
}

// Tokenize returns the ordered token IDs and their pieces.
func (c *Client) Tokenize(ctx context.Context, text string) ([]core.Piece, error) {
	return c.tokenize(ctx, text, true, true)
}

func (c *Client) tokenize(ctx context.Context, text string, addSpecial, parseSpecial bool) ([]core.Piece, error) {
	var result struct {
		Tokens []struct {
			Piece tokenPiece `json:"piece"`
			ID    int        `json:"id"`
		} `json:"tokens"`
	}
	body := map[string]any{"model": c.modelID, "content": text, "add_special": addSpecial, "parse_special": parseSpecial, "with_pieces": true}
	if err := c.readJSON(ctx, http.MethodPost, "/tokenize", body, &result); err != nil {
		return nil, err
	}
	pieces := make([]core.Piece, 0, len(result.Tokens))
	for _, token := range result.Tokens {
		pieces = append(pieces, core.Piece{ID: token.ID, Text: string(token.Piece)})
	}
	return pieces, nil
}

// TokenizeReasoning returns the token pieces for a streamed reasoning prefix.
func (c *Client) TokenizeReasoning(ctx context.Context, text string) ([]core.Piece, error) {
	return c.tokenize(ctx, text, false, false)
}

// llama-server sends pieces that aren't valid UTF-8 on their own as byte arrays.
type tokenPiece string

func (p *tokenPiece) UnmarshalJSONFrom(dec *jsontext.Decoder) error {
	if dec.PeekKind() != jsontext.KindBeginArray {
		return json.UnmarshalDecode(dec, (*string)(p))
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	var piece strings.Builder
	for dec.PeekKind() != jsontext.KindEndArray {
		tok, err := dec.ReadToken()
		if err != nil {
			return err
		}
		if tok.Kind() != jsontext.KindNumber {
			return fmt.Errorf("token piece byte must be a number, got %v", tok.Kind())
		}
		value, err := strconv.ParseUint(tok.String(), 10, 8)
		if err != nil {
			return fmt.Errorf("invalid token piece byte: %w", err)
		}
		piece.WriteByte(byte(value))
	}
	if _, err := dec.ReadToken(); err != nil {
		return err
	}
	*p = tokenPiece(piece.String())
	return nil
}

func (c *Client) readJSON(ctx context.Context, method, path string, body any, dst any) error {
	response, err := c.open(ctx, method, path, body)
	if err != nil {
		return err
	}
	defer closeBody(response.Body)
	if err := json.UnmarshalRead(response.Body, dst); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func (c *Client) open(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var payload io.Reader
	if body != nil {
		// Chat templates can render tool schema keys in wire order.
		data, err := json.Marshal(body, json.Deterministic(true))
		if err != nil {
			return nil, fmt.Errorf("%s: encode request: %w", path, err)
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, payload)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		return response, nil
	}
	defer closeBody(response.Body)
	detail, err := io.ReadAll(io.LimitReader(response.Body, 8192))
	if err != nil {
		return nil, fmt.Errorf("%s: %s: %w", path, response.Status, err)
	}
	return nil, fmt.Errorf("%s: %s: %s", path, response.Status, strings.TrimSpace(string(detail)))
}

func closeBody(body io.Closer) {
	// Closing a read-only response has no result to propagate.
	_ = body.Close()
}
