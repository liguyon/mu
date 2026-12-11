package main

import (
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

func TestStartupRecordsAReplayableToolHead(t *testing.T) {
	workspace := t.TempDir()
	server, _ := serveStartupRequests(t, workspace, 32768, http.StatusOK, probeFinish)
	setStartupRequestConfig(t, server.URL, "", 32768, nil)
	if _, _, _, err := startWithDiagnostics(t.Context(), workspace, io.Discard); err != nil {
		t.Fatal(err)
	}
	events := readStartupEvents(t, workspace)
	if len(events) != 1 {
		t.Fatalf("startup recorded %d events, want one", len(events))
	}
	start, ok := events[0].(*core.SessionStart)
	if !ok {
		t.Fatalf("first event = %T, want a session start", events[0])
	}
	req := ctxmgr.Compile(events)
	if len(req.Tools) == 0 || !reflect.DeepEqual(req.Tools, start.ToolSchemas) {
		t.Fatalf("compiled tools = %v, want the recorded startup schemas", req.Tools)
	}
	encoded, err := json.Marshal(req.Tools, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	if hash := fmt.Sprintf("%x", sha256.Sum256(encoded)); hash != start.ToolSchemaHash {
		t.Errorf("replayed tool schema hash = %q, want startup hash %q", hash, start.ToolSchemaHash)
	}
}
