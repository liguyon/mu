package ui

import (
	"slices"
	"strings"
	"unicode"

	"github.com/liguyon/mu/internal/skill"
)

type completion struct {
	prefix         string
	names, matches []string
	selected       int
	dismissed      bool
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
	if menu.names == nil {
		menu.names = skill.BuiltinNames()
		for _, name := range m.completableSkills() {
			if name != "" && !strings.ContainsFunc(name, unicode.IsSpace) {
				menu.names = append(menu.names, name)
			}
		}
		slices.Sort(menu.names)
		menu.names = slices.Compact(menu.names)
	}
	menu.prefix, menu.selected, menu.dismissed = draft, 0, false
	menu.matches = menu.matches[:0]
	for _, name := range menu.names {
		if strings.HasPrefix(name, draft[1:]) {
			menu.matches = append(menu.matches, name)
		}
	}
}

func (m *model) completableSkills() []string {
	if m.footer.info.SkillNames == nil {
		return nil
	}
	names, err := m.footer.info.SkillNames()
	if err != nil {
		return nil
	}
	return names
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
		m.input.insert("/" + menu.matches[menu.selected] + " ")
	case "esc":
		menu.dismissed = true
	}
	return true
}
