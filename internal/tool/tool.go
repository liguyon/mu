// Package tool defines the workspace tool runner.
package tool

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/liguyon/mu/internal/core"
)

const (
	readTool  = "read"
	editTool  = "edit"
	writeTool = "write"
	bashTool  = "bash"
	grepTool  = "grep"
	globTool  = "glob"

	pathArg      = "path"
	startLineArg = "start_line"
	endLineArg   = "end_line"
	oldStringArg = "old_string"
	newStringArg = "new_string"
	contentArg   = "content"
	commandArg   = "command"
	timeoutArg   = "timeout_ms"
	patternArg   = "pattern"

	jsonString  = "string"
	jsonInteger = "integer"
	jsonBoolean = "boolean"
)

// Resolver maps a bare artifact ID to its path. An unresolved ID returns "".
type Resolver interface {
	ArtifactPath(id string) string
}

type skillResolver interface {
	ReadSkill(name, resource string) (directory, body string, err error)
}

// Runner exposes the tools for one workspace.
type Runner struct {
	rootErr   error
	resolver  Resolver
	root      string
	selection Selection
	mutations sync.Mutex
}

// New constructs a tool runner. A nil resolver disables artifact aliases.
func New(root string, resolver Resolver) *Runner {
	return NewSelected(root, resolver, AllSelection())
}

// NewSelected constructs a runner with the selected tools.
func NewSelected(root string, resolver Resolver, selection Selection) *Runner {
	absolute, err := filepath.Abs(root)
	return &Runner{root: absolute, rootErr: err, resolver: resolver, selection: selection}
}

// Describe returns a one-line transcript label without executing the call.
func (r *Runner) Describe(call core.ToolCall) string {
	return Describe(r.root, call)
}

// Describe formats the key arguments for a transcript call row.
func Describe(root string, call core.ToolCall) string {
	name := oneLine(call.Name)
	if name == "" {
		return "unknown tool"
	}
	args, err := parseArguments(call.Arguments)
	if err != nil {
		return name
	}
	if name == bashTool {
		command, commandErr := args.text(commandArg)
		if commandErr != nil {
			return name
		}
		return oneLine(name + " " + command)
	}
	if name == grepTool || name == globTool {
		return describeSearch(root, name, args)
	}
	if name != readTool && name != editTool && name != writeTool {
		return name
	}
	path, err := args.text(pathArg)
	if err != nil || path == "" {
		return name
	}
	label := name + " " + filepath.Clean(path)
	if relative, err := workspacePath(root, path); err == nil {
		label = name + " " + filepath.Clean(relative)
	}
	if name == readTool {
		label += args.describeBounds()
	}
	return oneLine(label)
}

// Run executes one tool call and returns its raw result and transcript summary.
func (r *Runner) Run(ctx context.Context, call core.ToolCall) core.ToolOutput {
	entry, lookupErr := r.lookup(call.Name)
	if lookupErr != nil {
		return failure(lookupErr.Error())
	}
	args, err := parseArguments(call.Arguments)
	if err != nil {
		return failure(call.Name + " failed because the arguments contain invalid JSON or are not an object. Provide a JSON object.")
	}
	return entry.handler(r, ctx, call.Name, args)
}

func (r *Runner) runBash(ctx context.Context, _ string, args arguments) core.ToolOutput {
	return r.bash(ctx, args)
}

func (r *Runner) runPath(_ context.Context, name string, args arguments) core.ToolOutput {
	path, err := args.text(pathArg)
	if err != nil {
		return argumentFailure(name, err)
	}
	if path == "" {
		return failure(name + " failed because path is empty. Provide a workspace path.")
	}
	if strings.HasPrefix(path, skillPrefix) {
		return r.runSkillAlias(name, path, args)
	}
	return r.runFile(name, path, args)
}

type arguments map[string]jsontext.Value

func parseArguments(raw string) (arguments, error) {
	var args arguments
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, err
	}
	if args == nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	return args, nil
}

func (a arguments) text(name string) (string, error) {
	raw, ok := a[name]
	if !ok {
		return "", fmt.Errorf("%s is required. Provide %s", name, name)
	}
	if raw.Kind() != '"' {
		return "", fmt.Errorf("%s must be a string. Provide a JSON string", name)
	}
	var value string
	err := json.Unmarshal(raw, &value)
	return value, err
}

func (a arguments) positiveInt(name string, maximum int64) (int64, error) {
	raw, ok := a[name]
	if !ok {
		return 0, nil
	}
	value, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || value < 1 || value > maximum {
		return 0, fmt.Errorf("%s is out of range or is not an integer. Provide a positive integer up to %d", name, maximum)
	}
	return value, nil
}

func (a arguments) describeBounds() string {
	start, err := a.positiveInt(startLineArg, maxLine)
	if err != nil {
		return ""
	}
	end, err := a.positiveInt(endLineArg, maxLine)
	if err != nil {
		return ""
	}
	switch {
	case end != 0:
		return fmt.Sprintf(" %d-%d", max(1, start), end)
	case start != 0:
		return fmt.Sprintf(" %d-EOF", start)
	default:
		return ""
	}
}

func argumentFailure(name string, err error) core.ToolOutput {
	return failure(fmt.Sprintf("%s failed because %v.", name, err))
}

func failure(message string) core.ToolOutput {
	message = oneLine(message)
	return core.ToolOutput{Kind: core.ToolOutputOther, Raw: message, Summary: message, IsError: true}
}

func oneLine(text string) string {
	return strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}
