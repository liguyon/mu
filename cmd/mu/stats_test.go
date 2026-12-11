package main

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/ui"
)

func TestStatsHeadAndLiveSkillBodies(t *testing.T) {
	f := startStats(t)
	wantHead := agent.HeadStats{
		Core: 11, Schemas: 42, UserContent: 13, Total: 66,
		Cap: config.HeadCap(config.MinimumWindow), UserAllowance: config.HeadCap(config.MinimumWindow) - 53,
	}
	report := checkStats(t, f.a, "")
	if report.Head != wantHead {
		t.Errorf("head = %+v, want %+v", report.Head, wantHead)
	}
	wantSchemas := []agent.TokenCost{
		{Name: "read", Tokens: 7}, {Name: "edit", Tokens: 7}, {Name: "write", Tokens: 7},
		{Name: "bash", Tokens: 7}, {Name: "grep", Tokens: 7}, {Name: "glob", Tokens: 7},
	}
	if !slices.Equal(report.Schemas, wantSchemas) {
		t.Errorf("schema costs = %+v, want %+v", report.Schemas, wantSchemas)
	}
	checkStatsCosts(t, report.SkillIndex, "guide", len("\nguide: Original"))
	if len(report.OversizedSkills) != 0 {
		t.Errorf("short skill bodies reported as oversized: %+v", report.OversizedSkills)
	}

	root := filepath.Join(f.workspace, ".mu", "skills")
	size := config.PerResultCap(config.MinimumWindow) + 1
	putStartupSkill(t, root, "guide", "---\ndescription: Much longer replacement\n---\n"+strings.Repeat("x", size))
	putStartupSkill(t, root, "hidden", "---\nindex: false\n---\n"+strings.Repeat("x", size+1))
	putStartupSkill(t, root, "border", "---\nindex: false\n---\n"+strings.Repeat("x", size-1))
	report = checkStats(t, f.a, "")
	checkStatsCosts(t, report.SkillIndex, "guide", len("\nguide: Original"))
	if got, want := report.OversizedSkills, []agent.TokenCost{
		{Name: "guide", Tokens: size}, {Name: "hidden", Tokens: size + 1},
	}; !slices.Equal(got, want) {
		t.Errorf("oversized bodies = %+v, want %+v", got, want)
	}
	if report.FoldCount != 0 || report.FoldExhausted || report.Path != nil {
		t.Errorf("fresh stats unexpectedly report a fold or file: %+v", report)
	}
	if got := len(f.a.CurrentSession().Events); got != 1 {
		t.Errorf("stats appended session records: got %d, want 1", got)
	}
}

func TestStatsResumedHistoryAndFold(t *testing.T) {
	f := startStats(t)
	id := createStatsHistory(t, f)
	ask, result := beginLifecycleConfirmation(t, f.a, func() (agent.SessionOutcome, error) { return f.a.Resume(t.Context(), id) })
	endLifecycleConfirmation(t, f.a, ask, result, true)
	before := f.a.CurrentSession()
	report := checkStats(t, f.a, "")
	if report.Wq != 24576 || report.FoldTrigger != config.FoldTrigger(24576) ||
		report.FoldCount != 1 || !report.FoldExhausted {
		t.Errorf("resumed window and fold status = %+v", report)
	}
	wantRoles := []core.Role{core.RoleUser, core.RoleAssistant, core.RoleTool}
	wantCounts := []int{120, 40, 4}
	if len(report.History) < len(wantCounts) {
		t.Fatalf("missing largest history items: %+v", report.History)
	}
	for i, count := range wantCounts {
		item := report.History[i]
		if item.Tokens != count || item.Role != wantRoles[i] || item.Label == "" {
			t.Errorf("history item %d = %+v, want an identified %s item of %d tokens", i, item, wantRoles[i], count)
		}
	}
	after := f.a.CurrentSession()
	if before.ID != after.ID || len(before.Events) != len(after.Events) {
		t.Error("stats changed the active session or appended records")
	}
}

const statsPath = "notes and plans.txt"
const statsFileContent = "école\nsecond line\n"
const statsFileTokens = 18

func TestStatsPath(t *testing.T) {
	f := startStats(t)
	putFile(t, filepath.Join(f.workspace, statsPath), statsFileContent)
	report := checkStats(t, f.a, statsPath)
	if report.Path == nil || *report.Path != (agent.TokenCost{Name: statsPath, Tokens: statsFileTokens}) {
		t.Errorf("file cost = %+v, want %s with %d tokens", report.Path, statsPath, statsFileTokens)
	}
	_, err := f.a.Stats(t.Context(), "missing.txt")
	checkLifecycleError(t, err, "missing.txt")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	putFile(t, outside, "outside the workspace")
	if linkErr := os.Symlink(outside, filepath.Join(f.workspace, "escape.txt")); linkErr != nil {
		t.Fatal(linkErr)
	}
	_, err = f.a.Stats(t.Context(), "escape.txt")
	checkLifecycleError(t, err, "escape.txt")
}

func TestStatsTerminal(t *testing.T) {
	f := startStats(t)
	putFile(t, filepath.Join(f.workspace, statsPath), statsFileContent)
	f.submit("/stats " + statsPath)
	view := f.m.View().Content
	if !statsRenderedAsSingleBlock(view) {
		t.Error("stats entries were not rendered in one transcript block")
	}
	for _, diagnostic := range []string{"head", "read", "guide", "fold"} {
		if !strings.Contains(strings.ToLower(view), strings.ToLower(diagnostic)) {
			t.Errorf("terminal stats report missing %q", diagnostic)
		}
	}
	if !slices.ContainsFunc(strings.Split(view, "\n"), func(line string) bool {
		return strings.Contains(line, statsPath) && strings.Contains(line, strconv.Itoa(statsFileTokens))
	}) {
		t.Errorf("terminal report did not show %s with %d tokens", statsPath, statsFileTokens)
	}

	f.typeDraft("/stats")
	f.key(tea.KeyPressMsg{Code: tea.KeyTab})
	f.submit("")
	got := strings.ReplaceAll(f.m.View().Content, ",", "")
	if !strings.Contains(got, strconv.Itoa(config.FoldTrigger(config.MinimumWindow))) ||
		!strings.Contains(got, strconv.Itoa(config.MinimumWindow)) {
		t.Error("bare /stats did not show the fold trigger and working window")
	}
	f.submit("/stats missing.txt")
	if !slices.ContainsFunc(strings.Split(f.m.View().Content, "\n"), func(line string) bool {
		return strings.Contains(line, "warn:") && strings.Contains(line, "missing.txt")
	}) {
		t.Error("missing file warning did not name the file")
	}
	if len(f.a.CurrentSession().Events) != 1 || len(f.turns) != 0 {
		t.Error("stats commands appended session records or generated a model reply")
	}
}

func statsRenderedAsSingleBlock(view string) bool {
	rows := strings.Split(view, "\n")
	for i, row := range rows {
		if strings.Contains(row, "head:") {
			return i+1 < len(rows) && strings.Contains(rows[i+1], "schema ")
		}
	}
	return false
}

func checkStats(t *testing.T, a *agent.Agent, path string) agent.StatsReport {
	t.Helper()
	report, err := a.Stats(t.Context(), path)
	if err != nil {
		t.Fatalf("Stats(%q): %v", path, err)
	}
	return report
}

func checkStatsCosts(t *testing.T, costs []agent.TokenCost, name string, tokens int) {
	t.Helper()
	if !slices.Equal(costs, []agent.TokenCost{{Name: name, Tokens: tokens}}) {
		t.Errorf("token costs = %+v, want %s with %d tokens", costs, name, tokens)
	}
}

func createStatsHistory(t *testing.T, f *slashSkillFixture) string {
	t.Helper()
	log, err := session.Create(f.workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeLifecycleLog(t, log) })
	current, ok := f.a.CurrentSession().Events[0].(*core.SessionStart)
	if !ok {
		t.Fatal("current session has no start record")
	}
	start := *current
	start.Wq, start.Ceiling = 24576, 24576
	for _, event := range []core.Event{
		&start,
		&core.User{Text: strings.Repeat("u", 120)},
		&core.Assistant{Content: strings.Repeat("a", 40), ToolCalls: []core.ToolCall{{ID: "big", Name: "read", Arguments: "{}"}}},
		&core.ToolResult{CallID: "big", Text: strings.Repeat("t", 500)},
		&core.Fold{Masks: []core.Mask{{CallID: "big", EventIndex: 3, Text: "mask"}}},
		&core.Trace{Kind: "warn", Text: "fold exhausted; 100 tokens of prompt room remain"},
	} {
		if err := log.Append(event); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	return filepath.Base(log.Directory())
}

func startStats(t *testing.T) *slashSkillFixture {
	t.Helper()
	f := &slashSkillFixture{t: t, workspace: t.TempDir(), turns: make(chan turnRequest, 1)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/props":
			writeResponse(t, w, "application/json", `{"model_alias":"stats-test","default_generation_settings":{"n_ctx":24576}}`)
		case "/apply-template":
			renderHeadFixture(t, w, r, statsRenderCount)
		case "/tokenize":
			tokenizeStatsFixture(t, w, r)
		case "/v1/chat/completions":
			streamLifecycleFixture(t, w, r, f.turns)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	setStartupConfig(t, server.URL)
	root := filepath.Join(f.workspace, ".mu", "skills")
	putStartupSkill(t, root, "guide", "---\ndescription: Original\n---\nRead this guide.")
	a, info, skills, err := startWithDiagnostics(t.Context(), f.workspace, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Close(); err != nil {
			t.Error(err)
		}
	})
	f.a = a
	f.m, _ = ui.New(a, info, skills).Update(tea.WindowSizeMsg{Width: 140, Height: 60})
	return f
}

func statsRenderCount(req headRequest) int {
	count := 11 + 7*len(req.Tools)
	if strings.Contains(req.Messages[0].Content, "guide: Original") {
		count += 13
	}
	return count + 19*(len(req.Messages)-1)
}

func tokenizeStatsFixture(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	var req struct {
		Content string `json:"content"`
	}
	if err := json.UnmarshalRead(r.Body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	count := utf8.RuneCountInString(req.Content)
	if rendered, ok := strings.CutPrefix(req.Content, "rendered:"); ok {
		number, err := strconv.Atoi(rendered)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		count = number
	}
	tokens := strings.TrimSuffix(strings.Repeat(`{"id":1,"piece":"x"},`, count), ",")
	writeResponse(t, w, "application/json", fmt.Sprintf(`{"tokens":[%s]}`, tokens))
}
