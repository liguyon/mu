package agent_test

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/session"
)

func TestRequestAccounting(t *testing.T) {
	t.Parallel()
	const preflight = 100
	steps := []struct {
		completion core.Completion
		used       int
	}{
		{core.Completion{Usage: core.Usage{PromptTokens: 115, CompletionTokens: 10, TotalTokens: 133}}, 133},
		{core.Completion{Content: "Partial", FinishReason: "length", Usage: core.Usage{PromptTokens: 100, CompletionTokens: 5}}, 105},
		{core.Completion{Content: "Done", Usage: core.Usage{PromptTokens: 99, CompletionTokens: 7}}, 106},
		{core.Completion{Content: "No usage reported", Timings: core.Timings{GeneratedTokens: 9, GenerationMillis: 100}}, 109},
	}
	model := &scriptedModel{promptCount: preflight}
	var wantMetrics []core.RequestMetrics
	for _, step := range steps {
		model.steps = append(model.steps, func(_ context.Context, _ func(core.Delta)) (core.Completion, error) {
			return step.completion, nil
		})
		wantMetrics = append(wantMetrics, core.RequestMetrics{
			PreflightTokens: preflight, Usage: step.completion.Usage,
			Timings: step.completion.Timings, UsedContext: step.used,
		})
	}
	f := newFixture(t, model, 2)
	if peak := f.log.PeakTokens(); peak != 0 {
		t.Errorf("peak before requests = %d, want zero", peak)
	}

	var warnings []agent.Trace
	for _, input := range []string{"First", "Second", "Third"} {
		submit(t, f.agent, agent.Input{Text: input})
		transcript := collectTurn(t, f)
		checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
		warnings = append(warnings, transcript.warnings...)
	}
	replayed := reopenSession(t, f.log)
	checkReplayAccounting(t, replayed, warnings, wantMetrics)
	checkAccountingPrompt(t, model, replayed)
}

func checkReplayAccounting(t *testing.T, log *session.Session, warnings []agent.Trace, want []core.RequestMetrics) {
	t.Helper()
	var got []core.RequestMetrics
	for _, event := range log.Events() {
		if metrics, ok := event.(*core.RequestMetrics); ok {
			got = append(got, *metrics)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("replayed request measurements = %+v, want %+v", got, want)
	}
	if peak := log.PeakTokens(); peak != 133 {
		t.Errorf("replayed peak = %d, want 133", peak)
	}
	if len(warnings) != 1 {
		t.Errorf("live usage warnings = %v, want one warning for the empty response", warnings)
	} else {
		checkSummaryParts(t, warnings[0].Text, "prompt", "115", "100")
	}
	checkReplayedTraces(t, log, "warn", warnings)
}

func checkAccountingPrompt(t *testing.T, model *scriptedModel, replayed *session.Session) {
	t.Helper()
	if len(model.streamed) != 4 {
		t.Fatalf("model requests = %d, want four", len(model.streamed))
	}
	want := []core.Message{
		{Role: core.RoleSystem, Content: "System prompt"},
		{Role: core.RoleUser, Content: "First"},
		{Role: core.RoleAssistant, Content: "Partial"},
		{Role: core.RoleUser, Content: "Second"},
		{Role: core.RoleAssistant, Content: "Done"},
		{Role: core.RoleUser, Content: "Third"},
	}
	if got := model.streamed[3].Messages; !slices.EqualFunc(got, want, sameTextMessage) {
		t.Errorf("fourth request messages = %#v, want %#v", got, want)
	}
	want = append(want, core.Message{Role: core.RoleAssistant, Content: "No usage reported"})
	if got := ctxmgr.Compile(replayed.Events()).Messages; !slices.EqualFunc(got, want, sameTextMessage) {
		t.Errorf("compiled replay messages = %#v, want %#v", got, want)
	}
}

func sameTextMessage(got, want core.Message) bool {
	return got.Role == want.Role && got.Content == want.Content && len(got.ToolCalls) == 0 && got.ToolCallID == ""
}

func TestToolResultAccounting(t *testing.T) {
	t.Parallel()
	const firstLine, lastLine = 40, 350
	read := core.ToolCall{ID: "file", Name: "read", Arguments: fmt.Sprintf(`{"path":"note.txt","start_line":%d,"end_line":%d}`, firstLine, lastLine)}
	bash := core.ToolCall{ID: "command", Name: "bash", Arguments: `{"command":"cat note.txt"}`}
	model := &scriptedModel{steps: []modelStep{reply("", read, bash), reply("Done")}}
	f := newFixture(t, model, 2)
	content := numberedFixture(lastLine + 20)
	putFile(t, f.root, "note.txt", content)
	rawRead := f.tools.Run(t.Context(), read).Raw

	submit(t, f.agent, agent.Input{Text: "Read the note"})
	transcript := collectTurn(t, f, bash)
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	replayed := reopenSession(t, f.log)
	got := results(replayed)
	if len(got) != 2 || len(transcript.tools) != 4 || len(model.streamed) != 2 {
		t.Fatalf("got %d tool results, %d tool events, %d requests", len(got), len(transcript.tools), len(model.streamed))
	}
	checkCutResult(t, f, got[0], transcript.tools[1], rawRead, "note.txt", firstLine)
	checkCutResult(t, f, got[1], transcript.tools[3], content, "@"+got[1].ArtifactID, 1)
	checkCommandArtifact(t, replayed, got[1], content)
	checkToolPreviewMessages(t, model.streamed[1].Messages, got)
	checkToolCutTraces(t, transcript.cuts, got, []string{rawRead, content}, []string{"note.txt", "@" + got[1].ArtifactID})
	checkReplayedTraces(t, replayed, "cut", transcript.cuts)
}

func numberedFixture(lines int) string {
	var content strings.Builder
	for i := 1; i <= lines; i++ {
		fmt.Fprintf(&content, "Fixture line %03d with known output\n", i)
	}
	return content.String()
}

func checkCutResult(t *testing.T, f fixture, result *core.ToolResult, live agent.Event, raw, retrieval string, firstLine int) {
	t.Helper()
	summary := "partial read"
	if result.ArtifactID != "" {
		summary = "exit 0"
	}
	want := agent.ToolDone{
		CallID: result.CallID, Summary: summary, ArtifactID: result.ArtifactID,
		Counted: true, RetainedTokens: len(result.Text), Outcome: core.ToolSucceeded, Truncation: result.Truncation,
	}
	if result.Display != summary || result.RetainedTokens == nil || *result.RetainedTokens != want.RetainedTokens {
		t.Errorf("saved result display = %q (%v), want %q (%d tokens)", result.Display, result.RetainedTokens, summary, want.RetainedTokens)
	}
	if live != want {
		t.Errorf("live result = %#v, want outcome and metadata %#v", live, want)
	}
	base := "note.txt"
	if result.ArtifactID != "" {
		base = f.log.ArtifactPath(result.ArtifactID)
	}
	checkPreview(t, result.Text, result.Truncation, base, f.opts.Budget.PerResultCap)
	checkSummaryParts(t, result.Summary, "tok", "cut", retrieval)

	head, tail, found := strings.Cut(result.Text, result.Truncation)
	if result.Truncation == "" || !found || !strings.HasPrefix(raw, head) || !strings.HasSuffix(raw, tail) {
		t.Fatalf("result %q does not retain a prefix and suffix of its raw output", result.CallID)
	}
	first := firstLine + strings.Count(head, "\n")
	last := firstLine + strings.Count(raw, "\n") - strings.Count(tail, "\n") - 1
	rangeText := fmt.Sprintf("lines %d-%d", first, last)
	checkSummaryParts(t, result.Truncation, retrieval, rangeText)
	if result.ArtifactID == "" {
		checkSummaryParts(t, result.Summary, rangeText)
	}
	checkOmittedRead(t, f, retrieval, raw[len(head):len(raw)-len(tail)], first, last)
}

func checkOmittedRead(t *testing.T, f fixture, retrieval, omitted string, first, last int) {
	t.Helper()
	call := core.ToolCall{Name: "read", Arguments: fmt.Sprintf(`{"path":%q,"start_line":%d,"end_line":%d}`, retrieval, first, last)}
	out := f.tools.Run(t.Context(), call)
	got := out.Raw
	if strings.HasPrefix(retrieval, "@") {
		var unnumbered strings.Builder
		for line := range strings.Lines(got) {
			_, text, _ := strings.Cut(line, ": ")
			unnumbered.WriteString(text)
		}
		got = unnumbered.String()
	}
	if out.IsError || got != omitted {
		t.Errorf("reading %s lines %d-%d did not recover the omitted output (%d bytes, want %d)", retrieval, first, last, len(got), len(omitted))
	}
}

func checkCommandArtifact(t *testing.T, log *session.Session, result *core.ToolResult, content string) {
	t.Helper()
	if result.ArtifactID == "" {
		t.Fatal("command result has no artifact alias")
	}
	if readFile(t, log.ArtifactPath(result.ArtifactID)) != content {
		t.Error("stored artifact differs from full command output")
	}
	checkSummaryParts(t, result.Truncation, "exit code 0", log.ArtifactPath(result.ArtifactID))
	checkSummaryParts(t, result.Summary, "exit 0")
}

func checkToolCutTraces(t *testing.T, traces []agent.Trace, results []*core.ToolResult, raw, retrieval []string) {
	t.Helper()
	if len(traces) != len(results) {
		t.Errorf("live cut traces = %v, want one per clipped result", traces)
		return
	}
	for i, result := range results {
		checkSummaryParts(t, traces[i].Text, result.CallID, strconv.Itoa(len(raw[i])), strconv.Itoa(len(result.Text)), retrieval[i])
	}
}

func TestToolMutationAccounting(t *testing.T) {
	t.Parallel()
	overwrite := writeCall()
	create := core.ToolCall{ID: "create", Name: "write", Arguments: `{"path":"fresh.txt","content":"new"}`}
	fail := core.ToolCall{ID: "fail", Name: "write", Arguments: `{"path":"missing/child.txt","content":"new"}`}
	edit := core.ToolCall{ID: "edit", Name: "edit", Arguments: `{"path":"note.txt","old_string":"after\n","new_string":"first\nsecond\n"}`}
	model := &scriptedModel{steps: []modelStep{reply("", overwrite, create, fail, edit), reply("Done")}}
	f := newFixture(t, model, 2)
	f.opts.ToolCallCap = 4
	f.agent = agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)
	submit(t, f.agent, agent.Input{Text: "Update files"})
	transcript := collectTurn(t, f, overwrite, create, fail, edit)
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")

	replayed := reopenSession(t, f.log)
	if len(transcript.warnings) != 1 {
		t.Errorf("mutation warnings = %v, want one overwrite warning", transcript.warnings)
	} else {
		checkSummaryParts(t, transcript.warnings[0].Text, overwrite.ID, "overwr", "note.txt")
	}
	checkReplayedTraces(t, replayed, "warn", transcript.warnings)
	got := results(replayed)
	if len(got) != 4 || got[0].IsError || got[1].IsError || !got[2].IsError || got[3].IsError {
		t.Fatalf("mutation results = %#v, want overwrite, creation, failed write, and edit", got)
	}
	if got[1].ArtifactID == "" || got[1].Truncation != "" {
		t.Errorf("creation result should have an artifact alias and no truncation: %+v", got[1])
	}
	checkSummaryParts(t, got[1].Summary, "created", "@"+got[1].ArtifactID)
	checkSummaryParts(t, got[3].Summary, "1 replacement", "+2", "−1")
}

func checkSummaryParts(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(strings.ToLower(text), strings.ToLower(part)) {
			t.Errorf("%q does not contain %q", text, part)
		}
	}
}

func reopenSession(t *testing.T, log *session.Session) *session.Session {
	t.Helper()
	dir := filepath.Dir(filepath.Dir(log.ArtifactPath("a1")))
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	replayed, err := session.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := replayed.Close(); err != nil {
			t.Error(err)
		}
	})
	return replayed
}

func checkReplayedTraces(t *testing.T, log *session.Session, kind string, live []agent.Trace) {
	t.Helper()
	var replayed []agent.Trace
	for _, event := range log.Events() {
		if trace, ok := event.(*core.Trace); ok && trace.Kind == kind {
			replayed = append(replayed, agent.Trace(*trace))
		}
	}
	if !reflect.DeepEqual(replayed, live) {
		t.Errorf("replayed %s traces = %v, want live traces %v", kind, replayed, live)
	}
}

func TestLongFileFailureDisplay(t *testing.T) {
	t.Parallel()
	directory := strings.Repeat("missing-", 22)
	path := directory + "/note.txt"
	calls := []core.ToolCall{
		{ID: "read", Name: "read", Arguments: fmt.Sprintf(`{"path":%q}`, path)},
		{ID: "edit", Name: "edit", Arguments: fmt.Sprintf(`{"path":%q,"old_string":"before","new_string":"after"}`, path)},
		{ID: "write", Name: "write", Arguments: fmt.Sprintf(`{"path":%q,"content":"after"}`, path)},
	}
	model := &scriptedModel{steps: []modelStep{reply("", calls...), reply("Done")}}
	f := newFixture(t, model, 2)
	f.opts.Budget.PerResultCap = 160
	f.agent = agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)
	submit(t, f.agent, agent.Input{Text: "Try the missing paths"})
	transcript := collectTurn(t, f, calls...)
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	saved := results(reopenSession(t, f.log))
	if len(saved) != len(calls) || len(transcript.tools) != 2*len(calls) {
		t.Fatalf("got %d saved results and %d live tool events", len(saved), len(transcript.tools))
	}

	for i, want := range []string{
		"File does not exist. Check the path.",
		"File does not exist. Check the path.",
		"Parent directory does not exist. Create the directory first.",
	} {
		result := saved[i]
		done, ok := transcript.tools[2*i+1].(agent.ToolDone)
		if !ok || done.Outcome != core.ToolFailed || done.Summary != want || done.ArtifactID == "" || done.Truncation == "" || !done.Counted {
			t.Errorf("%s live result = %#v, want %q with error metadata", calls[i].Name, transcript.tools[2*i+1], want)
		}
		if result.Outcome != done.Outcome || result.Display != want || result.Truncation != done.Truncation || result.ArtifactID != done.ArtifactID || result.RetainedTokens == nil ||
			*result.RetainedTokens != done.RetainedTokens {
			t.Errorf("%s saved result = %#v, want live display and metadata", calls[i].Name, result)
		}
		checkSummaryParts(t, readFile(t, f.log.ArtifactPath(result.ArtifactID)), path, want)
		checkSummaryParts(t, result.Summary, path, want)
	}
}
