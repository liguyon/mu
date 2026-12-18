// Package core defines the data shared by the harness packages.
package core

import (
	"encoding/json/v2"
	"fmt"
	"time"
)

// Event is one record in an append-only session log.
type Event interface {
	isEvent()
}

// HeadSnapshot stores the complete system message, request settings, and tool
// schemas with their fingerprint. A nil ToolSchemas leaves the prior selection
// unspecified, while an empty slice explicitly disables every tool.
//
//nolint:govet // Group persisted request metadata together for a stable log shape.
type HeadSnapshot struct {
	W               int              `json:"w,omitzero"`
	Ceiling         int              `json:"ceiling,omitzero"`
	Wq              int              `json:"wq,omitzero"`
	Head            string           `json:"head"`
	ToolSchemaHash  string           `json:"tool_schema_hash"`
	ToolSchemas     []ToolSchema     `json:"tool_schemas,omitzero"`
	RequestSettings *RequestSettings `json:"request_settings,omitempty"`
	Diagnostics     *HeadDiagnostics `json:"diagnostics,omitempty"`
}

// TokenCost is a named token measurement persisted with a frozen head.
type TokenCost struct {
	Name   string `json:"name"`
	Tokens int    `json:"tokens"`
}

// HeadDiagnostics stores the measurements needed to report a frozen head.
type HeadDiagnostics struct {
	SchemaCosts  []TokenCost       `json:"schema_costs,omitzero"`
	SkillIndex   []SkillIndexEntry `json:"skill_index,omitzero"`
	Core         int               `json:"core"`
	SchemaTokens int               `json:"schema_tokens"`
	UserContent  int               `json:"user_content"`
	Total        int               `json:"total"`
}

// SkillIndexEntry preserves the frozen name and description used in a head.
type SkillIndexEntry struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// RequestSettings holds the frozen generation settings for a head snapshot.
type RequestSettings struct {
	Params    Params `json:"params"`
	MaxTokens int    `json:"max_tokens"`
}

// SessionStart records the context limits and initial head of a session.
//
//nolint:govet // Keep duplicated top-level limits beside the start timestamp for readability.
type SessionStart struct {
	StartedAt     time.Time `json:"started_at"`
	Model         string    `json:"model"` // Canonical router catalog ID.
	FormatVersion int       `json:"format_version"`
	HeadSnapshot
	W       int `json:"w"`
	Ceiling int `json:"ceiling"`
	Wq      int `json:"wq"`
}

// User records the exact model-visible input and optional display and artifact
// information.
type User struct {
	Text       string `json:"text"`
	Display    string `json:"display,omitempty"`
	ArtifactID string `json:"artifact_id,omitempty"`
	Truncation string `json:"truncation,omitempty"`
}

// Assistant records the original reply and the calls after repair.
type Assistant struct {
	Content      string     `json:"content"`
	RawToolCalls []ToolCall `json:"raw_tool_calls"`
	ToolCalls    []ToolCall `json:"tool_calls"`
}

// RequestMetrics records accounting for one completed model request.
type RequestMetrics struct {
	Usage           Usage   `json:"usage"`
	Timings         Timings `json:"timings"`
	PreflightTokens int     `json:"preflight_tokens"`
	UsedContext     int     `json:"used_context"`
}

// ToolOutcome is the presentation-independent result of a completed call.
type ToolOutcome string

// Completed tool outcomes. The zero value indicates a legacy record.
const (
	ToolSucceeded ToolOutcome = "succeeded"
	ToolFailed    ToolOutcome = "failed"
	ToolDenied    ToolOutcome = "denied"
)

// ToolResult records the exact model-visible result of a tool call.
type ToolResult struct {
	RetainedTokens *int        `json:"retained_tokens,omitempty"`
	Outcome        ToolOutcome `json:"outcome,omitempty"`
	DenialReason   string      `json:"denial_reason,omitempty"`
	CallID         string      `json:"call_id"`
	Text           string      `json:"text"`
	ArtifactID     string      `json:"artifact_id,omitempty"`
	Truncation     string      `json:"truncation,omitempty"`
	Summary        string      `json:"summary,omitempty"`
	Display        string      `json:"display,omitempty"`
	IsError        bool        `json:"is_error"`
}

// Mask records a substitution by zero-based event position in the log. A call
// ID identifies the individual call when masking part of an Assistant event.
type Mask struct {
	CallID     string `json:"call_id,omitempty"`
	Text       string `json:"text"`
	EventIndex int    `json:"event_index"`
}

// Fold records the substitutions applied to the model-visible history.
type Fold struct {
	Masks []Mask `json:"masks"`
}

// Trace records a transcript notice and, for reload, the new frozen head.
type Trace struct {
	Head     *HeadSnapshot     `json:"head,omitempty"`
	Notice   *TraceNotice      `json:"notice,omitempty"`
	Approval *ApprovalStop     `json:"approval,omitempty"`
	Decision *ApprovalDecision `json:"decision,omitempty"`
	Kind     string            `json:"kind"`
	Text     string            `json:"text"`
}

const (
	sessionStartType   = "session_start"
	userType           = "user"
	assistantType      = "assistant"
	requestMetricsType = "request_metrics"
	toolResultType     = "tool_result"
	foldType           = "fold"
	traceType          = "trace"
)

func (*SessionStart) isEvent()   {}
func (*User) isEvent()           {}
func (*Assistant) isEvent()      {}
func (*RequestMetrics) isEvent() {}
func (*ToolResult) isEvent()     {}
func (*Fold) isEvent()           {}
func (*Trace) isEvent()          {}

// MarshalJSON includes the event type on the same JSON object as the fields.
func (event *SessionStart) MarshalJSON() ([]byte, error) {
	type payload SessionStart
	return marshalEvent(sessionStartType, (*payload)(event))
}

// MarshalJSON encodes this record with its event type.
func (event *User) MarshalJSON() ([]byte, error) {
	type payload User
	return marshalEvent(userType, (*payload)(event))
}

// MarshalJSON encodes this record with its event type.
func (event *Assistant) MarshalJSON() ([]byte, error) {
	type payload Assistant
	return marshalEvent(assistantType, (*payload)(event))
}

// MarshalJSON encodes this record with its event type.
func (event *RequestMetrics) MarshalJSON() ([]byte, error) {
	type payload RequestMetrics
	return marshalEvent(requestMetricsType, (*payload)(event))
}

// MarshalJSON encodes this record with its event type.
func (event *ToolResult) MarshalJSON() ([]byte, error) {
	type payload ToolResult
	return marshalEvent(toolResultType, (*payload)(event))
}

// MarshalJSON encodes this record with its event type.
func (event *Fold) MarshalJSON() ([]byte, error) {
	type payload Fold
	return marshalEvent(foldType, (*payload)(event))
}

// MarshalJSON encodes this record with its event type.
func (event *Trace) MarshalJSON() ([]byte, error) {
	type payload Trace
	return marshalEvent(traceType, (*payload)(event))
}

func marshalEvent[T any](kind string, payload *T) ([]byte, error) {
	return json.Marshal(struct {
		Payload *T     `json:",embed"`
		Type    string `json:"type"`
	}{Type: kind, Payload: payload}, json.FormatNilSliceAsNull(true))
}

// UnmarshalEvent decodes a JSON log record into its concrete event type.
func UnmarshalEvent(data []byte) (Event, error) {
	var header struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, fmt.Errorf("decode event type: %w", err)
	}

	var event Event
	switch header.Type {
	case sessionStartType:
		event = &SessionStart{}
	case userType:
		event = &User{}
	case assistantType:
		event = &Assistant{}
	case requestMetricsType:
		event = &RequestMetrics{}
	case toolResultType:
		event = &ToolResult{}
	case foldType:
		event = &Fold{}
	case traceType:
		event = &Trace{}
	default:
		return nil, fmt.Errorf("unknown event type %q", header.Type)
	}
	if err := json.Unmarshal(data, event); err != nil {
		return nil, fmt.Errorf("decode %s event: %w", header.Type, err)
	}
	if trace, ok := event.(*Trace); ok && trace.Notice == nil {
		trace.Notice = decodeLegacyTrace(trace.Kind, trace.Text)
	}
	return event, nil
}
