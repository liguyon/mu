package agent_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/tool"
)

const renderedPrompt = "scripted rendered request"

type modelStep func(context.Context, func(core.Delta)) (core.Completion, error)

type scriptedModel struct {
	renderErr   error
	tokenErr    error
	steps       []modelStep
	rendered    []core.Request
	streamed    []core.Request
	promptCount int
}

func (m *scriptedModel) Render(ctx context.Context, req core.Request) (string, error) {
	m.rendered = append(m.rendered, req)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return renderedPrompt, m.renderErr
}

func (m *scriptedModel) Tokenize(ctx context.Context, text string) ([]core.Piece, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if text == renderedPrompt {
		return make([]core.Piece, m.promptCount), m.tokenErr
	}
	// The fixtures are ASCII. Use one byte per token so caps are easy to check.
	pieces := make([]core.Piece, len(text))
	for i := range len(text) {
		pieces[i].Text = text[i : i+1]
	}
	return pieces, nil
}

func (m *scriptedModel) TokenizeReasoning(ctx context.Context, text string) ([]core.Piece, error) {
	return m.Tokenize(ctx, text)
}

func (m *scriptedModel) Stream(ctx context.Context, req core.Request, delta func(core.Delta)) (core.Completion, error) {
	m.streamed = append(m.streamed, req)
	if len(m.streamed) > len(m.steps) {
		return core.Completion{}, errors.New("unexpected model request")
	}
	return m.steps[len(m.streamed)-1](ctx, delta)
}

func reply(content string, calls ...core.ToolCall) modelStep {
	return func(_ context.Context, delta func(core.Delta)) (core.Completion, error) {
		if content != "" {
			delta(core.Delta{Content: content})
		}
		return core.Completion{Content: content, ToolCalls: calls}, nil
	}
}

func readCall(id string) core.ToolCall {
	return core.ToolCall{ID: id, Name: "read", Arguments: `{"path":"note.txt"}`}
}

func writeCall() core.ToolCall {
	return core.ToolCall{ID: "write-1", Name: "write", Arguments: `{"path":"note.txt","content":"after\n"}`}
}

type fixture struct {
	agent *agent.Agent
	log   *session.Session
	tools *tool.Runner
	root  string
	opts  agent.Options
}

func newFixture(t *testing.T, model agent.Model, iterationCap int) fixture {
	t.Helper()
	return newFixtureWithSchemaRecord(t, model, iterationCap, false)
}

func newApprovalFixture(t *testing.T, model agent.Model, iterationCap int) fixture {
	t.Helper()
	return newFixtureWithSchemaRecord(t, model, iterationCap, true)
}

func newFixtureWithSchemaRecord(t *testing.T, model agent.Model, iterationCap int, recordSchemas bool) fixture {
	t.Helper()
	root := t.TempDir()
	log, err := session.Create(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := log.Close(); err != nil {
			t.Error(err)
		}
	})
	const window = 16384
	start := &core.SessionStart{FormatVersion: core.SessionFormatVersion, Model: "scripted", W: window, Wq: window}
	start.Head = "System prompt"
	tools := tool.New(root, log)
	if recordSchemas {
		start.ToolSchemas = tools.Schemas()
	}
	if err := log.Append(start); err != nil {
		t.Fatal(err)
	}
	putFile(t, root, "note.txt", "before\n")
	opts := agent.Options{
		Params:       core.Params{Slot: 2},
		Budget:       ctxmgr.NewBudget(window),
		IterationCap: iterationCap,
	}
	return fixture{agent: agent.New(model, log, tools, policy.PromptPolicy{}, opts), log: log, tools: tools, opts: opts, root: root}
}

func putFile(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func submit(t *testing.T, a *agent.Agent, input agent.Input) {
	t.Helper()
	if err := a.Submit(input); err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
}

func nextEvent(ctx context.Context, t *testing.T, a *agent.Agent) agent.Event {
	t.Helper()
	select {
	case event, open := <-a.Events():
		if !open {
			t.Fatal("event channel closed during turn")
		}
		return event
	case <-ctx.Done():
		t.Fatalf("timed out waiting for an event: %v", ctx.Err())
		return nil
	}
}

func awaitEvent[E agent.Event](t *testing.T, a *agent.Agent) E {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		event := nextEvent(ctx, t, a)
		if matched, ok := event.(E); ok {
			return matched
		}
		if done, ok := event.(agent.Done); ok {
			t.Fatalf("turn ended with %q before event %T", done.Reason, *new(E))
		}
	}
}

func answer(t *testing.T, ask agent.Ask, call core.ToolCall, response agent.Answer) {
	t.Helper()
	if ask.Kind != agent.Approval || ask.Call != call {
		t.Fatalf("approval = %#v, want call %#v", ask, call)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	select {
	case ask.Reply <- response:
	case <-ctx.Done():
		t.Fatal("timed out answering approval")
	}
}

func checkStop(t *testing.T, f fixture, done agent.Done, reason agent.StopReason, detail string) {
	t.Helper()
	if done.Reason != reason {
		t.Errorf("Done reason = %q, want %q", done.Reason, reason)
	}
	if (done.Answer != nil) != (reason == agent.ModelFinished) {
		t.Errorf("Done answer = %+v for stop reason %q", done.Answer, reason)
	}
	events := f.log.Events()
	last := events[len(events)-1]
	trace, ok := last.(*core.Trace)
	if !ok || trace.Kind != "stop" || !strings.Contains(trace.Text, detail) {
		t.Errorf("last log event = %#v, want a stop trace containing %q", last, detail)
	}
}

func checkTurnAnswer(t *testing.T, done agent.Done, want agent.TurnAnswer) {
	t.Helper()
	if done.Answer == nil || *done.Answer != want {
		t.Errorf("Done answer = %+v, want %+v", done.Answer, want)
	}
}

func results(log *session.Session) []*core.ToolResult {
	return eventResults(log.Events())
}

func eventResults(events []core.Event) []*core.ToolResult {
	var found []*core.ToolResult
	for _, event := range events {
		if result, ok := event.(*core.ToolResult); ok {
			found = append(found, result)
		}
	}
	return found
}

func TestMultiCallTurn(t *testing.T) {
	t.Parallel()
	calls := []core.ToolCall{readCall("before"), writeCall(), readCall("after")}
	model := &scriptedModel{steps: []modelStep{reply("Checking", calls...), reply("Updated")}}
	f := newFixture(t, model, 3)
	input := agent.Input{Text: "Update the note", Display: "Update note"}
	submit(t, f.agent, input)

	transcript := collectTurn(t, f, calls[1])
	checkStop(t, f, transcript.done, agent.ModelFinished, "model finished")
	if transcript.prose != "CheckingUpdated" || transcript.asks != 1 || !transcript.stopped || !transcript.idle {
		t.Errorf("unexpected turn events: %#v", transcript)
	}
	checkToolTranscript(t, f, calls, transcript)
	checkMultiCallRequests(t, f, model, calls, input)
}

type turnTranscript struct {
	prose     string
	done      agent.Done
	tools     []agent.Event
	reasoning []agent.ReasoningProgress
	stops     []agent.Trace
	repairs   []agent.Trace
	cuts      []agent.Trace
	warnings  []agent.Trace
	asks      int
	idle      bool
	stopped   bool
}

func collectTurn(t *testing.T, f fixture, approved ...core.ToolCall) turnTranscript {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var transcript turnTranscript
	for {
		switch event := nextEvent(ctx, t, f.agent).(type) {
		case agent.TextDelta:
			transcript.prose += event.Text
		case agent.ReasoningProgress:
			transcript.reasoning = append(transcript.reasoning, event)
		case agent.ToolCall, agent.ToolDone:
			transcript.tools = append(transcript.tools, event)
		case agent.Ask:
			transcript.asks++
			if event.Kind != agent.Approval || !slices.Contains(approved, event.Call) {
				t.Errorf("unexpected approval request: %#v", event.Call)
				event.Reply <- agent.Answer{}
				continue
			}
			answer(t, event, event.Call, agent.Answer{Allow: true})
		case agent.State:
			transcript.idle = event.Phase == agent.ActivityIdle
		case agent.Trace:
			transcript.addTrace(event)
		case agent.Done:
			transcript.done = event
			return transcript
		}
	}
}

func (t *turnTranscript) addTrace(event agent.Trace) {
	switch event.Kind {
	case "stop":
		t.stops = append(t.stops, event)
		t.stopped = t.stopped || strings.Contains(event.Text, "model finished")
	case "repair":
		t.repairs = append(t.repairs, event)
	case "cut":
		t.cuts = append(t.cuts, event)
	case "warn":
		t.warnings = append(t.warnings, event)
	}
}

func checkToolTranscript(t *testing.T, f fixture, calls []core.ToolCall, transcript turnTranscript) {
	t.Helper()
	toolResults := results(f.log)
	if len(toolResults) != len(calls) || len(transcript.tools) != 2*len(calls) {
		t.Fatalf("logged %d results and emitted %d tool events for %d calls", len(toolResults), len(transcript.tools), len(calls))
	}
	for i, call := range calls {
		wantCall := agent.ToolCall{Call: call}
		result := toolResults[i]
		done, ok := transcript.tools[2*i+1].(agent.ToolDone)
		wantDone := agent.ToolDone{
			CallID: call.ID, Summary: done.Summary, ArtifactID: result.ArtifactID,
			Counted: true, RetainedTokens: len(result.Text), Outcome: core.ToolSucceeded,
		}
		if result.CallID != call.ID || result.Outcome != core.ToolSucceeded || result.Summary == "" ||
			transcript.tools[2*i] != wantCall || !ok || done != wantDone {
			t.Errorf("tool %d result and events = %#v, %v, %v", i, result, transcript.tools[2*i], transcript.tools[2*i+1])
		}
	}
	if toolResults[0].Text != "1: before\n" || toolResults[2].Text != "1: after\n" {
		t.Errorf("read results = %q then %q", toolResults[0].Text, toolResults[2].Text)
	}
	write := toolResults[1]
	if write.ArtifactID == "" || readFile(t, f.log.ArtifactPath(write.ArtifactID)) != write.Text {
		t.Errorf("write result should preserve its full output as an artifact: %#v", write)
	}
}

func checkMultiCallRequests(t *testing.T, f fixture, model *scriptedModel, calls []core.ToolCall, input agent.Input) {
	t.Helper()
	if len(model.streamed) != 2 || !reflect.DeepEqual(model.rendered, model.streamed) {
		t.Fatalf("expected two identical render/stream pairs, got %d renders and %d streams", len(model.rendered), len(model.streamed))
	}
	first, second := model.streamed[0], model.streamed[1]
	if first.Params.Slot != 2 || first.MaxTokens != f.opts.Budget.Reserve || !reflect.DeepEqual(first.Tools, f.tools.Schemas()) {
		t.Errorf("first request settings = %#v", first)
	}
	wantFirst := []core.Message{{Role: core.RoleSystem, Content: "System prompt"}, {Role: core.RoleUser, Content: input.Text}}
	if !reflect.DeepEqual(first.Messages, wantFirst) {
		t.Errorf("first request messages = %#v, want %#v", first.Messages, wantFirst)
	}
	events := f.log.Events()
	if len(events) < 2 {
		t.Fatal("expected a logged user message")
	}
	user, ok := events[1].(*core.User)
	if !ok || user.Display != input.Display {
		t.Errorf("expected persisted user display %q", input.Display)
	}
	toolResults := results(f.log)
	wantSecond := append(slices.Clone(wantFirst), core.Message{Role: core.RoleAssistant, Content: "Checking", ToolCalls: calls})
	for _, result := range toolResults {
		wantSecond = append(wantSecond, core.Message{Role: core.RoleTool, Content: result.Text, ToolCallID: result.CallID})
	}
	if !reflect.DeepEqual(second.Messages, wantSecond) {
		t.Errorf("second request messages = %#v, want %#v", second.Messages, wantSecond)
	}
}
