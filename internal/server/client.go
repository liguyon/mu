// Package server provides an HTTP client for llama-server.
package server

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/liguyon/mu/internal/core"
)

// Client sends requests to a single model on a llama-server router.
type Client struct {
	baseURL string
	modelID string
}

// New binds a client to the given router URL and canonical model ID.
func New(baseURL, modelID string) *Client {
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), modelID: modelID}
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
	err := readJSON(ctx, c.baseURL, http.MethodGet, "/props?"+query.Encode(), nil, &result)
	return Props{Alias: result.Alias, Quant: result.Quant, Window: result.Defaults.Window, ChatTemplateCaps: result.ChatTemplateCaps}, err
}

// CheckStartup verifies the window and that the server accepts the supplied probe.
func (c *Client) CheckStartup(ctx context.Context, minWindow int, req core.Request) (Props, error) {
	props, err := c.Props(ctx)
	if err != nil {
		return Props{}, err
	}
	if props.Window < minWindow {
		return Props{}, fmt.Errorf("per-slot context window %d is below %d; increase --ctx-size or use fewer slots", props.Window, minWindow)
	}
	if _, err := c.Stream(ctx, req, nil); err != nil {
		return Props{}, fmt.Errorf("startup probe: %w", err)
	}
	return props, nil
}

// Render returns the prompt produced by the server's chat template.
func (c *Client) Render(ctx context.Context, req core.Request) (string, error) {
	var result struct {
		Prompt string `json:"prompt"`
	}
	err := readJSON(ctx, c.baseURL, http.MethodPost, "/apply-template", requestBody(c.modelID, req, false), &result)
	return result.Prompt, err
}

// StartupProbe sends a bounded completion probe and verifies an optional
// marker in the concatenated reasoning deltas. Reasoning stays transient.
func (c *Client) StartupProbe(ctx context.Context, req core.Request, marker string) error {
	_, err := c.StartupProbeTimings(ctx, req, marker)
	return err
}

// StartupProbeTimings validates the bounded completion probe and returns its
// final timing sample when one was included in the stream.
func (c *Client) StartupProbeTimings(ctx context.Context, req core.Request, marker string) (core.Timings, error) {
	response, err := open(ctx, c.baseURL, http.MethodPost, "/v1/chat/completions", requestBody(c.modelID, req, false))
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
	if err := readJSON(ctx, c.baseURL, http.MethodPost, "/tokenize", body, &result); err != nil {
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

func readJSON(ctx context.Context, baseURL, method, path string, body any, dst any) error {
	response, err := open(ctx, baseURL, method, path, body)
	if err != nil {
		return err
	}
	defer closeBody(response.Body)
	if err := json.UnmarshalRead(response.Body, dst); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func open(ctx context.Context, baseURL, method, path string, body any) (*http.Response, error) {
	var payload io.Reader
	if body != nil {
		// Chat templates can render tool schema keys in wire order.
		data, err := json.Marshal(body, json.Deterministic(true))
		if err != nil {
			return nil, fmt.Errorf("%s: encode request: %w", path, err)
		}
		payload = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, payload)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(req)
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

type counter struct {
	client *Client
}

// Counter adapts the client to the context manager's synchronous interface.
func (c *Client) Counter() interface {
	Count(core.Request) (int, error)
	Pieces(string) ([]core.Piece, error)
} {
	return counter{client: c}
}

func (c counter) Count(req core.Request) (int, error) {
	prompt, err := c.client.Render(context.Background(), req)
	if err != nil {
		return 0, err
	}
	pieces, err := c.Pieces(prompt)
	return len(pieces), err
}

func (c counter) Pieces(text string) ([]core.Piece, error) {
	return c.client.Tokenize(context.Background(), text)
}
