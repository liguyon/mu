package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/skill"
)

type historyAgent struct {
	submit func(agent.Input) error
	events chan agent.Event
}

func (a historyAgent) Events() <-chan agent.Event { return a.events }
func (a historyAgent) Submit(input agent.Input) error {
	if a.submit != nil {
		return a.submit(input)
	}
	return nil
}
func (historyAgent) Interrupt() {}
func (historyAgent) New(context.Context) (agent.SessionOutcome, error) {
	return agent.SessionOutcome{Committed: true}, nil
}
func (a historyAgent) NewWithSelection(ctx context.Context, _ agent.ToolSelection) (agent.SessionOutcome, error) {
	return a.New(ctx)
}
func (historyAgent) Sessions(context.Context) ([]agent.SessionInfo, []agent.SessionFailure, error) {
	return []agent.SessionInfo{{ID: "previous"}}, nil, nil
}
func (historyAgent) Resume(context.Context, string) (agent.SessionOutcome, error) {
	return agent.SessionOutcome{Committed: true}, nil
}
func (historyAgent) Reload(context.Context) (agent.SessionOutcome, error) {
	return agent.SessionOutcome{Committed: true}, nil
}
func (historyAgent) Stats(context.Context, string) (agent.StatsReport, error) {
	return agent.StatsReport{}, nil
}

type historySkills struct{}

func (historySkills) SkillEntries() ([]skill.Entry, error) {
	return []skill.Entry{{Name: "guide"}}, nil
}
func (historySkills) SkillBody(name string) (string, string, error) {
	if name == "guide" {
		return "", "Read $ARGUMENTS.", nil
	}
	return "", "", errors.New("unknown skill")
}

func historyKey(m *model, code rune, mods tea.KeyMod) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Code: code, Mod: mods})
	return cmd
}

func historySubmit(m *model, text string) tea.Cmd {
	m.Update(tea.PasteMsg{Content: text})
	return historyKey(m, tea.KeyEnter, 0)
}

func historySubmissionResult(m *model, text string) tea.Msg {
	msg := historySubmit(m, text)()
	if batch, ok := msg.(tea.BatchMsg); ok {
		// Run the submission effect and leave the activity tick to its own tests.
		return batch[0]()
	}
	return msg
}

func checkHistoryDraft(t *testing.T, m *model, text string, cursor int) {
	t.Helper()
	if string(m.input.text) != text || m.input.cursor != cursor {
		t.Fatalf("draft = %q at %d, want %q at %d", m.input.text, m.input.cursor, text, cursor)
	}
}

func TestPromptHistoryNavigation(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), historyAgent{}, FooterInfo{}, historySkills{})
	m.Update(tea.PasteMsg{Content: "draft"})
	historyKey(m, tea.KeyLeft, 0)
	historyKey(m, 'p', tea.ModCtrl)
	checkHistoryDraft(t, m, "draft", 4)
	m.history.entries = []string{"/gui", "a\n界e\u0301"}
	historyKey(m, 'n', tea.ModCtrl)
	checkHistoryDraft(t, m, "draft", 4)
	historyKey(m, 'p', tea.ModCtrl)
	checkHistoryDraft(t, m, "a\n界e\u0301", 5)
	cmd := historyKey(m, 'p', tea.ModCtrl)
	m.Update(cmd())
	checkHistoryDraft(t, m, "/gui", 4)
	if len(m.completion.matches) != 1 || m.completion.matches[0].Name != "guide" {
		t.Fatalf("recall did not update slash completion: %+v", m.completion.matches)
	}
	historyKey(m, tea.KeyLeft, 0)
	historyKey(m, 'p', tea.ModCtrl)
	checkHistoryDraft(t, m, "/gui", 3)
	historyKey(m, 'n', tea.ModCtrl)
	checkHistoryDraft(t, m, "a\n界e\u0301", 5)
	if len(m.completion.matches) != 0 {
		t.Fatal("completion stayed open after recalling a plain prompt")
	}
	historyKey(m, 'n', tea.ModCtrl)
	checkHistoryDraft(t, m, "", 0)
	m.Update(tea.PasteMsg{Content: "new draft"})
	historyKey(m, 'n', tea.ModCtrl)
	checkHistoryDraft(t, m, "new draft", 9)

	historyKey(m, 'p', tea.ModCtrl)
	historyKey(m, 'c', tea.ModCtrl)
	checkHistoryDraft(t, m, "", 0)
	historyKey(m, 'p', tea.ModCtrl)
	checkHistoryDraft(t, m, "a\n界e\u0301", 5)
}

func TestPromptHistoryKeysStayInPromptEditor(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), historyAgent{}, FooterInfo{}, nil)
	m.history.entries = []string{"older", "newer"}
	historyKey(m, 'p', tea.ModCtrl)
	denial := &approval{denying: true}
	denial.reason.insert("reason")
	for _, state := range []interaction{&runningTurn{approval: denial}, &runningOperation{}, &skillInvocation{}, &sessionPicker{}} {
		m.interaction = state
		historyKey(m, 'p', tea.ModCtrl)
		historyKey(m, 'n', tea.ModCtrl)
		checkHistoryDraft(t, m, "newer", 5)
		if m.history.position != 1 || m.interaction != state {
			t.Errorf("history keys changed the %T interaction", state)
		}
	}
	if string(denial.reason.text) != "reason" || denial.reason.cursor != 6 {
		t.Fatal("history keys edited the denial reason")
	}
}

func TestPromptHistoryRecordsAcceptedEditorText(t *testing.T) {
	t.Parallel()
	var submitted []agent.Input
	a := historyAgent{submit: func(input agent.Input) error {
		submitted = append(submitted, input)
		if input.Text == "reject" {
			return errors.New("rejected")
		}
		return nil
	}}
	m := newModel(t.Context(), a, FooterInfo{}, historySkills{})
	historySubmit(m, " \n\t ")
	historyKey(m, 'c', tea.ModCtrl)
	historySubmit(m, "reject")
	checkHistoryDraft(t, m, "reject", 6)
	historyKey(m, 'c', tea.ModCtrl)
	m.Update(historySubmissionResult(m, "/missing arg"))
	historyKey(m, 'c', tea.ModCtrl)

	const invocation = "/guide\t  a\n界  "
	m.Update(historySubmissionResult(m, invocation))
	m.Update(agent.Done{Reason: agent.UserInterrupt})
	historySubmit(m, "  plain  ")
	m.Update(agent.Done{Reason: agent.ModelFinished})
	historySubmit(m, "  plain  ")
	m.Update(agent.Done{})
	if want := (agent.Input{Text: "Read   a\n界  .", Invocation: invocation}); len(submitted) != 4 || submitted[1] != want {
		t.Fatalf("submissions = %+v, want the expanded skill in the second submission", submitted)
	}
	if want := []string{invocation, "  plain  "}; !slices.Equal(m.history.entries, want) {
		t.Fatalf("history = %q, want %q", m.history.entries, want)
	}
}

func TestPromptHistorySurvivesBuiltInOperations(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), historyAgent{}, FooterInfo{}, nil)
	historySubmit(m, "first")
	m.Update(agent.Done{})
	historySubmit(m, "second")
	m.Update(agent.Done{})
	for _, builtIn := range []string{"/new", "/resume", "/reload", "/stats"} {
		historyKey(m, 'p', tea.ModCtrl)
		historyKey(m, 'p', tea.ModCtrl)
		checkHistoryDraft(t, m, "first", 5)
		m.input = editor{}
		m.Update(historySubmit(m, builtIn+" ")())
		if builtIn == "/resume" {
			m.Update(historyKey(m, tea.KeyEnter, 0)())
		}
		checkHistoryDraft(t, m, "", 0)
		historyKey(m, 'p', tea.ModCtrl)
		checkHistoryDraft(t, m, "second", 6)
		historyKey(m, 'n', tea.ModCtrl)
	}
	if cmd := historySubmit(m, "/quit "); cmd == nil {
		t.Fatal("/quit did not return a command")
	}
	if want := []string{"first", "second"}; !slices.Equal(m.history.entries, want) {
		t.Fatalf("history = %q, want %q", m.history.entries, want)
	}
}

func TestPromptHistoryLoadsAroundLiveEditor(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	m := newModel(t.Context(), historyAgent{}, FooterInfo{Workspace: workspace}, nil)
	if err := savePromptHistory(m.history.dir, []string{"older", "existing"}); err != nil {
		t.Fatal(err)
	}
	// Deliver the last startup command after input, as can happen during a slow load.
	startup, ok := m.Init()().(tea.BatchMsg)
	if !ok {
		t.Fatal("startup did not return a command batch")
	}
	load := startup[len(startup)-1]
	historySubmit(m, "early")
	if m.history.save != nil {
		t.Fatal("started saving before the startup load finished")
	}
	m.Update(agent.Done{})
	historyKey(m, 'p', tea.ModCtrl)
	checkHistoryDraft(t, m, "early", 5)
	m.Update(tea.PasteMsg{Content: " edited"})
	historyKey(m, tea.KeyLeft, 0)
	_, save := m.Update(load())
	checkHistoryDraft(t, m, "early edited", 11)
	historyKey(m, 'p', tea.ModCtrl)
	checkHistoryDraft(t, m, "existing", 8)
	historyKey(m, 'p', tea.ModCtrl)
	checkHistoryDraft(t, m, "older", 5)
	m.Update(save())

	for _, dir := range []string{workspace, t.TempDir()} {
		restarted := newModel(t.Context(), historyAgent{}, FooterInfo{Workspace: dir}, nil)
		restarted.Update(restarted.history.load()())
		historyKey(restarted, 'p', tea.ModCtrl)
		if dir == workspace {
			checkHistoryDraft(t, restarted, "early", 5)
		} else {
			checkHistoryDraft(t, restarted, "", 0)
		}
	}
}

func TestPromptHistoryFileRoundTrip(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "history.jsonl")
	if err := os.WriteFile(path, []byte("\"old\"\nnull\n12\ninvalid\n\"old\"\n\"valid\""), 0o600); err != nil {
		t.Fatal(err)
	}
	multiline := " \tHello\n界 👩‍💻\r\n" + strings.Repeat("界", 30000) + "  "
	if err := savePromptHistory(dir, []string{"valid", multiline, multiline, "old"}); err != nil {
		t.Fatal(err)
	}
	checkHistoryFile(t, dir, []string{"old", "valid", multiline, "old"})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("history permissions = %o, want 600", info.Mode().Perm())
	}
	batch := make([]string, promptHistoryLimit+5)
	for i := range batch {
		batch[i] = fmt.Sprintf("entry %d", i)
	}
	if err := savePromptHistory(dir, batch); err != nil {
		t.Fatal(err)
	}
	checkHistoryFile(t, dir, batch[5:])
}

func checkHistoryFile(t *testing.T, dir string, want []string) {
	t.Helper()
	got, err := readPromptHistory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("file history differs from expected entries (got %d, want %d)", len(got), len(want))
	}
}

func TestPromptHistoryOverlappingWrites(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	first, second := newPromptHistory(workspace), newPromptHistory(workspace)
	first.finishLoad(nil)
	second.finishLoad(nil)
	one, two := first.accept("first"), second.accept("second")
	if cmd := first.accept("queued"); cmd != nil {
		t.Fatal("started a second save while the first was in flight")
	}
	start, result := make(chan struct{}), make(chan error, 2)
	for _, cmd := range []tea.Cmd{one, two} {
		go func() {
			<-start
			msg, _ := cmd().(historySaveResult)
			result <- msg.err
		}()
	}
	close(start)
	firstErr, secondErr := <-result, <-result
	if err := errors.Join(firstErr, secondErr); err != nil {
		t.Fatal(err)
	}
	if err := first.flush(); err != nil {
		t.Fatal(err)
	}
	got, err := readPromptHistory(first.dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"first", "second", "queued"}) && !slices.Equal(got, []string{"second", "first", "queued"}) {
		t.Fatalf("overlapping history writes produced %q", got)
	}
}

func TestPromptHistoryRetriesFailedBatch(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	m := newModel(t.Context(), historyAgent{}, FooterInfo{Workspace: workspace}, nil)
	m.Update(m.history.load()())
	if err := os.WriteFile(m.history.dir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, retry := m.Update(historySubmissionResult(m, "first"))
	if retry != nil || !strings.Contains(m.View().Content, "warn: save prompt history") {
		t.Fatal("expected a warning and no immediate retry")
	}
	if err := os.Remove(m.history.dir); err != nil {
		t.Fatal(err)
	}
	m.Update(agent.Done{})
	m.Update(historySubmissionResult(m, "second"))
	checkHistoryFile(t, m.history.dir, []string{"first", "second"})
}

func TestPromptHistoryWarnsOnLoadFailure(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), historyAgent{}, FooterInfo{Workspace: t.TempDir()}, nil)
	if err := os.MkdirAll(filepath.Join(m.history.dir, "history.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	m.Update(tea.PasteMsg{Content: "draft"})
	m.Update(m.history.load()())
	checkHistoryDraft(t, m, "draft", 5)
	if !strings.Contains(m.View().Content, "warn: load prompt history") {
		t.Fatal("expected a load warning")
	}
}

func TestPromptHistoryShutdownRunsUndispatchedSaveOnce(t *testing.T) {
	t.Parallel()
	h := newPromptHistory(t.TempDir())
	h.finishLoad(nil)
	first := h.accept("first")
	h.accept("queued")
	if err := h.flush(); err != nil {
		t.Fatal(err)
	}
	first()
	checkHistoryFile(t, h.dir, []string{"first", "queued"})
}

func TestPromptHistorySavesOnImmediateExit(t *testing.T) {
	t.Parallel()
	workspace := t.TempDir()
	a := historyAgent{events: make(chan agent.Event)}
	a.submit = func(agent.Input) error {
		close(a.events)
		return nil
	}
	result := make(chan error, 1)
	go func() {
		result <- run(a, FooterInfo{Workspace: workspace}, nil, tea.WithInput(strings.NewReader("accepted\r")), tea.WithOutput(io.Discard))
	}()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal did not shut down")
	}
	checkHistoryFile(t, filepath.Join(workspace, ".mu"), []string{"accepted"})
}
