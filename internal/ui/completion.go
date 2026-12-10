package ui

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/liguyon/mu/internal/skill"
)

type completion struct {
	prefix           string
	entries, matches []skill.Entry
	selected         int
	dismissed        bool
}

func (m *model) refreshCompletion() {
	menu := &m.completion
	draft := string(m.input.text)
	if !strings.HasPrefix(draft, "/") || strings.ContainsFunc(draft, unicode.IsSpace) {
		*menu = completion{}
		return
	}
	if draft == menu.prefix {
		return
	}
	if menu.entries == nil {
		menu.entries = skill.BuiltinEntries()
		for _, entry := range m.completableSkills() {
			if entry.Name != "" && !strings.ContainsFunc(entry.Name, unicode.IsSpace) {
				menu.entries = append(menu.entries, entry)
			}
		}
		slices.SortStableFunc(menu.entries, func(a, b skill.Entry) int {
			return cmp.Compare(a.Name, b.Name)
		})
		menu.entries = slices.CompactFunc(menu.entries, func(a, b skill.Entry) bool {
			return a.Name == b.Name
		})
	}
	menu.prefix, menu.selected, menu.dismissed = draft, 0, false
	menu.matches = menu.matches[:0]
	for _, entry := range menu.entries {
		if strings.HasPrefix(entry.Name, draft[1:]) {
			menu.matches = append(menu.matches, entry)
		}
	}
}

func (m *model) completableSkills() []skill.Entry {
	if load := m.footer.info.SkillEntries; load != nil {
		entries, err := load()
		if err != nil {
			return nil
		}
		return entries
	}
	if load := m.footer.info.SkillNames; load != nil {
		names, err := load()
		if err != nil {
			return nil
		}
		entries := make([]skill.Entry, len(names))
		for i, name := range names {
			entries[i].Name = name
		}
		return entries
	}
	return nil
}

func (m *model) onCompletionKey(key string) bool {
	menu := &m.completion
	if menu.dismissed || len(menu.matches) == 0 {
		return false
	}
	switch key {
	case "up", "down", "tab", "enter", "esc":
		if len(m.inputLayout().completions) == 0 {
			return false
		}
	default:
		return false
	}
	switch key {
	case "up":
		menu.selected = max(0, menu.selected-1)
	case "down":
		menu.selected = min(len(menu.matches)-1, menu.selected+1)
	case "tab", "enter":
		m.input = editor{}
		m.input.insert("/" + menu.matches[menu.selected].Name + " ")
	case "esc":
		menu.dismissed = true
	}
	return true
}
