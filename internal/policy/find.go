package policy

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

func allowFind(words []*syntax.Word) bool {
	args, ok := literalArgs(words)
	if !ok {
		return false
	}
	atStart, expression := true, false
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if atStart && hasOption("-H -L -P --", arg) {
			continue
		}
		atStart = false
		if !expression && arg != "" && !strings.HasPrefix(arg, "-") &&
			!hasOption("! ( ) ,", arg) {
			continue
		}
		expression = true
		// Once the expression begins, every token must be a known
		// predicate, operator, or a required argument to a predicate.
		switch arg {
		case "!", "(", ")", ",", "-a", "-and", "-o", "-or", "-not",
			"-depth", "-follow", "-mount", "-xdev", "-daystart",
			"-empty", "-false", "-true", "-readable", "-writable", "-executable",
			"-print", "-print0", "-ls", "-prune", "-quit":
		case "-name", "-iname", "-path", "-ipath", "-wholename", "-iwholename",
			"-regex", "-iregex", "-regextype", "-lname", "-ilname", "-type", "-xtype",
			"-mindepth", "-maxdepth", "-size", "-perm", "-uid", "-gid", "-user", "-group",
			"-atime", "-ctime", "-mtime", "-amin", "-cmin", "-mmin", "-newer", "-printf":
			if len(args) == 0 || !findPredicateValue(arg, args[0]) {
				return false
			}
			args = args[1:]
		default:
			return false
		}
	}
	return true
}

func findPredicateValue(predicate, value string) bool {
	if !strings.HasPrefix(value, "-") {
		return true
	}
	return hasOption("-perm -size -atime -ctime -mtime -amin -cmin -mmin", predicate)
}
