package ui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

type editor struct {
	text   []rune
	cursor int
}

func (e *editor) insert(text string) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	runes := []rune(strings.ReplaceAll(text, "\r", "\n"))
	e.text = slices.Insert(e.text, e.cursor, runes...)
	e.placeAfter(e.cursor + len(runes))
}

func (e *editor) onKey(key tea.KeyPressMsg) {
	switch key.Keystroke() {
	case "left":
		e.cursor, _ = e.graphemeAt(e.cursor - 1)
	case "right":
		_, e.cursor = e.graphemeAt(e.cursor)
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
			start, _ := e.graphemeAt(e.cursor - 1)
			e.text = slices.Delete(e.text, start, e.cursor)
			e.placeAfter(start)
		}
	case "delete":
		if e.cursor < len(e.text) {
			_, end := e.graphemeAt(e.cursor)
			e.text = slices.Delete(e.text, e.cursor, end)
			e.placeAfter(e.cursor)
		}
	default:
		if key.Text != "" && key.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
			e.insert(key.Text)
		}
	}
}

// wordSpans yields half-open rune offsets for runs of non-whitespace graphemes.
func (e *editor) wordSpans(yield func(start, end int) bool) {
	clusters := graphemes.FromString(string(e.text))
	start, offset := -1, 0
	for clusters.Next() {
		cluster := clusters.Value()
		first, _ := utf8.DecodeRuneInString(cluster)
		if unicode.IsSpace(first) {
			if start >= 0 && !yield(start, offset) {
				return
			}
			start = -1
		} else if start < 0 {
			start = offset
		}
		offset += utf8.RuneCountInString(cluster)
	}
	if start >= 0 {
		yield(start, offset)
	}
}

func (e *editor) moveWordLeft() {
	destination := 0
	for start := range e.wordSpans {
		if start >= e.cursor {
			break
		}
		destination = start
	}
	e.cursor = destination
}

func (e *editor) moveWordRight() {
	for start := range e.wordSpans {
		if start > e.cursor {
			e.cursor = start
			return
		}
	}
	e.cursor = len(e.text)
}

func (e *editor) deleteWord() {
	start, end := e.cursor, e.cursor
	for wordStart, wordEnd := range e.wordSpans {
		if wordStart > e.cursor {
			break
		}
		start = wordStart
		if e.cursor < wordEnd {
			end = wordEnd
			break
		}
	}
	if start < end {
		e.text = slices.Delete(e.text, start, end)
		e.placeAfter(start)
	}
}

// graphemeAt returns the rune offsets surrounding the rune at pos.
func (e *editor) graphemeAt(pos int) (start, end int) {
	if pos < 0 || pos >= len(e.text) {
		boundary := min(max(pos, 0), len(e.text))
		return boundary, boundary
	}
	start = e.startAt(pos)
	clusters := graphemes.FromString(string(e.text[start:]))
	for clusters.Next() {
		end = start + utf8.RuneCountInString(clusters.Value())
		if pos < end {
			return start, end
		}
		start = end
	}
	return start, start
}

// Edits can join the clusters on either side of the insertion or deletion.
func (e *editor) placeAfter(pos int) {
	start, end := e.graphemeAt(pos)
	e.cursor = pos
	if start < pos {
		e.cursor = end
	}
}

func (e *editor) moveUp() {
	start := e.lineStart()
	if start > 0 {
		previous := e.startAt(start - 1)
		e.cursor, _ = e.graphemeAt(min(previous+e.cursor-start, start-1))
	}
}

func (e *editor) moveDown() {
	end := e.lineEnd()
	if end < len(e.text) {
		next := end + 1
		e.cursor, _ = e.graphemeAt(min(next+e.cursor-e.lineStart(), e.endFrom(next)))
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

type editorViewport struct {
	text                       string
	start, height, column, row int
}

func (e *editor) measure(prefix string, width, maxRows int) editorViewport {
	prefix = ansi.Truncate(prefix, width-1, "")
	text := prefix + terminalText(string(e.text))
	before := prefix + terminalText(string(e.text[:e.cursor]))
	// A trailing cell gives the cursor a row even at an exact wrap boundary.
	wrapped := ansi.Hardwrap(text+" ", width, true)
	cursorLines := ansi.Hardwrap(before+" ", width, true)
	total := strings.Count(wrapped, "\n") + 1
	row := min(strings.Count(cursorLines, "\n"), total-1)
	last := cursorLines[strings.LastIndexByte(cursorLines, '\n')+1:]
	column := max(0, min(ansi.StringWidth(last)-1, width-1))
	start := max(0, row-maxRows+1)
	return editorViewport{wrapped, start, min(total-start, maxRows), column, row - start}
}

func (e *editor) view(prefix string, width, height int) ([]string, *tea.Cursor) {
	v := e.measure(prefix, width, height)
	lines := strings.Split(v.text, "\n")
	return lines[v.start : v.start+v.height], tea.NewCursor(v.column, v.row)
}
