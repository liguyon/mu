package ctxmgr_test

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"testing"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

func TestBudgetFromWorkingWindow(t *testing.T) {
	t.Parallel()
	for _, tier := range []struct {
		name   string
		window int
	}{
		{name: "16k", window: config.MinimumWindow},
		{name: "32k", window: config.DefaultCeiling},
		{name: "64k", window: config.MaximumCeiling},
	} {
		t.Run(tier.name, func(t *testing.T) {
			t.Parallel()
			window := tier.window
			want := ctxmgr.Budget{
				Reserve:      config.R(window),
				PromptCap:    config.P(window),
				HeadCap:      config.HeadCap(window),
				PerResultCap: config.PerResultCap(window),
				InputCap:     config.InputCap(window),
			}
			if got := ctxmgr.NewBudget(window); got != want {
				t.Errorf("NewBudget(%d) = %+v, want %+v", window, got, want)
			}
		})
	}
}

func TestCompileReplay(t *testing.T) {
	t.Parallel()
	log, err := os.ReadFile("testdata/history.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	golden, err := os.ReadFile("testdata/request.golden.json")
	if err != nil {
		t.Fatal(err)
	}

	want := jsontext.Value(golden)
	if err := want.Compact(); err != nil {
		t.Fatal(err)
	}
	events := decodeHistory(t, log)
	for _, replay := range [][]core.Event{events, events, decodeHistory(t, log)} {
		got, err := json.Marshal(ctxmgr.Compile(replay))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("compiled request differs from golden\ngot:  %s\nwant: %s", got, want)
		}
	}
}

func decodeHistory(t *testing.T, log []byte) []core.Event {
	t.Helper()
	lines := bytes.Split(bytes.TrimSpace(log), []byte("\n"))
	events := make([]core.Event, 0, len(lines))
	for i, line := range lines {
		event, err := core.UnmarshalEvent(line)
		if err != nil {
			t.Fatalf("decode fixture line %d: %v", i+1, err)
		}
		events = append(events, event)
	}
	return events
}
