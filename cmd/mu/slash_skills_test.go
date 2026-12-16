package main

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ui"
)

func TestSlashSkillLiveAndReplay(t *testing.T) {
	f := startSlashSkills(t, true)
	project := filepath.Join(f.workspace, ".mu", "skills")
	putStartupSkill(t, project, "new", "A skill cannot replace /new.")
	path := putStartupSkill(t, project, "guide", "---\nindex: false\n---\nPreview $ARGUMENTS then $ARGUMENTS. Keep $HOME.\n")

	const invocation = "/guide sample  $ARGUMENTS"
	const expanded = "Preview sample  $ARGUMENTS then sample  $ARGUMENTS. Keep $HOME.\n"
	f.typeDraft("/gui")
	f.key(tea.KeyPressMsg{Code: tea.KeyTab})
	f.turn("sample  $ARGUMENTS")
	user := f.checkRecord(invocation, expanded)
	if user.Text != expanded {
		t.Errorf("logged expansion = %q, want %q", user.Text, expanded)
	}
	first := f.checkRequest(user.Text)
	if head := first.Messages[0].Content; !strings.Contains(head, "guide: User description") ||
		strings.Contains(head, "Preview") {
		t.Error("invocation changed the model-visible skill index")
	}
	view := f.m.View().Content
	if start, answer := strings.Index(view, slashDisplay(invocation, expanded)), strings.Index(view, "Done."); start < 0 || answer < start {
		t.Error("terminal did not show the skill invocation before the reply")
	}

	putFile(t, path, "Updated ($ARGUMENTS) body.\n")
	f.typeDraft("/guide")
	f.key(tea.KeyPressMsg{Code: tea.KeyEscape})
	f.turn("")
	user = f.checkRecord("/guide", "Updated () body.\n")
	if user.Text != "Updated () body.\n" {
		t.Errorf("updated body without arguments = %q", user.Text)
	}
	f.checkRequest(user.Text)

	f.submit("/missing-skill")
	view = f.m.View().Content
	if !strings.Contains(view, "warn:") || !strings.Contains(view, "missing-skill") {
		t.Fatal("terminal did not warn about the missing skill")
	}
	f.checkUserCount(2)
	f.key(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	f.turn("ordinary input")
	f.checkRequest("ordinary input")
	f.checkUserCount(3)

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f.resumePrevious()
	f.checkDisplay(invocation, expanded)
	f.checkDisplay("/guide", "Updated () body.\n")
	if !strings.Contains(f.m.View().Content, "ordinary input") {
		t.Error("resumed transcript omitted ordinary input")
	}
}

func TestSlashSkillInputCap(t *testing.T) {
	f := startSlashSkills(t, false)
	project := filepath.Join(f.workspace, ".mu", "skills")
	capTokens := config.InputCap(f.a.CurrentSession().Wq)
	body := strings.Repeat("Expanded skill line.\n", capTokens/4)
	putStartupSkill(t, project, "large", body+"Final argument: $ARGUMENTS\n")
	const invocation = "/large ready"
	expanded := body + "Final argument: ready\n"
	f.turn(invocation)
	user := f.checkRecord(invocation, expanded)
	f.checkRequest(user.Text)
	if user.ArtifactID == "" || user.Truncation == "" || user.Text == expanded ||
		utf8.RuneCountInString(user.Text) > capTokens || !strings.Contains(user.Text, "@"+user.ArtifactID) {
		t.Fatalf("oversized expansion did not enter the log as a capped preview with retrieval details: %.200q", user.Text)
	}
	path := filepath.Join(f.workspace, ".mu", "sessions", f.a.CurrentSession().ID, "artifacts", user.ArtifactID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != expanded {
		t.Error("artifact does not contain the full expanded input")
	}
	view := f.m.View().Content
	if !strings.Contains(view, "cut:") || !strings.Contains(view, "@"+user.ArtifactID) {
		t.Errorf("live transcript lacks the input cut notice for @%s", user.ArtifactID)
	}
}

type slashSkillFixture struct {
	t         *testing.T
	a         *agent.Agent
	m         tea.Model
	turns     chan turnRequest
	workspace string
}

func startSlashSkills(t *testing.T, userGuide bool) *slashSkillFixture {
	t.Helper()
	f := &slashSkillFixture{t: t, workspace: t.TempDir(), turns: make(chan turnRequest, 8)}
	server := newRouterFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"skill-test","default_generation_settings":{"n_ctx":24576}}`)
		case "/apply-template":
			renderHeadFixture(t, w, r, func(headRequest) int { return 3 })
		case "/tokenize":
			tokenizeSlashSkill(t, w, r)
		case "/v1/chat/completions":
			streamLifecycleFixture(t, w, r, f.turns)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	setStartupConfig(t, server.URL)
	if userGuide {
		root := filepath.Join(os.Getenv("HOME"), ".mu", "skills")
		putStartupSkill(t, root, "guide", "---\ndescription: User description\n---\nUser guide $ARGUMENTS.\n")
	}
	a, info, skills, err := activateTestInteractive(t.Context(), f.workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := a.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	f.a = a
	f.m, _ = ui.New(a, info, skills).Update(tea.WindowSizeMsg{Width: 140, Height: 45})
	return f
}

func tokenizeSlashSkill(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var req struct {
		Content string `json:"content"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	type token struct {
		Text string `json:"piece"`
		ID   int    `json:"id"`
	}
	var pieces []token
	for _, r := range req.Content {
		pieces = append(pieces, token{Text: string(r), ID: int(r)})
	}
	data, err := json.Marshal(struct {
		Tokens []token `json:"tokens"`
	}{Tokens: pieces})
	if err != nil {
		t.Error(err)
		http.Error(w, "encode tokens", http.StatusInternalServerError)
		return
	}
	writeResponse(t, w, "application/json", string(data))
}

func (f *slashSkillFixture) key(key tea.KeyPressMsg) tea.Cmd {
	f.t.Helper()
	var cmd tea.Cmd
	f.m, cmd = f.m.Update(key)
	return cmd
}

func (f *slashSkillFixture) typeDraft(input string) {
	f.t.Helper()
	for _, char := range input {
		if cmd := f.key(tea.KeyPressMsg{Code: char, Text: string(char)}); cmd != nil {
			f.applyCommand(runSlashCommand(cmd))
		}
	}
}

func (f *slashSkillFixture) submit(input string) {
	f.t.Helper()
	f.typeDraft(input)
	if cmd := f.key(tea.KeyPressMsg{Code: tea.KeyEnter}); cmd != nil {
		f.applyCommand(runSlashCommand(cmd))
	}
}

func runSlashCommand(cmd tea.Cmd) <-chan tea.Msg {
	result := make(chan tea.Msg, 1)
	go func() { result <- cmd() }()
	return result
}

func (f *slashSkillFixture) applyCommand(result <-chan tea.Msg) {
	f.t.Helper()
	select {
	case msg := <-result:
		if batch, ok := msg.(tea.BatchMsg); ok {
			// The fixture drives the submission effect directly. The timer only repaints.
			f.applyCommand(runSlashCommand(batch[0]))
			return
		}
		var next tea.Cmd
		f.m, next = f.m.Update(msg)
		if next != nil {
			f.applyCommand(runSlashCommand(next))
		}
	case <-time.After(5 * time.Second):
		f.t.Fatal("terminal command did not complete")
	}
}

func (f *slashSkillFixture) turn(input string) {
	f.t.Helper()
	f.submit(input)
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case event := <-f.a.Events():
			f.m, _ = f.m.Update(event)
			if done, ok := event.(agent.Done); ok {
				if done.Reason != agent.ModelFinished {
					f.t.Fatalf("turn stopped with %q, want %q", done.Reason, agent.ModelFinished)
				}
				return
			}
		case <-timeout.C:
			f.t.Fatalf("turn for %q did not finish", input)
		}
	}
}

func (f *slashSkillFixture) checkRequest(text string) turnRequest {
	f.t.Helper()
	select {
	case req := <-f.turns:
		last := req.Messages[len(req.Messages)-1]
		if last.Role != core.RoleUser || last.Content != text {
			f.t.Errorf("model got a different input from the user record: %.200q", last.Content)
		}
		return req
	default:
		f.t.Fatal("model received no turn request")
		return turnRequest{}
	}
}

func (f *slashSkillFixture) checkRecord(invocation, expanded string) *core.User {
	f.t.Helper()
	var user *core.User
	for _, event := range f.a.CurrentSession().Events {
		if record, ok := event.(*core.User); ok {
			user = record
		}
	}
	if user == nil {
		f.t.Fatal("session contains no user record")
	}
	if want := slashDisplay(invocation, expanded); user.Display != want {
		f.t.Errorf("logged user display = %q, want %q", user.Display, want)
	}
	f.checkDisplay(invocation, expanded)
	return user
}

func (f *slashSkillFixture) checkUserCount(want int) {
	f.t.Helper()
	count := 0
	for _, event := range f.a.CurrentSession().Events {
		if _, ok := event.(*core.User); ok {
			count++
		}
	}
	if count != want {
		f.t.Errorf("total user records = %d, want %d", count, want)
	}
}

func (f *slashSkillFixture) checkDisplay(invocation, expanded string) {
	f.t.Helper()
	view := f.m.View().Content
	want := slashDisplay(invocation, expanded)
	if strings.Count(view, want) != 1 {
		f.t.Errorf("transcript lacks a single user display %q", want)
	}
	if first, _, _ := strings.Cut(expanded, "\n"); strings.Contains(view, first) {
		f.t.Error("transcript exposed expanded skill text")
	}
}

func slashDisplay(invocation, expanded string) string {
	return fmt.Sprintf("%s · %d tok", invocation, utf8.RuneCountInString(expanded))
}

func (f *slashSkillFixture) resumePrevious() {
	f.t.Helper()
	id := f.a.CurrentSession().ID
	f.submit("/new ")
	if f.a.CurrentSession().ID == id {
		f.t.Fatal("/new did not create a fresh session")
	}
	f.submit("/resume ")
	f.key(tea.KeyPressMsg{Code: tea.KeyDown})
	cmd := f.key(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		f.t.Fatal("session picker did not schedule resume")
	}
	result := runSlashCommand(cmd)
	ask := f.readResumeAsk(result)
	f.m, _ = f.m.Update(ask)
	f.key(tea.KeyPressMsg{Code: 'y', Text: "y"})
	f.applyCommand(result)
	if f.a.CurrentSession().ID != id {
		f.t.Fatal("resume did not restore the original session")
	}
}

func (f *slashSkillFixture) readResumeAsk(result <-chan tea.Msg) agent.Ask {
	f.t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case event := <-f.a.Events():
			if ask, ok := event.(agent.Ask); ok {
				return ask
			}
			f.m, _ = f.m.Update(event)
		case <-result:
			f.t.Fatal("resume finished before asking for confirmation")
		case <-timeout.C:
			f.t.Fatal("resume did not ask for confirmation")
		}
	}
}
