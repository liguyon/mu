package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type editor struct {
	text   []rune
	cursor int
}

func (e *editor) insert(text string) {
	runes := []rune(text)
	e.text = slices.Insert(e.text, e.cursor, runes...)
	e.cursor += len(runes)
}

func (e *editor) onKey(key tea.KeyPressMsg) {
	switch key.Keystroke() {
	case "left":
		e.cursor = max(0, e.cursor-1)
	case "right":
		e.cursor = min(len(e.text), e.cursor+1)
	case "home":
		e.cursor = e.lineStart()
	case "end":
		e.cursor = e.lineEnd()
	case "up":
		e.moveUp()
	case "down":
		e.moveDown()
	case "backspace":
		if e.cursor > 0 {
			e.text = slices.Delete(e.text, e.cursor-1, e.cursor)
			e.cursor--
		}
	case "delete":
		if e.cursor < len(e.text) {
			e.text = slices.Delete(e.text, e.cursor, e.cursor+1)
		}
	default:
		if key.Text != "" && key.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
			e.insert(key.Text)
		}
	}
}

func (e *editor) moveUp() {
	start := e.lineStart()
	if start > 0 {
		previous := e.startAt(start - 1)
		e.cursor = min(previous+e.cursor-start, start-1)
	}
}

func (e *editor) moveDown() {
	end := e.lineEnd()
	if end < len(e.text) {
		next := end + 1
		e.cursor = min(next+e.cursor-e.lineStart(), e.endFrom(next))
	}
}

func (e *editor) lineStart() int {
	return e.startAt(e.cursor)
}

func (e *editor) startAt(pos int) int {
	for pos > 0 && e.text[pos-1] != '\n' {
		pos--
	}
	return pos
}

func (e *editor) lineEnd() int {
	return e.endFrom(e.cursor)
}

func (e *editor) endFrom(start int) int {
	if offset := slices.Index(e.text[start:], '\n'); offset >= 0 {
		return start + offset
	}
	return len(e.text)
}

func (e *editor) view(prefix string, width, maxRows int) ([]string, *tea.Cursor) {
	if maxRows < 1 {
		return nil, nil
	}
	prefix = ansi.Truncate(prefix, width-1, "")
	text := prefix + terminalText(string(e.text))
	before := prefix + terminalText(string(e.text[:e.cursor]))
	// A trailing cell gives the cursor a row even at an exact wrap boundary.
	lines := strings.Split(ansi.Hardwrap(text+" ", width, true), "\n")
	cursorLines := strings.Split(ansi.Hardwrap(before+" ", width, true), "\n")
	row := min(len(cursorLines)-1, len(lines)-1)
	col := min(ansi.StringWidth(cursorLines[len(cursorLines)-1])-1, width-1)
	start := max(0, row-maxRows+1)
	end := min(len(lines), start+maxRows)
	return lines[start:end], tea.NewCursor(col, row-start)
}
