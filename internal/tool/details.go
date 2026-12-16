package tool

import (
	"encoding/json/v2"
	"maps"
	"path/filepath"
	"slices"

	"github.com/liguyon/mu/internal/core"
)

// CallDetails contains the decoded fields needed to present a recorded call.
type CallDetails struct {
	Target       string
	ArgumentText string
	Command      string
	Path         string
	OldString    string
	NewString    string
	Content      string
	RawArguments string
	Extra        []CallArgument
}

// CallArgument is an argument without a dedicated approval preview field.
type CallArgument struct {
	Name  string
	Value string
}

// DecodeCallDetails uses the recorded arguments and workspace for both
// transcript labels and approval previews.
func DecodeCallDetails(workspace string, call core.ToolCall) CallDetails {
	args, err := parseArguments(call.Arguments)
	if err != nil {
		return CallDetails{ArgumentText: call.Arguments, RawArguments: call.Arguments}
	}
	var details CallDetails
	if len(args) == 0 {
		details.RawArguments = call.Arguments
	}
	path, _ := args.text(pathArg)
	targetPath := ""
	if path != "" {
		if relative, err := workspacePath(workspace, path); err == nil {
			path = relative
		}
		targetPath = filepath.Clean(path)
	}
	switch call.Name {
	case bashTool:
		command, err := args.text(commandArg)
		details.Target = command
		if err != nil {
			details.ArgumentText = call.Arguments
		}
		details.Command = args.take(commandArg)
	case readTool:
		if targetPath != "" {
			details.Target = oneLine(targetPath + args.describeBounds())
		}
	case editTool:
		details.Target = oneLine(targetPath)
		details.Path = args.take(pathArg)
		details.OldString = args.take(oldStringArg)
		details.NewString = args.take(newStringArg)
	case writeTool:
		details.Target = oneLine(targetPath)
		details.Path = args.take(pathArg)
		details.Content = args.take(contentArg)
	case grepTool, globTool:
		pattern, _ := args.text(patternArg)
		details.Target = oneLine(pattern + " " + targetPath)
	}
	if call.Name != bashTool && details.Target == "" {
		details.ArgumentText = call.Arguments
	}
	for _, key := range slices.Sorted(maps.Keys(args)) {
		details.Extra = append(details.Extra, CallArgument{Name: key, Value: args.take(key)})
	}
	return details
}

func (a arguments) take(key string) string {
	raw := a[key]
	delete(a, key)
	if raw.Kind() == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err == nil {
			return value
		}
	}
	return string(raw)
}
