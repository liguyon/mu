package tool

import (
	"go/scanner"
	"go/token"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func readOutline(path string, content []byte) []string {
	const inputLimit = 1 << 20
	const outputLimit = 4096
	const rowLimit = 80
	if len(content) > inputLimit || !strings.EqualFold(filepath.Ext(path), ".go") {
		return nil
	}
	rows, ok := outlineGo(content)
	if !ok {
		return nil
	}
	size := 0
	for i, row := range rows {
		rows[i] = shortenOutlineRow(row)
		size += len(rows[i]) + 1
		if i >= rowLimit || size > outputLimit {
			return append(rows[:i], "[More declarations omitted.]")
		}
	}
	return rows
}

func truncateUTF8(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	value = value[:limit]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func shortenOutlineRow(row string) string {
	const limit = 350
	if len(row) <= limit {
		return row
	}
	budget := limit - len("…")
	rangePrefix, signature, ok := strings.Cut(row, "   ")
	if !ok {
		return truncateUTF8(row, budget) + "…"
	}
	prefixSize := len(rangePrefix) + len("   ")
	file := token.NewFileSet().AddFile("", -1, len(signature))
	var tokens scanner.Scanner
	tokens.Init(file, []byte(signature), nil, 0)
	cut := prefixSize
	for {
		pos, kind, _ := tokens.Scan()
		if offset := prefixSize + file.Offset(pos); offset <= budget {
			cut = offset
		} else {
			break
		}
		if kind == token.EOF {
			break
		}
	}
	return strings.TrimSpace(row[:cut]) + "…"
}
