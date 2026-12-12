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
	mutations sync.Mutex
}

// New constructs a tool runner. A nil resolver disables artifact aliases.
func New(root string, resolver Resolver) *Runner {
	absolute, err := filepath.Abs(root)
	return &Runner{root: absolute, rootErr: err, resolver: resolver}
}

// Schemas reports the available tools and their argument schemas.
func (*Runner) Schemas() []core.ToolSchema {
	path := property{jsonString, "Workspace-relative path or absolute path inside the workspace."}
	directory := property{jsonString, "Workspace directory to search. Defaults to the workspace root."}
	return []core.ToolSchema{
		schema(readTool, "Read numbered lines from a file, artifact, or skill.", []string{pathArg}, map[string]property{
			pathArg:      {jsonString, path.Description + " Also accepts @a1 for an artifact, skill:<name> for a skill body, or skill:<name>/<path> for a declared skill resource."},
			startLineArg: {jsonInteger, "First source line to return, one-based. Defaults to the start."},
			endLineArg:   {jsonInteger, "Last source line to return, inclusive. Defaults to the end."},
		}),
		schema(editTool, "Replace an exact match or a unique whole-line match with equivalent whitespace.", []string{pathArg, oldStringArg, newStringArg}, map[string]property{
			pathArg:      path,
			oldStringArg: {jsonString, "Nonempty text that matches once. Exact matches take priority."},
			newStringArg: {jsonString, "Replacement text. Use an empty string to delete the match."},
		}),
		schema(writeTool, "Create or completely replace a file under an existing directory.", []string{pathArg, contentArg}, map[string]property{
			pathArg:    path,
			contentArg: {jsonString, "Full file contents. An empty string creates an empty file."},
		}),
		schema(bashTool, "Run a Bash command in the workspace.", []string{commandArg}, map[string]property{
			commandArg: {jsonString, "Command to execute with Bash."},
			timeoutArg: {jsonInteger, "Positive timeout in milliseconds. Defaults to 30000."},
		}),
		schema(grepTool, "Find lines matching a regular expression in workspace files, up to 100 matches.", []string{patternArg}, map[string]property{
			patternArg: {jsonString, "Nonempty Go regular expression, matched against each source line."},
			pathArg:    directory,
		}),
		schema(globTool, "List workspace files. Omit pattern to list files at any depth.", []string{}, map[string]property{
			patternArg: {jsonString, "Go filepath.Match pattern relative to the selected directory. * and ** both stay within one path segment."},
			pathArg:    directory,
		}),
	}
}

type property struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

func schema(name, description string, required []string, properties map[string]property) core.ToolSchema {
	return core.ToolSchema{Name: name, Description: description, Parameters: map[string]any{
		"type": "object", "properties": properties, "required": required,
	}}
}

// Describe returns a one-line transcript label without executing the call.
func (r *Runner) Describe(call core.ToolCall) string {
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
		return r.describeSearch(name, args)
	}
	if name != readTool && name != editTool && name != writeTool {
		return name
	}
	path, err := args.text(pathArg)
	if err != nil || path == "" {
		return name
	}
	label := name + " " + filepath.Clean(path)
	if relative, err := workspacePath(r.root, path); err == nil {
		label = name + " " + filepath.Clean(relative)
	}
	if name == readTool {
		label += args.describeBounds()
	}
	return oneLine(label)
}

// Run executes one tool call and returns its raw result and transcript summary.
func (r *Runner) Run(ctx context.Context, call core.ToolCall) core.ToolOutput {
	switch call.Name {
	case readTool, editTool, writeTool, bashTool, grepTool, globTool:
	default:
		return failure(fmt.Sprintf("Unknown tool %q. Use read, edit, write, bash, grep, or glob.", call.Name))
	}
	args, err := parseArguments(call.Arguments)
	if err != nil {
		return failure(call.Name + " failed because the arguments contain invalid JSON or are not an object. Provide a JSON object.")
	}
	if call.Name == bashTool {
		return r.bash(ctx, args)
	}
	if call.Name == grepTool || call.Name == globTool {
		return r.runSearch(ctx, call.Name, args)
	}
	path, err := args.text(pathArg)
	if err != nil {
		return argumentFailure(call.Name, err)
	}
	if path == "" {
		return failure(call.Name + " failed because path is empty. Provide a workspace path.")
	}
	if strings.HasPrefix(path, skillPrefix) {
		return r.runSkillAlias(call.Name, path, args)
	}
	return r.runFile(call.Name, path, args)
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
