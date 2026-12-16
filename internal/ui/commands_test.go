package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/skill"
)

func TestBuiltinCompletionAndSubmission(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name      string
		result    string
		warning   string
		immediate bool
	}{
		{name: "new", result: "ui.sessionCommandResult"},
		{name: "quit", result: "tea.QuitMsg"},
		{name: "reload", result: "ui.sessionCommandResult"},
		{name: "model", immediate: true},
		{name: "resume", result: "ui.sessionPickerResult"},
		{name: "fold", warning: "folding is unavailable", immediate: true},
		{name: "fork", warning: "session commands are unavailable", immediate: true},
		{name: "stats", result: "ui.statsCommandResult"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newModel(t.Context(), historyAgent{}, FooterInfo{}, nil)
			m.completion.entries = []skill.Entry{{Name: tt.name, Description: "Conflicting skill"}}
			prompt := "/" + tt.name
			m.Update(tea.PasteMsg{Content: prompt})
			menu := m.completion
			if menu.skillsStart != 1 || len(menu.matches) != 1 || menu.matches[0].Description == "Conflicting skill" {
				t.Fatalf("completion did not prefer the built-in: %+v", menu)
			}
			cmd := historyKey(m, tea.KeyEnter, 0)
			if !tt.immediate {
				checkHistoryDraft(t, m, prompt+" ", len(prompt)+1)
				cmd = historyKey(m, tea.KeyEnter, 0)
			}
			if tt.result != "" {
				if cmd == nil {
					t.Fatalf("%s produced no command", prompt)
				}
				if got := fmt.Sprintf("%T", cmd()); got != tt.result {
					t.Errorf("%s result = %s, want %s", prompt, got, tt.result)
				}
			}
			if tt.name == "model" && m.modelStatus != "Model catalog is unavailable" {
				t.Errorf("model status = %q", m.modelStatus)
			}
			if tt.warning != "" && !strings.Contains(m.View().Content, tt.warning) {
				t.Errorf("%s did not show %q", prompt, tt.warning)
			}
		})
	}
}

func TestBuiltinArgumentWhitespace(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		input, name, args string
	}{
		{"  /quit\n", "quit", ""},
		{"/quit anything", "", ""},
		{"/resume\tanything", "", ""},
		{"/reload anything", "", ""},
		{"  /model\u2003\t model-id  ", "model", "model-id  "},
		{" /new\u2003 --tools read ", "new", " --tools read"},
		{"/fork\t message ", "fork", " message"},
		{"/fold\nextra", "fold", "extra"},
		{"/stats\t\n path  ", "stats", "path"},
		{"/stats\npath", "", ""},
	} {
		cmd, args := parseBuiltin(tt.input, strings.TrimSpace(tt.input))
		var name string
		if cmd != nil {
			name = cmd.entry.Name
		}
		if name != tt.name || args != tt.args {
			t.Errorf("%q matched %q with arguments %q, want %q with %q", tt.input, name, args, tt.name, tt.args)
		}
	}
}

func TestBuiltinStartupAvailability(t *testing.T) {
	t.Parallel()
	m := newModel(t.Context(), nil, FooterInfo{}, nil)
	m.startup = &startupState{}
	if cmd := historySubmit(m, "/new --tools read"); cmd != nil || !m.isEditing() {
		t.Fatal("new session ran before startup")
	}
	historyKey(m, 'c', tea.ModCtrl)
	historySubmit(m, "/model")
	if m.modelStatus != "Model catalog is unavailable" {
		t.Errorf("model command did not run during startup: %q", m.modelStatus)
	}
	historySubmit(m, "/quit")
	if !m.quitting {
		t.Fatal("Enter on /quit did not quit during startup")
	}
}
