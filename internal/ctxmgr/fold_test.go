package ctxmgr_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

func TestPlanFoldMasksOldestEligibleFragments(t *testing.T) {
	t.Parallel()
	window := config.MinimumWindow
	budget := ctxmgr.NewBudget(window)
	fixture := foldPlannerHistory()
	original := ctxmgr.Compile(fixture.events)
	calls := make(map[string]int)
	meter := ctxmgr.FoldMeter{
		Counts: make(map[string]int),
		Pieces: func(text string) ([]core.Piece, error) {
			calls[text]++
			return make([]core.Piece, len(text)), nil
		},
		ArtifactPath: func(id string) string { return ".mu/sessions/example/artifacts/" + id },
	}
	trigger := config.FoldTrigger(window)
	atTarget, err := ctxmgr.PlanFold(fixture.events, budget, config.FoldTarget(window), meter)
	if err != nil || len(atTarget.Masks) != 0 || len(calls) != 0 {
		t.Fatalf("plan at the target = %#v, %v with %d fragment counts, want no planning", atTarget, err, len(calls))
	}
	fold := requireFold(t, fixture.events, budget, trigger+1, meter)
	checkPlannerMasks(t, fold, fixture.firstError)
	if got := ctxmgr.Compile(fixture.events); !reflect.DeepEqual(got, original) {
		t.Error("planning changed the input history")
	}

	second := requireFold(t, fixture.events, budget, trigger+1, meter)
	if !reflect.DeepEqual(second, fold) {
		t.Errorf("same prompt and history gave different folds: %v and %v", fold, second)
	}
	for text, count := range calls {
		if count != 1 {
			t.Errorf("fragment of %d bytes was tokenized %d times, want once", len(text), count)
		}
	}
	withFold := append(slices.Clone(fixture.events), &fold)
	next := requireFold(t, withFold, budget, trigger+1, meter)
	for _, mask := range next.Masks {
		if mask.EventIndex <= 7 {
			t.Errorf("subsequent fold masks an already folded or non-saving fragment: %+v", mask)
		}
	}
	if next.Masks[0].EventIndex != 9 {
		t.Errorf("subsequent fold starts at event %d, want the next eligible result at 9", next.Masks[0].EventIndex)
	}
}

type plannerHistory struct {
	firstError string
	events     []core.Event
}

func foldPlannerHistory() plannerHistory {
	errorLine := "Permission denied: " + strings.Repeat("x", 160)
	return plannerHistory{
		firstError: errorLine,
		events: []core.Event{
			&core.SessionStart{Wq: config.MinimumWindow},
			&core.User{Text: "Earlier user request"},
			&core.Assistant{Content: "Keep my prose", ToolCalls: []core.ToolCall{
				{ID: "write-1", Name: "write", Arguments: `{"path":"draft.txt","content":"` + strings.Repeat("w", 1310) + `"}`},
				{ID: "edit-1", Name: "edit", Arguments: `{"path":"notes.txt","old_string":"a","new_string":"` + strings.Repeat("e", 1310) + `"}`},
				{ID: "read-1", Name: "read", Arguments: `{"path":"record.txt","start_line":40,"end_line":41}`},
				{ID: "bash-1", Name: "bash", Arguments: `{"command":"cat record.txt"}`},
			}},
			&core.ToolResult{CallID: "write-1", Text: "Wrote draft.txt", Summary: "Wrote draft.txt"},
			&core.ToolResult{CallID: "edit-1", Text: "Edited notes.txt", Summary: "Edited notes.txt"},
			&core.ToolResult{CallID: "read-1", Text: "40: " + strings.Repeat("r", 462) + "\n41: " + strings.Repeat("s", 462) + "\n", Summary: "2 lines · 934 tok"},
			&core.Trace{Kind: "warn", Text: "A non-message record between results"},
			&core.ToolResult{CallID: "bash-1", Text: errorLine + "\n" + strings.Repeat("z", 795), Summary: "975 tok · exit 13", ArtifactID: "a7", IsError: true},
			&core.Assistant{ToolCalls: []core.ToolCall{{ID: "next", Name: "grep", Arguments: `{"query":"next"}`}}},
			&core.ToolResult{CallID: "next", Text: strings.Repeat("n", 880), Summary: "Many matches", ArtifactID: "a8"},
			&core.Assistant{Content: strings.Repeat("p", 1700), ToolCalls: []core.ToolCall{{ID: "tail", Name: "read", Arguments: `{"path":"tail.txt"}`}}},
			&core.ToolResult{CallID: "tail", Text: "1: " + strings.Repeat("t", 620) + "\n", Summary: "1 line"},
			&core.Assistant{Content: strings.Repeat("l", 480), ToolCalls: []core.ToolCall{{ID: "latest", Name: "read", Arguments: `{"path":"latest.txt"}`}}},
			&core.ToolResult{CallID: "latest", Text: "1: " + strings.Repeat("u", 800) + "\n", Summary: "1 line"},
			&core.User{Text: "Pinned current request"},
		},
	}
}

func requireFold(t *testing.T, events []core.Event, budget ctxmgr.Budget, tokens int, meter ctxmgr.FoldMeter) core.Fold {
	t.Helper()
	fold, err := ctxmgr.PlanFold(events, budget, tokens, meter)
	if err != nil || len(fold.Masks) == 0 {
		t.Fatalf("PlanFold = %#v, %v, want a nonempty fold", fold, err)
	}
	return fold
}

func checkPlannerMasks(t *testing.T, fold core.Fold, errorLine string) {
	t.Helper()
	targets := []struct {
		id    string
		parts []string
		index int
	}{
		{"write-1", []string{"write", "draft.txt", "wrote"}, 2},
		{"edit-1", []string{"edit", "notes.txt", "edited"}, 2},
		{"", []string{"read", "record.txt", "40", "41", "2 lines", "934"}, 5},
		{"", []string{"bash", "cat record.txt", "exit 13", "975", "@a7", ".mu/sessions/example/artifacts/a7", errorLine[:120]}, 7},
	}
	if len(fold.Masks) != len(targets) {
		t.Fatalf("fold contains %d masks, want %d oldest useful masks", len(fold.Masks), len(targets))
	}
	for i, target := range targets {
		mask := fold.Masks[i]
		if mask.EventIndex != target.index || (target.id != "" && mask.CallID != target.id) {
			t.Errorf("mask %d = %+v, want event %d call %q", i, mask, target.index, target.id)
		}
		lower := strings.ToLower(mask.Text)
		for _, part := range target.parts {
			if !strings.Contains(lower, strings.ToLower(part)) {
				t.Errorf("mask %d %q lacks %q", i, mask.Text, part)
			}
		}
		if strings.Contains(mask.Text, "\n") || strings.Contains(mask.Text, errorLine[:121]) {
			t.Errorf("mask %d exceeds the one-line summary or error bound: %q", i, mask.Text)
		}
	}
}

func TestPlanFoldReturnsFragmentCountingError(t *testing.T) {
	t.Parallel()
	window := config.MinimumWindow
	failure := errors.New("fragment tokenization unavailable")
	meter := ctxmgr.FoldMeter{
		Pieces: func(string) ([]core.Piece, error) { return nil, failure },
	}
	fold, err := ctxmgr.PlanFold(foldPlannerHistory().events, ctxmgr.NewBudget(window), config.FoldTrigger(window)+1, meter)
	if !errors.Is(err, failure) || len(fold.Masks) != 0 {
		t.Errorf("PlanFold = %#v, %v, want no masks and %v", fold, err, failure)
	}
}

func TestPlanFoldProtectsLatestGroupBeyondTail(t *testing.T) {
	t.Parallel()
	window := config.MinimumWindow
	budget := ctxmgr.NewBudget(window)
	fixture := foldPlannerHistory()
	latest := fixture.events[12]
	message, ok := latest.(*core.Assistant)
	if !ok {
		t.Fatalf("latest group starts with %T", latest)
	}
	message.Content = strings.Repeat("L", config.Tail(window)+1)
	meter := ctxmgr.FoldMeter{
		Counts: make(map[string]int),
		Pieces: func(text string) ([]core.Piece, error) {
			return make([]core.Piece, len(text)), nil
		},
	}
	fold := requireFold(t, fixture.events, budget, budget.PromptCap, meter)
	for _, mask := range fold.Masks {
		if mask.EventIndex == 12 || mask.EventIndex == 13 {
			t.Errorf("mask %+v targets the latest group, which is protected above the tail budget", mask)
		}
	}
}
