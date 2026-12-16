package agent_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/tool"
)

type recordingPolicy struct {
	calls []core.ToolCall
}

func (p *recordingPolicy) Check(call core.ToolCall) policy.Verdict {
	p.calls = append(p.calls, call)
	return (policy.PromptPolicy{}).Check(call)
}

func TestRepairBeforeApprovalAndExecution(t *testing.T) {
	t.Parallel()
	rawWrite := core.ToolCall{
		ID: "repair-write", Name: "write",
		Arguments: "{'path':'./note.txt','content':'updated','unexpected':true,}",
	}
	write := core.ToolCall{
		ID: rawWrite.ID, Name: rawWrite.Name,
		Arguments: `{"content":"updated","path":"note.txt"}`,
	}
	read := readCall("read-after-write")
	model := &scriptedModel{steps: []modelStep{reply("Checking", rawWrite, read), reply("Updated")}}
	f := newFixture(t, model, 3)
	policy := &recordingPolicy{}
	f.agent = agent.New(model, f.log, f.tools, policy, f.opts)
	input := agent.Input{Text: "Update the note", Display: "Update note"}
	submit(t, f.agent, input)

	transcript := collectTurn(t, f, write)
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	wantCalls := []core.ToolCall{write, read}
	if transcript.asks != 1 || !slices.Equal(policy.calls, wantCalls) {
		t.Errorf("approval requests = %d, policy calls = %#v, want one request and %#v", transcript.asks, policy.calls, wantCalls)
	}
	if got := results(f.log); len(got) != 2 || got[0].IsError || got[1].IsError ||
		got[1].CallID != read.ID || !strings.Contains(got[1].Text, "updated") {
		t.Errorf("tool results = %+v, want a successful write followed by a read of the updated note", got)
	}
	if got := readFile(t, filepath.Join(f.root, "note.txt")); got != "updated" {
		t.Errorf("note.txt = %q, want updated", got)
	}

	var loggedRepairs []agent.Trace
	for _, event := range f.log.Events() {
		if trace, ok := event.(*core.Trace); ok && trace.Kind == "repair" {
			loggedRepairs = append(loggedRepairs, agent.Trace{Kind: trace.Kind, Text: trace.Text})
		}
	}
	if len(transcript.repairs) != 1 || !slices.Equal(loggedRepairs, transcript.repairs) {
		t.Errorf("live repairs = %#v, logged repairs = %#v, want one matching trace for the changed call", transcript.repairs, loggedRepairs)
	} else {
		checkFragments(t, transcript.repairs[0].Text, rawWrite.ID, "unexpected")
	}
	assistant := checkRecordedCalls(t, f, []core.ToolCall{rawWrite, read}, wantCalls)
	checkReplayedBatch(t, model, assistant, results(f.log))
}

func TestCallCapPairsRejectedAndOverflowCalls(t *testing.T) {
	t.Parallel()
	malformed := core.ToolCall{ID: "bad-write", Name: "write", Arguments: `{"path":`}
	unknown := core.ToolCall{ID: "unknown", Name: "invented_tool", Arguments: `{}`}
	read := readCall("in-cap")
	overflow := core.ToolCall{ID: "overflow-write", Name: "write", Arguments: `{"path":"note.txt","content":"overflow ran"}`}
	overflowMalformed := core.ToolCall{ID: "overflow-malformed", Name: "write", Arguments: "{'path':'./note.txt',}"}
	retry := readCall("next-response")
	raw := []core.ToolCall{malformed, unknown, read, overflow, overflowMalformed}
	model := &scriptedModel{steps: []modelStep{reply("", raw...), reply("", retry), reply("Done")}}
	f := newFixture(t, model, 4)
	f.opts.ToolCallCap = 3
	policy := &recordingPolicy{}
	f.agent = agent.New(model, f.log, f.tools, policy, f.opts)
	submit(t, f.agent, agent.Input{Text: "Inspect the note"})

	transcript := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	if transcript.asks != 0 || !slices.Equal(policy.calls, []core.ToolCall{read, retry}) {
		t.Errorf("approval requests = %d, policy calls = %#v, want only the two eligible reads checked", transcript.asks, policy.calls)
	}
	if len(transcript.repairs) != 0 {
		t.Errorf("unexpected repair traces: %#v", transcript.repairs)
	}

	wantCalls := slices.Clone(raw)
	for _, i := range []int{0, 1, 3, 4} {
		wantCalls[i].Arguments = "{}"
	}
	assistant := checkRecordedCalls(t, f, raw, wantCalls)
	got := results(f.log)
	wantIDs := []string{malformed.ID, unknown.ID, read.ID, overflow.ID, overflowMalformed.ID, retry.ID}
	wantErrors := []bool{true, true, false, true, true, false}
	if len(got) != len(wantIDs) {
		t.Fatalf("got %d results, want %d", len(got), len(wantIDs))
	}
	for i, result := range got {
		if result.CallID != wantIDs[i] || result.IsError != wantErrors[i] {
			t.Errorf("result %d = %#v, want call %q with IsError=%t", i, result, wantIDs[i], wantErrors[i])
		}
		if wantErrors[i] && result.ArtifactID != "" {
			t.Errorf("skipped call %q produced an execution artifact", result.CallID)
		}
	}
	checkFragments(t, got[0].Text, "JSON", "schema", "path")
	checkFragments(t, got[1].Text, "invented_tool", "read", "write", "grep", "glob", "edit", "bash")
	for _, result := range got[3:5] {
		checkFragments(t, strings.ToLower(result.Text), "limit", "3", "retry")
	}
	if got[2].Text != "1: before\n" || got[5].Text != got[2].Text {
		t.Errorf("eligible reads = %q and %q, want the original file both times", got[2].Text, got[5].Text)
	}
	checkReplayedBatch(t, model, assistant, got[:len(raw)])
}

func checkRecordedCalls(t *testing.T, f fixture, raw, prepared []core.ToolCall) core.Message {
	t.Helper()
	for _, event := range f.log.Events() {
		if assistant, ok := event.(*core.Assistant); ok {
			if !slices.Equal(assistant.RawToolCalls, raw) || !slices.Equal(assistant.ToolCalls, prepared) {
				t.Errorf("logged calls = raw %#v, prepared %#v, want raw %#v, prepared %#v",
					assistant.RawToolCalls, assistant.ToolCalls, raw, prepared)
			}
			return core.Message{Role: core.RoleAssistant, Content: assistant.Content, ToolCalls: prepared}
		}
	}
	t.Fatal("no assistant event recorded")
	return core.Message{}
}

func checkReplayedBatch(t *testing.T, model *scriptedModel, assistant core.Message, results []*core.ToolResult) {
	t.Helper()
	for _, requests := range [][]core.Request{model.rendered, model.streamed} {
		if len(requests) < 2 {
			t.Fatalf("got %d requests, want a follow-up after the tool batch", len(requests))
		}
		messages := requests[1].Messages
		batchStart := len(requests[0].Messages)
		if len(messages) != batchStart+1+len(results) || messages[batchStart].Role != assistant.Role ||
			messages[batchStart].Content != assistant.Content || !slices.Equal(messages[batchStart].ToolCalls, assistant.ToolCalls) {
			t.Errorf("follow-up messages = %#v, want assistant call batch %#v and %d paired results", messages, assistant, len(results))
			continue
		}
		for i, result := range results {
			message := messages[batchStart+i+1]
			if message.Role != core.RoleTool || message.ToolCallID != result.CallID || message.Content != result.Text {
				t.Errorf("follow-up tool message = %#v, want result for %q with text %q", message, result.CallID, result.Text)
			}
		}
	}
}

func checkFragments(t *testing.T, text string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(text, fragment) {
			t.Errorf("%q is missing %q", text, fragment)
		}
	}
}

func TestDisabledCallRejectedBeforePolicy(t *testing.T) {
	t.Parallel()
	read := readCall("enabled-read")
	write := core.ToolCall{ID: "disabled-write", Name: "write", Arguments: `{"path":"note.txt","content":"changed"}`}
	model := &scriptedModel{steps: []modelStep{reply("", read, write), reply("Done")}}
	f := newFixture(t, model, 3)
	selection, err := tool.ParseSelection("read")
	if err != nil {
		t.Fatal(err)
	}
	policy := &recordingPolicy{}
	f.agent = agent.New(model, f.log, tool.NewSelected(f.root, f.log, selection), policy, f.opts)
	submit(t, f.agent, agent.Input{Text: "Inspect the note"})

	transcript := collectTurn(t, f, core.ToolCall{})
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	if transcript.asks != 0 || !slices.Equal(policy.calls, []core.ToolCall{read}) {
		t.Errorf("approval requests = %d, policy calls = %#v, want only the read checked and no prompts", transcript.asks, policy.calls)
	}
	got := results(f.log)
	if len(got) != 2 {
		t.Fatalf("got %d results, want two", len(got))
	}
	if got[0].CallID != read.ID || got[0].IsError || got[0].Text != "1: before\n" {
		t.Errorf("read result = %+v, want original note contents", got[0])
	}
	if got[1].CallID != write.ID || !got[1].IsError || got[1].ArtifactID != "" {
		t.Errorf("write result = %+v, want paired error without execution artifact", got[1])
	}
	checkFragments(t, got[1].Text, "disabled tool", "write", "Use one of read")
	if content := readFile(t, filepath.Join(f.root, "note.txt")); content != "before\n" {
		t.Errorf("note.txt = %q, want original contents", content)
	}
}
