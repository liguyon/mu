package tool

import (
	"strconv"
	"strings"
)

type editLine struct {
	indent string
	text   string
	ending string
	start  int
	length int
}

func editLines(content string) []editLine {
	var lines []editLine
	offset := 0
	for raw := range strings.Lines(content) {
		body := searchLine(raw)
		text := strings.TrimRight(body, " \t")
		unindented := strings.TrimLeft(text, " \t")
		lines = append(lines, editLine{
			indent: text[:len(text)-len(unindented)], text: unindented,
			ending: raw[len(body):], start: offset, length: len(body),
		})
		offset += len(raw)
	}
	return lines
}

type indentationShift struct {
	add    string
	remove string
}

type whitespaceMatch struct {
	shift    indentationShift
	fallback string
	lines    []editLine
	start    int
	end      int
}

func matchWhitespace(content, old string) (whitespaceMatch, []string) {
	file, target := editLines(content), editLines(old)
	includeEnding := target[len(target)-1].ending != ""
	var first whitespaceMatch
	var lineNumbers []string
	for i := 0; i+len(target) <= len(file); i++ {
		window := file[i : i+len(target)]
		last := window[len(window)-1]
		if includeEnding && last.ending == "" {
			continue
		}
		shift, ok := matchIndentation(window, target)
		if !ok {
			continue
		}
		if len(lineNumbers) == 0 {
			first = whitespaceMatch{
				lines: window, shift: shift, start: window[0].start, end: last.start + last.length,
				fallback: "\n",
			}
			if i > 0 {
				first.fallback = file[i-1].ending
			}
			if includeEnding {
				first.end += len(last.ending)
			}
		}
		lineNumbers = append(lineNumbers, strconv.Itoa(i+1))
	}
	return first, lineNumbers
}

func matchIndentation(file, target []editLine) (indentationShift, bool) {
	var shift indentationShift
	haveShift := false
	for i, line := range target {
		if line.text != file[i].text {
			return indentationShift{}, false
		}
		if line.text == "" {
			continue
		}
		current, ok := compareIndentation(file[i].indent, line.indent)
		if !ok || (haveShift && current != shift) {
			return indentationShift{}, false
		}
		shift, haveShift = current, true
	}
	return shift, true
}

func compareIndentation(file, target string) (indentationShift, bool) {
	if added, ok := strings.CutSuffix(file, target); ok {
		return indentationShift{add: added}, true
	}
	if removed, ok := strings.CutSuffix(target, file); ok {
		return indentationShift{remove: removed}, true
	}
	return indentationShift{}, false
}

func (m whitespaceMatch) replacement(text string) string {
	var result strings.Builder
	ending := m.fallback
	i := 0
	for raw := range strings.Lines(text) {
		body := searchLine(raw)
		if i < len(m.lines) && m.lines[i].ending != "" {
			ending = m.lines[i].ending
		}
		result.WriteString(m.shift.apply(body))
		if len(body) != len(raw) {
			result.WriteString(ending)
		}
		i++
	}
	return result.String()
}

func (shift indentationShift) apply(line string) string {
	if strings.Trim(line, " \t") == "" {
		return line
	}
	// A replacement line can start closer to the margin than the removed
	// prefix. Remove the available matching indentation up to that margin.
	i := 0
	for i < len(shift.remove) && i < len(line) && line[i] == shift.remove[i] {
		i++
	}
	return shift.add + line[i:]
}
