package server

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/liguyon/mu/internal/core"
)

type chunk struct {
	Usage *struct {
		Prompt     int `json:"prompt_tokens"`
		Completion int `json:"completion_tokens"`
		Total      int `json:"total_tokens"`
	} `json:"usage"`
	Timings *struct {
		Cached           int     `json:"cache_n"`
		Prefill          int     `json:"prompt_n"`
		PrefillMillis    float64 `json:"prompt_ms"`
		PrefillPerSec    float64 `json:"prompt_per_second"`
		Generated        int     `json:"predicted_n"`
		GenerationMillis float64 `json:"predicted_ms"`
		GenerationPerSec float64 `json:"predicted_per_second"`
	} `json:"timings"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Choices []struct {
		Finish string `json:"finish_reason"`
		Delta  struct {
			Content string `json:"content"`
			Calls   []struct {
				Function functionCall `json:"function"`
				ID       string       `json:"id"`
				Index    int          `json:"index"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

type streamResult struct {
	prose      strings.Builder
	calls      map[int]core.ToolCall
	completion core.Completion
}

func (s *streamResult) add(c chunk, onDelta func(core.Delta)) {
	for _, choice := range c.Choices {
		if choice.Finish != "" {
			s.completion.FinishReason = choice.Finish
		}
		if content := choice.Delta.Content; content != "" {
			s.prose.WriteString(content)
			if onDelta != nil {
				onDelta(core.Delta{Content: content})
			}
		}
		for _, fragment := range choice.Delta.Calls {
			call := s.calls[fragment.Index]
			call.ID += fragment.ID
			call.Name += fragment.Function.Name
			call.Arguments += fragment.Function.Arguments
			s.calls[fragment.Index] = call
		}
	}
	if u := c.Usage; u != nil {
		s.completion.Usage = core.Usage{PromptTokens: u.Prompt, CompletionTokens: u.Completion, TotalTokens: u.Total}
	}
	if t := c.Timings; t != nil {
		s.completion.Timings = core.Timings{
			CachedTokens: t.Cached, PrefillTokens: t.Prefill, PrefillMillis: t.PrefillMillis, PrefillPerSec: t.PrefillPerSec,
			GeneratedTokens: t.Generated, GenerationMillis: t.GenerationMillis, GenerationPerSec: t.GenerationPerSec,
		}
	}
}

// Stream reads assistant prose and collects the final completion and metrics.
func (c *Client) Stream(ctx context.Context, req core.Request, onDelta func(core.Delta)) (core.Completion, error) {
	response, err := c.open(ctx, http.MethodPost, "/v1/chat/completions", requestBody(req))
	if err != nil {
		return core.Completion{}, err
	}
	defer closeBody(response.Body)
	return readStream(ctx, response.Body, onDelta)
}

func readStream(ctx context.Context, body io.Reader, onDelta func(core.Delta)) (core.Completion, error) {
	result := streamResult{calls: make(map[int]core.ToolCall)}
	reader := bufio.NewReader(body)
	for {
		event, err := readEvent(reader)
		if ctx.Err() != nil {
			return core.Completion{}, ctx.Err()
		}
		if err != nil {
			return core.Completion{}, fmt.Errorf("read chat stream: %w", err)
		}
		if event == "[DONE]" {
			break
		}
		var c chunk
		if err := json.Unmarshal([]byte(event), &c); err != nil {
			return core.Completion{}, fmt.Errorf("decode chat event: %w", err)
		}
		if c.Error != nil {
			return core.Completion{}, fmt.Errorf("chat stream: %s", c.Error.Message)
		}
		result.add(c, onDelta)
	}
	result.completion.Content = result.prose.String()
	for _, index := range slices.Sorted(maps.Keys(result.calls)) {
		result.completion.ToolCalls = append(result.completion.ToolCalls, result.calls[index])
	}
	return result.completion, nil
}

func readEvent(reader *bufio.Reader) (string, error) {
	var data []string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF { // bufio returns EOF directly at the end of the body.
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" && len(data) > 0 {
			return strings.Join(data, "\n"), nil
		}
		if value, ok := strings.CutPrefix(line, "data:"); ok {
			data = append(data, strings.TrimPrefix(value, " "))
		}
	}
}
