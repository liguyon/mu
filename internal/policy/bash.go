package policy

import (
	"errors"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

type rules struct {
	defaults map[string]bool
	exact    [][]string
}

func loadRules(defaults, additions []string) (rules, bool) {
	r := rules{defaults: make(map[string]bool)}
	for _, entry := range defaults {
		if _, ok := defaultOptions[entry]; ok {
			r.defaults[entry] = true
			continue
		}
		if !r.addExact(entry) {
			return rules{}, false
		}
	}
	for _, entry := range additions {
		if !r.addExact(entry) {
			return rules{}, false
		}
	}
	return r, true
}

func (r *rules) addExact(entry string) bool {
	file, err := parse(entry)
	if err != nil {
		return false
	}
	argv, ok := simpleArgs(file)
	if !ok {
		return false
	}
	r.exact = append(r.exact, argv)
	return true
}

func simpleArgs(file *syntax.File) ([]string, bool) {
	if len(file.Stmts) != 1 {
		return nil, false
	}
	stmt := file.Stmts[0]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || stmt.Negated || stmt.Background || len(stmt.Redirs) > 0 || len(call.Assigns) > 0 {
		return nil, false
	}
	argv, ok := literalArgs(call.Args)
	if !ok || len(argv) == 0 || argv[0] == "" {
		return nil, false
	}
	return argv, true
}

func parse(command string) (*syntax.File, error) {
	if strings.ContainsRune(command, 0) {
		return nil, errors.New("command contains a null byte")
	}
	return syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
}

func (r *rules) allow(file *syntax.File, workspace string) bool {
	var git, ripgrep, exact, sawCall bool
	for node := range syntax.Preorder(file) {
		if !safeNode(node) {
			return false
		}
		if call, ok := node.(*syntax.CallExpr); ok {
			kind, ok := r.match(call)
			if !ok {
				return false
			}
			sawCall = true
			git = git || kind == "git"
			ripgrep = ripgrep || kind == "rg"
			exact = exact || kind == ""
		}
	}
	// Exact rules can authorize commands that change the shell or the workspace.
	// The helper checks apply to defaults running in the original environment.
	return sawCall && (!exact || (!git && !ripgrep)) && helpersDisabled(workspace, git, ripgrep)
}

func safeNode(node syntax.Node) bool {
	switch node := node.(type) {
	case *syntax.Stmt:
		switch node.Cmd.(type) {
		case *syntax.CallExpr, *syntax.BinaryCmd, *syntax.Block, *syntax.Subshell, *syntax.IfClause:
			return true
		default:
			return false
		}
	case *syntax.Redirect:
		return safeRedirect(node)
	case *syntax.CmdSubst:
		return !node.TempFile && !node.ReplyVar
	}
	return true
}

func (r *rules) match(call *syntax.CallExpr) (string, bool) {
	if len(call.Assigns) > 0 || len(call.Args) == 0 {
		return "", false
	}
	args := call.Args
	if len(r.exact) > 0 {
		if argv, ok := literalArgs(args); ok && slices.ContainsFunc(r.exact, func(exact []string) bool {
			return slices.Equal(argv, exact)
		}) {
			return "", true
		}
	}
	name, ok := literalWord(args[0])
	if !ok || name == "" {
		return "", false
	}
	key := name
	firstOperand := 1
	if name == "git" && len(args) > 1 {
		if subcommand, ok := literalWord(args[1]); ok {
			key += " " + subcommand
			firstOperand++
		}
	}
	if !strings.ContainsRune(name, ' ') && r.defaults[key] && defaultOptions[key].allow(args[firstOperand:]) {
		return name, true
	}
	return "", false
}

func literalArgs(words []*syntax.Word) ([]string, bool) {
	args := make([]string, 0, len(words))
	for _, word := range words {
		arg, ok := literalWord(word)
		if !ok {
			return nil, false
		}
		args = append(args, arg)
	}
	return args, true
}

func literalWord(word *syntax.Word) (string, bool) {
	if word == nil || !safeWord(word, false) {
		return "", false
	}
	// A nil config uses shared mutable state in expand.Fields.
	fields, err := expand.Fields(&expand.Config{}, word)
	if err != nil || len(fields) != 1 {
		return "", false
	}
	return fields[0], true
}

// safeWord accepts static words and, for operands, shell expansions that
// cannot evaluate shell code apart from substitutions visited by the walk.
func safeWord(word *syntax.Word, operand bool) bool {
	for i, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.Lit:
			if !operand && ((i == 0 && strings.HasPrefix(part.Value, "~")) || unquotedExpansion(part.Value)) {
				return false
			}
		case *syntax.SglQuoted:
			if part.Dollar {
				return false
			}
		case *syntax.DblQuoted:
			if part.Dollar || !safeQuotedParts(part.Parts, operand) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func safeQuotedParts(parts []syntax.WordPart, operand bool) bool {
	for _, part := range parts {
		switch part.(type) {
		case *syntax.Lit:
		case *syntax.CmdSubst:
			if !operand {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func unquotedExpansion(value string) bool {
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			i++
		case '*', '?', '[', '{', '}':
			return true
		case '=', ':':
			// Bash can expand a tilde in an assignment-shaped argument.
			if i+1 < len(value) && value[i+1] == '~' {
				return true
			}
		}
	}
	return false
}

func safeRedirect(redirect *syntax.Redirect) bool {
	if redirect.N != nil && !descriptor(redirect.N.Value) {
		return false
	}
	target, ok := literalWord(redirect.Word)
	if !ok {
		return false
	}
	switch redirect.Op {
	case syntax.DplIn, syntax.DplOut:
		return target == "-" || descriptor(strings.TrimSuffix(target, "-")) ||
			(redirect.Op == syntax.DplOut && redirect.N == nil && target == "/dev/null")
	case syntax.RdrIn, syntax.RdrOut, syntax.AppOut, syntax.RdrInOut, syntax.RdrClob, syntax.RdrAll, syntax.AppAll:
		return target == "/dev/null"
	case syntax.Hdoc, syntax.DashHdoc, syntax.WordHdoc,
		syntax.AppClob, syntax.RdrAllClob, syntax.AppAllClob:
		return false
	}
	return false
}

func descriptor(value string) bool {
	return value != "" && strings.Trim(value, "0123456789") == ""
}
