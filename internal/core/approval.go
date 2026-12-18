package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
)

// SessionFormatVersion is the current event log format.
const SessionFormatVersion = 1

// ApprovalDecisionTraceKind identifies a trace consuming an approval.
const ApprovalDecisionTraceKind = "approval_decision"

// ApprovalRepetitionWindow is the number of recent calls retained by the loop guard.
const ApprovalRepetitionWindow = 4

// ApprovalCallKey records one entry in the tool repetition window.
type ApprovalCallKey struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ApprovalKey normalizes a prepared call for tool repetition checks.
func ApprovalKey(call ToolCall) ApprovalCallKey {
	args := jsontext.Value(call.Arguments)
	if err := args.Format(jsontext.ReorderRawObjects(true)); err == nil {
		return ApprovalCallKey{Name: call.Name, Arguments: string(args)}
	}
	return ApprovalCallKey{Name: call.Name, Arguments: call.Arguments}
}

// ApprovalStop identifies the prepared call and preserves turn limits at a pause.
type ApprovalStop struct {
	ID             string            `json:"id"`
	SessionID      string            `json:"session_id"`
	Recent         []ApprovalCallKey `json:"recent"`
	AssistantIndex int               `json:"assistant_index"`
	CallIndex      int               `json:"call_index"`
	Iterations     int               `json:"iterations"`
	Corrected      bool              `json:"corrected"`
}

// ApprovalDecision consumes the pending token before any tool dispatch.
type ApprovalDecision struct {
	ID     string `json:"id"`
	Reason string `json:"reason,omitempty"`
	Allow  bool   `json:"allow"`
}

// UnmarshalJSON requires the persisted choice to be explicit.
func (d *ApprovalDecision) UnmarshalJSON(data []byte) error {
	var record struct {
		Allow  *bool  `json:"allow"`
		ID     string `json:"id"`
		Reason string `json:"reason,omitempty"`
	}
	if err := json.Unmarshal(data, &record); err != nil {
		return err
	}
	if record.Allow == nil {
		return errors.New("approval decision omits allow")
	}
	*d = ApprovalDecision{ID: record.ID, Reason: record.Reason, Allow: *record.Allow}
	return nil
}

// ApprovalID identifies an occurrence of the exact prepared call.
func ApprovalID(sessionID string, assistantIndex, callIndex int, call ToolCall) (string, error) {
	record, err := json.Marshal(struct {
		SessionID      string   `json:"session_id"`
		Call           ToolCall `json:"call"`
		AssistantIndex int      `json:"assistant_index"`
		CallIndex      int      `json:"call_index"`
	}{SessionID: sessionID, Call: call, AssistantIndex: assistantIndex, CallIndex: callIndex})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(record)
	return hex.EncodeToString(digest[:]), nil
}
