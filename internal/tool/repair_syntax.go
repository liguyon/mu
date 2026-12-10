package tool

import "strings"

func repairSyntax(raw string) (string, []string) {
	var fixed strings.Builder
	var notes []string
	var singleQuotes, literalNewlines, trailingCommas bool
	for i := 0; i < len(raw); i++ {
		switch {
		case raw[i] == '"' || raw[i] == '\'':
			singleQuotes = singleQuotes || raw[i] == '\''
			end, newline := repairString(&fixed, raw, i)
			literalNewlines = literalNewlines || newline
			i = end
		case raw[i] == ',' && isTrailingComma(raw, i):
			trailingCommas = true
		default:
			fixed.WriteByte(raw[i])
		}
	}
	if singleQuotes {
		notes = append(notes, "Converted single-quoted JSON strings")
	}
	if literalNewlines {
		notes = append(notes, "Escaped literal newlines in JSON strings")
	}
	if trailingCommas {
		notes = append(notes, "Removed trailing JSON commas")
	}
	return fixed.String(), notes
}

func isTrailingComma(raw string, i int) bool {
	const space = " \t\r\n"
	before := strings.TrimRight(raw[:i], space)
	after := strings.TrimLeft(raw[i+1:], space)
	return before != "" && !strings.ContainsRune("{[:,", rune(before[len(before)-1])) &&
		after != "" && (after[0] == '}' || after[0] == ']')
}

// repairString copies JSON escapes verbatim, translating only the quoting
// and actual line breaks. The strict parser validates the resulting string.
func repairString(fixed *strings.Builder, raw string, start int) (int, bool) {
	quote := raw[start]
	fixed.WriteByte('"')
	newline := false
	for i := start + 1; i < len(raw); i++ {
		switch raw[i] {
		case quote:
			fixed.WriteByte('"')
			return i, newline
		case '\\':
			if i+1 < len(raw) && quote == '\'' && raw[i+1] == '\'' {
				fixed.WriteByte('\'')
				i++
			} else {
				fixed.WriteByte('\\')
				if i+1 < len(raw) {
					i++
					fixed.WriteByte(raw[i])
				}
			}
		case '"':
			fixed.WriteString(`\"`)
		case '\n':
			fixed.WriteString(`\n`)
			newline = true
		case '\r':
			fixed.WriteString(`\r`)
			newline = true
		default:
			fixed.WriteByte(raw[i])
		}
	}
	return len(raw), newline
}
