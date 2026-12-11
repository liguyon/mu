package policy

import (
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

var sedPrintRange = regexp.MustCompile(`^[1-9][0-9]*,[1-9][0-9]*p$`)

func allowSed(words []*syntax.Word) bool {
	args, ok := literalArgs(words)
	if !ok || len(args) < 2 || args[0] != "-n" || !sedPrintRange.MatchString(args[1]) {
		return false
	}

	files := args[2:]
	hasSeparator := len(files) > 0 && files[0] == "--"
	if hasSeparator {
		files = files[1:]
	}
	for _, file := range files {
		if file == "" || (!hasSeparator && file != "-" && strings.HasPrefix(file, "-")) {
			return false
		}
	}
	return true
}
