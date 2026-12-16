package agent_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

func TestPromptPolicy(t *testing.T) {
	t.Parallel()
	defaultPolicy := policy.PromptPolicy{}
	for name, want := range map[string]policy.Verdict{
		"read": policy.Allow, "bash": policy.Prompt, "edit": policy.Prompt, "write": policy.Prompt,
		"grep": policy.Allow, "glob": policy.Allow,
	} {
		if got := defaultPolicy.Check(core.ToolCall{Name: name}); got != want {
			t.Errorf("policy for %s = %v, want %v", name, got, want)
		}
	}
}

func TestApprovalDenial(t *testing.T) {
	t.Parallel()
	t.Run("with reason", func(t *testing.T) {
		t.Parallel()
		checkApprovalDenial(t, "leave the original text")
	})
	t.Run("without reason", func(t *testing.T) {
		t.Parallel()
		checkApprovalDenial(t, "")
	})
}

func checkApprovalDenial(t *testing.T, reason string) {
	t.Helper()
	call := core.ToolCall{ID: "edit-1", Name: "edit", Arguments: `{"path":"note.txt","old_string":"before","new_string":"after"}`}
	model := &scriptedModel{steps: []modelStep{reply("", call), reply("Okay")}}
	f := newFixture(t, model, 2)
	submit(t, f.agent, agent.Input{Text: "Edit the note"})
	answer(t, awaitEvent[agent.Ask](t, f.agent), call, agent.Answer{Reason: reason})
	denied := awaitEvent[agent.ToolDone](t, f.agent)
	if denied.CallID != call.ID || denied.Outcome != core.ToolDenied || denied.DenialReason != reason {
		t.Errorf("denial event = %+v, want denied %q with reason %q", denied, call.ID, reason)
	}
	checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.ModelFinished, "model finished")
	checkLoggedDenial(t, f, model, call, reason)
}

func checkLoggedDenial(t *testing.T, f fixture, model *scriptedModel, call core.ToolCall, reason string) {
	t.Helper()
	got := results(f.log)
	if len(got) != 1 || got[0].CallID != call.ID || !got[0].IsError || got[0].Outcome != core.ToolDenied || got[0].DenialReason != reason {
		t.Fatalf("results = %+v, want one paired denial error", got)
	}
	for _, fragment := range []string{"user denied", reason, "ask the user how to proceed"} {
		if !strings.Contains(strings.ToLower(got[0].Text), fragment) {
			t.Errorf("denial result %q does not contain %q", got[0].Text, fragment)
		}
	}
	if len(model.streamed) != 2 {
		t.Fatalf("stream count = %d, want 2", len(model.streamed))
	}
	messages := model.streamed[1].Messages
	if len(messages) == 0 {
		t.Fatal("follow-up request has no messages")
	}
	last := messages[len(messages)-1]
	if last.Role != core.RoleTool || last.ToolCallID != call.ID || last.Content != got[0].Text {
		t.Errorf("last message = %#v, want logged denial result", last)
	}
	if content := readFile(t, filepath.Join(f.root, "note.txt")); content != "before\n" {
		t.Errorf("denied edit changed the file: %q", content)
	}
}

func TestTurnIngestion(t *testing.T) {
	t.Parallel()
	read := readCall("file")
	bash := core.ToolCall{ID: "command", Name: "bash", Arguments: `{"command":"cat note.txt"}`}
	model := &scriptedModel{steps: []modelStep{reply("", read, bash), reply("Done")}}
	f := newFixture(t, model, 2)
	content := strings.Repeat("file line for preview\n", f.opts.Budget.PerResultCap)
	input := strings.Repeat("input line for preview\n", f.opts.Budget.InputCap)
	putFile(t, f.root, "note.txt", content)
	submit(t, f.agent, agent.Input{Text: input})
	recorded := awaitEvent[agent.UserRecorded](t, f.agent)
	notice := awaitEvent[agent.Trace](t, f.agent)
	answer(t, awaitEvent[agent.Ask](t, f.agent), bash, agent.Answer{Allow: true})
	checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.ModelFinished, "model finished")
	checkInputPreview(t, f, model, input, recorded, notice)
	checkToolPreviews(t, f, content)
	checkToolPreviewMessages(t, model.streamed[1].Messages, results(f.log))
}

func TestTurnReadOutline(t *testing.T) {
	t.Parallel()
	const path = "sample.go"
	const body = "return 42"
	const paddingLines = 300
	const lastLine = paddingLines + 5
	readGo := func(id, bounds string) core.ToolCall {
		return core.ToolCall{ID: id, Name: "read", Arguments: fmt.Sprintf(`{"path":%q%s}`, path, bounds)}
	}
	model := &scriptedModel{steps: []modelStep{
		reply("", readGo("outline", "")),
		reply("", readGo("range", `,"start_line":3,"end_line":3`)),
		reply("", readGo("entire", fmt.Sprintf(`,"start_line":1,"end_line":%d`, lastLine)), readCall("small")),
		reply("Done"),
	}}
	f := newFixture(t, model, 5)
	content := "package sample\nfunc answer() int {\n" + body + "\n}\n" +
		strings.Repeat("// "+strings.Repeat("x", 80)+"\n", paddingLines) + "func last() {}\n"
	putFile(t, f.root, path, content)
	submit(t, f.agent, agent.Input{Text: "Inspect the file"})
	checkStop(t, f, awaitEvent[agent.Done](t, f.agent), agent.ModelFinished, "model finished")

	got := results(f.log)
	if len(got) != 4 {
		t.Fatalf("got %d read results, want 4", len(got))
	}
	for _, result := range got {
		if result.IsError || result.ArtifactID != "" || len(result.Text) > f.opts.Budget.PerResultCap {
			t.Errorf("read %q did not return a successful result within the cap", result.CallID)
		}
	}
	outline := got[0]
	checkSummaryParts(t, outline.Text, fmt.Sprintf("%d source lines", lastLine), "start_line", "end_line",
		"2-4   func answer() int", fmt.Sprintf("%d-%d   func last()", lastLine, lastLine))
	if strings.Contains(outline.Text, body) || !strings.Contains(outline.Truncation, "Go outline") {
		t.Errorf("expected a declaration outline, got %q", outline.Text)
	}
	if got[1].Text != "3: "+body+"\n" || got[1].Truncation != "" {
		t.Errorf("bounded read = %#v", got[1])
	}
	if !strings.Contains(got[2].Text, body) || !strings.Contains(got[2].Truncation, "source lines") {
		t.Errorf("explicit full-file read should return clipped source, got %#v", got[2])
	}
	if got[3].Text != "1: before\n" || got[3].Truncation != "" {
		t.Errorf("small read = %#v", got[3])
	}
	checkToolPreviewMessages(t, model.streamed[1].Messages, got[:1])
}

func checkInputPreview(t *testing.T, f fixture, model *scriptedModel, input string, recorded agent.UserRecorded, notice agent.Trace) {
	t.Helper()
	events := f.log.Events()
	if len(events) < 2 || len(model.streamed) != 2 {
		t.Fatalf("got %d log entries and %d streams, want logged input and two streams", len(events), len(model.streamed))
	}
	user, ok := events[1].(*core.User)
	if !ok || user.ArtifactID == "" || user.Truncation == "" {
		t.Fatalf("first user record = %#v, want preview with artifact and marker", events[1])
	}
	if recorded.Display != user.Text {
		t.Errorf("recorded display = %q, want saved text %q", recorded.Display, user.Text)
	}
	path := f.log.ArtifactPath(user.ArtifactID)
	checkPreview(t, user.Text, user.Truncation, path, f.opts.Budget.InputCap)
	if notice.Kind != "cut" || !strings.Contains(notice.Text, "@"+user.ArtifactID) {
		t.Errorf("input preview notice = %#v, want cut trace with artifact alias", notice)
	}
	if readFile(t, path) != input {
		t.Error("input artifact differs from original input")
	}
	first := model.streamed[0].Messages
	if len(first) != 2 || first[1].Role != core.RoleUser || first[1].Content != user.Text {
		t.Error("the first request should contain the logged input preview")
	}
}

func checkToolPreviews(t *testing.T, f fixture, content string) {
	t.Helper()
	got := results(f.log)
	if len(got) != 2 || got[0].IsError || got[1].IsError {
		t.Fatalf("expected two successful tool results, got %v", got)
	}
	file, command := got[0], got[1]
	if file.CallID != "file" || file.ArtifactID != "" || !strings.Contains(file.Truncation, "source lines") {
		t.Errorf("file read preview should refer to source lines without an artifact, got %#v", file)
	}
	checkPreview(t, file.Text, file.Truncation, "note.txt", f.opts.Budget.PerResultCap)
	checkSummaryParts(t, file.Truncation, "start_line", "end_line")
	if command.CallID != "command" || command.ArtifactID == "" || !strings.Contains(command.Truncation, "exit code 0") {
		t.Fatalf("command preview should refer to an artifact and its exit code, got %#v", command)
	}
	path := f.log.ArtifactPath(command.ArtifactID)
	checkPreview(t, command.Text, command.Truncation, path, f.opts.Budget.PerResultCap)
	if readFile(t, path) != content {
		t.Error("command artifact differs from full stdout")
	}
}

func checkToolPreviewMessages(t *testing.T, messages []core.Message, got []*core.ToolResult) {
	t.Helper()
	if len(messages) < len(got) {
		t.Fatalf("follow-up request has only %d messages", len(messages))
	}
	for i, message := range messages[len(messages)-len(got):] {
		if message.Role != core.RoleTool || message.Content != got[i].Text || message.ToolCallID != got[i].CallID {
			t.Errorf("follow-up tool message %d differs from logged result", i)
		}
	}
}

func checkPreview(t *testing.T, text, marker, path string, capTokens int) {
	t.Helper()
	if len(text) > capTokens || !strings.Contains(text, marker) || !strings.Contains(marker, path) {
		t.Errorf("preview uses %d tokens (cap %d), marker %q, retrieval path %q", len(text), capTokens, marker, path)
	}
}
