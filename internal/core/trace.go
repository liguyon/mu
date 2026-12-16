package core

import (
	"regexp"
	"strconv"
	"strings"
)

// TraceNoticeType identifies notices whose semantics are independent of their text.
type TraceNoticeType string

// Notice types identify trace records that affect replay or session state.
const (
	TraceModelFinished  TraceNoticeType = "model_finished"
	TraceToolResultCut  TraceNoticeType = "tool_result_cut"
	TraceRawArgumentCut TraceNoticeType = "raw_argument_cut"
	TraceOverwrite      TraceNoticeType = "overwrite"
	TraceFoldExhausted  TraceNoticeType = "fold_exhausted"
)

// TraceNotice carries the metadata used when projecting a trace.
type TraceNotice struct {
	Type           TraceNoticeType `json:"type"`
	CallID         string          `json:"call_id,omitempty"`
	Path           string          `json:"path,omitempty"`
	RetainedTokens int             `json:"retained_tokens,omitzero"`
}

const quotedTraceValue = `("(?:[^"\\]|\\.)*")`

var (
	legacyToolCut     = regexp.MustCompile(`^call ` + quotedTraceValue + ` · [0-9]+ tok to ([0-9]+) tok · `)
	legacyOverwrite   = regexp.MustCompile(`^call ` + quotedTraceValue + ` · overwrote ` + quotedTraceValue)
	legacyArgumentCut = regexp.MustCompile(`^output cut off at [0-9]+ tokens · call ` + quotedTraceValue + ` · raw arguments @`)
)

func decodeLegacyTrace(kind, text string) *TraceNotice {
	switch kind {
	case "stop":
		if text == "model finished" {
			return &TraceNotice{Type: TraceModelFinished}
		}
	case "cut":
		if match := legacyToolCut.FindStringSubmatch(text); match != nil {
			id, _ := strconv.Unquote(match[1])
			tokens, err := strconv.Atoi(match[2])
			if err == nil {
				return &TraceNotice{Type: TraceToolResultCut, CallID: id, RetainedTokens: tokens}
			}
		}
		if match := legacyArgumentCut.FindStringSubmatch(text); match != nil {
			id, _ := strconv.Unquote(match[1])
			return &TraceNotice{Type: TraceRawArgumentCut, CallID: id}
		}
	case "warn":
		if match := legacyOverwrite.FindStringSubmatch(text); match != nil {
			id, _ := strconv.Unquote(match[1])
			path, _ := strconv.Unquote(match[2])
			return &TraceNotice{Type: TraceOverwrite, CallID: id, Path: path}
		}
		if strings.Contains(text, "fold exhausted") {
			return &TraceNotice{Type: TraceFoldExhausted}
		}
	}
	return nil
}
