package ui

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/skill"
)

type completion struct {
	pending   *completionLookup
	prefix    string
	entries   []skill.Entry
	matches   []skill.Entry
	selected  int
	navigated bool
	dismissed bool
}

type completionLookup struct {
	prefix string
}

type completionResult struct {
	err     error
	lookup  *completionLookup
	entries []skill.Entry
}

func (m *model) refreshCompletion() tea.Cmd {
	draft := string(m.input.text)
	if !strings.HasPrefix(draft, "/") || strings.ContainsFunc(draft, unicode.IsSpace) {
		m.completion = completion{}
		return nil
	}
	if draft == m.completion.prefix {
		return nil
	}
	m.completion = completion{
		prefix:  draft,
		entries: m.completion.entries,
		matches: matchCompletions(draft, m.completion.entries),
	}
	source := m.skills
	if source == nil {
		return nil
	}
	ctx := m.ctx
	lookup := &completionLookup{prefix: draft}
	m.completion.pending = lookup
	return func() tea.Msg {
		if ctx.Err() != nil {
			return nil
		}
		entries, err := source.SkillEntries()
		return completionResult{lookup: lookup, entries: entries, err: err}
	}
}

func matchCompletions(draft string, entries []skill.Entry) []skill.Entry {
	var matches []skill.Entry
	for _, group := range [][]skill.Entry{skill.BuiltinEntries(), entries} {
		for _, entry := range group {
			if entry.Name != "" && strings.HasPrefix(entry.Name, draft[1:]) && !strings.ContainsFunc(entry.Name, unicode.IsSpace) {
				matches = append(matches, entry)
			}
		}
	}
	slices.SortStableFunc(matches, func(a, b skill.Entry) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return slices.CompactFunc(matches, func(a, b skill.Entry) bool {
		return a.Name == b.Name
	})
}

func (m *model) finishCompletion(result completionResult) {
	menu := &m.completion
	if !m.isEditing() || result.lookup != menu.pending || result.lookup == nil {
		return
	}
	menu.pending = nil
	if result.err != nil {
		m.transcript.warn(result.err)
		return
	}
	var selectedName string
	if menu.navigated && len(menu.matches) > 0 {
		selectedName = menu.matches[menu.selected].Name
	}
	menu.entries = result.entries
	menu.matches = matchCompletions(result.lookup.prefix, menu.entries)
	menu.selected = max(0, slices.IndexFunc(menu.matches, func(entry skill.Entry) bool {
		return entry.Name == selectedName
	}))
}

func (m *model) onCompletionKey(key string) bool {
	menu := &m.completion
	if key == "esc" && menu.pending != nil {
		menu.pending = nil
		menu.dismissed = true
		return true
	}
	if menu.dismissed || len(menu.matches) == 0 {
		return false
	}
	switch key {
	case "up", "down", "tab", "enter", "esc":
		if m.geometry().completionRows == 0 {
			return false
		}
	default:
		return false
	}
	switch key {
	case "up":
		menu.selected = max(0, menu.selected-1)
		menu.navigated = true
	case "down":
		menu.selected = min(len(menu.matches)-1, menu.selected+1)
		menu.navigated = true
	case "tab", "enter":
		m.input = editor{}
		m.input.insert("/" + menu.matches[menu.selected].Name + " ")
	case "esc":
		menu.dismissed = true
	}
	return true
}
