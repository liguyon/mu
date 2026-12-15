package ui

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// terminalText keeps terminal controls inert and visible in file and command previews.
func terminalText(text string) string {
	var out strings.Builder
	for _, r := range text {
		if r == '\n' || !unicode.IsControl(r) {
			out.WriteRune(r)
		} else {
			escaped := strconv.QuoteRune(r)
			out.WriteString(escaped[1 : len(escaped)-1])
		}
	}
	return out.String()
}

func fitLine(text string, width int) string {
	text, _, _ = strings.Cut(text, "\n")
	return ansi.Truncate(text, width, "…")
}

type promptAction struct {
	key, label string
}

func actionChoices(width int, actions ...promptAction) string {
	labels := make([]string, 0, len(actions))
	var compact, keys strings.Builder
	for _, action := range actions {
		shortcut := "[" + action.key + "]"
		labels = append(labels, shortcut+" "+action.label)
		compact.WriteString(shortcut)
		keys.WriteString(action.key)
	}
	if full := strings.Join(labels, " · "); ansi.StringWidth(full) <= width {
		return full
	}
	if compact.Len() <= width {
		return compact.String()
	}
	return keys.String()
}

func wrapPreview(text string, width int) []string {
	text = terminalText(text)
	if width == 1 {
		// Spell out wide graphemes when the terminal cannot display them.
		var narrow strings.Builder
		for text != "" {
			cluster, cells := ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
			if cells > width {
				quoted := strconv.QuoteToASCII(cluster)
				narrow.WriteString(quoted[1 : len(quoted)-1])
			} else {
				narrow.WriteString(cluster)
			}
			text = text[len(cluster):]
		}
		text = narrow.String()
	}
	return strings.Split(ansi.Hardwrap(text, width, true), "\n")
}
