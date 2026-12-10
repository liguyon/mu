package ctxmgr

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
)

// FoldMeter supplies fragment counts and retrieval paths for a fold plan.
type FoldMeter struct {
	Pieces       func(string) ([]core.Piece, error)
	ArtifactPath func(string) string
	Counts       map[string]int
}

type foldGroup struct {
	ids       map[string]bool
	results   map[int]bool
	count     int
	assistant int
	end       int
}

// PlanFold proposes a batch of masks for a measured prompt.
//
//nolint:gocognit,cyclop // Group protection and eligibility are resolved in a deterministic pass.
func PlanFold(events []core.Event, budget Budget, promptTokens int, meter FoldMeter) (core.Fold, error) {
	if promptTokens <= config.FoldTarget(budget.PromptCap+budget.Reserve) {
		return core.Fold{}, nil
	}
	if meter.Counts == nil {
		meter.Counts = make(map[string]int)
	}
	count := func(text string) (int, error) {
		if n, ok := meter.Counts[text]; ok {
			return n, nil
		}
		if meter.Pieces == nil {
			return 0, errors.New("fold fragment tokenizer is unavailable")
		}
		pieces, err := meter.Pieces(text)
		if err != nil {
			return 0, err
		}
		n := len(pieces)
		meter.Counts[text] = n
		return n, nil
	}

	// Prior folds already change the effective tail and permanently exclude targets.
	callMasked, resultMasked := map[int]map[string]bool{}, map[int]bool{}
	resultText := map[int]string{}
	for i, event := range events {
		fold, ok := event.(*core.Fold)
		if !ok || fold == nil {
			continue
		}
		for _, mask := range fold.Masks {
			if mask.EventIndex < 0 || mask.EventIndex >= i {
				continue
			}
			switch target := events[mask.EventIndex].(type) {
			case *core.Assistant:
				if mask.CallID != "" {
					if callMasked[mask.EventIndex] == nil {
						callMasked[mask.EventIndex] = map[string]bool{}
					}
					callMasked[mask.EventIndex][mask.CallID] = true
				}
			case *core.ToolResult:
				if target != nil && (mask.CallID == "" || mask.CallID == target.CallID) {
					resultMasked[mask.EventIndex] = true
					resultText[mask.EventIndex] = mask.Text
				}
			}
		}
	}

	groups := make([]foldGroup, 0)
	current := -1
	for i, event := range events {
		if a, ok := event.(*core.Assistant); ok && a != nil {
			groups = append(groups, foldGroup{assistant: i, end: i, ids: map[string]bool{}, results: map[int]bool{}})
			current = len(groups) - 1
			for _, c := range a.ToolCalls {
				groups[current].ids[c.ID] = true
			}
		}
		if r, ok := event.(*core.ToolResult); ok && r != nil && current >= 0 && groups[current].ids[r.CallID] {
			groups[current].end = i
			groups[current].results[i] = true
		}
	}
	// Estimate group sizes from effective message text; whole groups form the protected tail.
	groupAt := make(map[int]int)
	for gi, g := range groups {
		groupAt[g.assistant] = gi
		for i := range g.results {
			groupAt[i] = gi
		}
	}
	for gi := range groups {
		for i := groups[gi].assistant; i <= groups[gi].end; i++ {
			switch ev := events[i].(type) {
			case *core.Assistant:
				if ev != nil {
					n, e := count(ev.Content)
					if e != nil {
						return core.Fold{}, e
					}
					groups[gi].count += n
					for _, call := range ev.ToolCalls {
						fragment := call.Arguments
						if callMasked[i][call.ID] {
							fragment = callMask(call, events, groups[gi])
						}
						n, e = count(fragment)
						if e != nil {
							return core.Fold{}, e
						}
						groups[gi].count += n
					}
				}
			case *core.ToolResult:
				if ev != nil && groups[gi].results[i] {
					text := ev.Text
					if resultMasked[i] {
						text = resultText[i]
					}
					n, e := count(text)
					if e != nil {
						return core.Fold{}, e
					}
					groups[gi].count += n
				}
			}
		}
	}
	protected := map[int]bool{}
	if len(groups) > 0 {
		protected[len(groups)-1] = true
		used := groups[len(groups)-1].count
		tail := config.Tail(budget.PromptCap + budget.Reserve)
		for gi := len(groups) - 2; gi >= 0 && used < tail; gi-- {
			if used+groups[gi].count > tail {
				break
			}
			protected[gi] = true
			used += groups[gi].count
		}
	}

	fold := core.Fold{Masks: make([]core.Mask, 0)}
	remaining := promptTokens - config.FoldTarget(budget.PromptCap+budget.Reserve)
	for i, ev := range events {
		if remaining <= 0 {
			break
		}
		gi, inGroup := groupAt[i]
		if !inGroup || protected[gi] {
			continue
		}
		switch v := ev.(type) {
		case *core.Assistant:
			if v == nil {
				continue
			}
			for _, call := range v.ToolCalls {
				if remaining <= 0 {
					break
				}
				if callMasked[i][call.ID] || (call.Name != "write" && call.Name != "edit") {
					continue
				}
				text := callMask(call, events, groups[gi])
				ok, err := useful(count, call.Arguments, text)
				if err != nil {
					return core.Fold{}, err
				}
				if ok {
					fold.Masks = append(fold.Masks, core.Mask{EventIndex: i, CallID: call.ID, Text: text})
					before, err := count(call.Arguments)
					if err != nil {
						return core.Fold{}, err
					}
					after, err := count(text)
					if err != nil {
						return core.Fold{}, err
					}
					remaining -= before - after
				}
			}
		case *core.ToolResult:
			if v == nil || resultMasked[i] {
				continue
			}
			text := resultMask(v, meter, events, groups[gi])
			ok, err := useful(count, v.Text, text)
			if err != nil {
				return core.Fold{}, err
			}
			if ok {
				fold.Masks = append(fold.Masks, core.Mask{EventIndex: i, Text: text})
				before, err := count(v.Text)
				if err != nil {
					return core.Fold{}, err
				}
				after, err := count(text)
				if err != nil {
					return core.Fold{}, err
				}
				remaining -= before - after
			}
		}
	}
	return fold, nil
}

func useful(count func(string) (int, error), original, summary string) (bool, error) {
	a, e := count(original)
	if e != nil {
		return false, e
	}
	b, e := count(summary)
	return a > b, e
}

//nolint:gocognit // Formatting retains several independent legacy retrieval clues.
func resultMask(r *core.ToolResult, meter FoldMeter, events []core.Event, group foldGroup) string {
	parts := []string{r.Summary}
	if len(parts[0]) > 0 {
		parts[0] = strings.TrimSpace(parts[0])
	}
	if r.Truncation != "" {
		parts = append(parts, r.Truncation)
	}
	if r.IsError {
		line, _, _ := strings.Cut(r.Text, "\n")
		runes := []rune(line)
		if len(runes) > 120 {
			line = string(runes[:120])
		}
		parts = append(parts, line)
	}
	if n := runeCountApprox(r.Text); n > 0 {
		parts = append(parts, fmt.Sprintf("%d chars", n))
	}
	if r.ArtifactID != "" {
		parts = append(parts, "@"+r.ArtifactID)
		if meter.ArtifactPath != nil {
			if p := meter.ArtifactPath(r.ArtifactID); p != "" {
				parts = append(parts, p)
			}
		}
	}
	toolName := ""
	if a, ok := events[group.assistant].(*core.Assistant); ok && a != nil {
		for _, c := range a.ToolCalls {
			if c.ID != r.CallID {
				continue
			}
			parts = append([]string{c.Name, shortArguments(c)}, parts...)
			toolName = c.Name
			break
		}
	}
	if text := readRange(r.Text); toolName == "read" && text != "" {
		parts = append(parts, text)
	}
	return oneLine(strings.Join(parts, " · "))
}

func readRange(text string) string {
	lines := strings.Split(text, "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		return ""
	}
	first, ok := numberedLine(lines[0])
	if !ok {
		return ""
	}
	last, ok := numberedLine(lines[len(lines)-1])
	if !ok {
		return ""
	}
	return fmt.Sprintf("lines %d-%d", first, last)
}

func numberedLine(line string) (int, bool) {
	prefix, _, ok := strings.Cut(line, ":")
	if !ok || prefix == "" {
		return 0, false
	}
	n, err := strconv.Atoi(prefix)
	return n, err == nil && n > 0
}

func shortArguments(c core.ToolCall) string {
	var args map[string]any
	if json.Unmarshal([]byte(c.Arguments), &args) != nil {
		return ""
	}
	parts := make([]string, 0, len(args))
	for _, key := range []string{"path", "command", "query", "pattern", "start_line", "end_line"} {
		if value, ok := args[key]; ok {
			parts = append(parts, fmt.Sprint(value))
		}
	}
	return strings.Join(parts, " ")
}

func callMask(c core.ToolCall, events []core.Event, group foldGroup) string {
	path := ""
	var args map[string]any
	if err := json.Unmarshal([]byte(c.Arguments), &args); err != nil {
		return ""
	}
	if p, ok := args["path"].(string); ok {
		path = p
	}
	outcome := ""
	for i := range group.results {
		if r, ok := events[i].(*core.ToolResult); ok && r != nil && r.CallID == c.ID {
			outcome = r.Summary
			break
		}
	}
	return oneLine(strings.Join([]string{c.Name, path, outcome}, " · "))
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "·", "-")), " ")
}
func runeCountApprox(s string) int { return len([]rune(s)) }
