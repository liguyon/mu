package tool

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/liguyon/mu/internal/core"
)

// Repair returns a call with mechanically corrected arguments and notes about the changes.
func (r *Runner) Repair(call core.ToolCall) (core.ToolCall, []string, error) {
	schemas := r.Schemas()
	for _, schema := range schemas {
		if schema.Name == call.Name {
			return r.repairKnown(call, schema)
		}
	}
	names := make([]string, 0, len(schemas))
	for _, schema := range schemas {
		names = append(names, schema.Name)
	}
	return call, nil, fmt.Errorf("unknown tool %q. Use one of %s", call.Name, strings.Join(names, ", "))
}

func (r *Runner) repairKnown(call core.ToolCall, schema core.ToolSchema) (core.ToolCall, []string, error) {
	repaired, notes, err := r.repairArguments(call.Arguments, schema)
	if err != nil {
		expected, marshalErr := json.Marshal(schema.Parameters, json.Deterministic(true))
		if marshalErr != nil {
			return call, nil, fmt.Errorf("%s failed because %w. Provide a JSON object matching the registered parameter schema %v", call.Name, err, schema.Parameters)
		}
		return call, nil, fmt.Errorf("%s failed because %w. Provide a JSON object matching the parameter schema %s", call.Name, err, expected)
	}
	call.Arguments = repaired
	return call, notes, nil
}

func (r *Runner) repairArguments(raw string, schema core.ToolSchema) (string, []string, error) {
	args, notes, err := repairJSON(raw)
	if err != nil {
		return "", nil, err
	}
	required, hasRequired := schema.Parameters["required"].([]string)
	properties, hasProperties := schema.Parameters["properties"].(map[string]property)
	if !hasRequired || !hasProperties {
		return "", nil, errors.New("the registered parameter schema is invalid")
	}
	for _, name := range required {
		if _, ok := args[name]; !ok {
			return "", nil, fmt.Errorf("%q is required", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		prop, allowed := properties[name]
		if !allowed {
			delete(args, name)
			notes = append(notes, fmt.Sprintf("Removed unknown field %q", name))
			continue
		}
		value, note, valueErr := repairValue(name, args[name], prop.Type)
		if valueErr != nil {
			return "", nil, valueErr
		}
		args[name] = value
		if note != "" {
			notes = append(notes, note)
		}
	}
	pathNote, err := r.repairPath(schema.Name, args)
	if err != nil {
		return "", nil, err
	}
	if pathNote != "" {
		notes = append(notes, pathNote)
	}
	if len(notes) == 0 {
		return raw, nil, nil
	}
	encoded, err := json.Marshal(args, json.Deterministic(true))
	return string(encoded), notes, err
}

func repairJSON(raw string) (arguments, []string, error) {
	args, err := parseArguments(raw)
	if err == nil {
		return args, nil, nil
	}
	if !errors.Is(err, jsontext.ErrDuplicateName) {
		fixed, notes := repairSyntax(raw)
		if len(notes) != 0 {
			args, err = parseArguments(fixed)
			if err == nil {
				return args, notes, nil
			}
		}
	}
	if errors.Is(err, jsontext.ErrDuplicateName) {
		return nil, nil, errors.New("the JSON arguments contain a duplicate key")
	}
	return nil, nil, errors.New("the arguments must be a valid JSON object")
}

func repairValue(name string, raw jsontext.Value, kind string) (jsontext.Value, string, error) {
	if kind == jsonString && raw.Kind() == '"' {
		return raw, "", nil
	}
	value := string(raw)
	quoted := raw.Kind() == '"'
	if quoted && (kind == jsonInteger || kind == jsonBoolean) {
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, "", err
		}
	}
	fixed, ok := repairScalar(value, kind)
	if !ok {
		return nil, "", fmt.Errorf("%q must be a JSON %s", name, kind)
	}
	if !quoted {
		return raw, "", nil
	}
	return jsontext.Value(fixed), fmt.Sprintf("Converted %q to %s", name, kind), nil
}

func repairScalar(value, kind string) (string, bool) {
	switch kind {
	case jsonInteger:
		n, err := strconv.ParseInt(value, 10, 64)
		return strconv.FormatInt(n, 10), err == nil
	case jsonBoolean:
		return value, value == "true" || value == "false"
	default:
		return "", false
	}
}

func (r *Runner) repairPath(name string, args arguments) (string, error) {
	if _, ok := args[pathArg]; !ok {
		return "", nil
	}
	path, err := args.text(pathArg)
	if err != nil {
		return "", err
	}
	if name == readTool && isReadAlias(path) {
		return "", nil
	}
	if (name == editTool || name == writeTool) && strings.HasPrefix(path, skillPrefix) {
		return "", readOnlySkillAlias(path)
	}
	if path == "" {
		return "", errors.New("path is empty. Use a workspace path")
	}
	if r.rootErr != nil {
		return "", errors.New("the workspace path is invalid. Set a valid workspace root")
	}
	relative, err := workspacePath(r.root, path)
	if err != nil {
		return "", fmt.Errorf("%w. Use a path inside the workspace", err)
	}
	normalized := normalizeRepairPath(name, relative)
	separator := string(filepath.Separator)
	if normalized == ".." || strings.HasPrefix(normalized, ".."+separator) {
		return "", fmt.Errorf("%w. Use a path inside the workspace", errOutside)
	}
	if normalized == path {
		return "", nil
	}
	args[pathArg], err = json.Marshal(normalized)
	return fmt.Sprintf("Normalized %q from %q to %q", pathArg, path, normalized), err
}

func normalizeRepairPath(name, path string) string {
	separator := string(filepath.Separator)
	for strings.HasPrefix(path, "."+separator) {
		path = strings.TrimLeft(path[2:], separator)
	}
	if path == "" {
		return "."
	}
	if filepath.VolumeName(path) != "" || (name == readTool && isReadAlias(path)) ||
		((name == editTool || name == writeTool) && strings.HasPrefix(path, skillPrefix)) {
		return "." + separator + path
	}
	return path
}

func isReadAlias(path string) bool {
	return isArtifact(path) || strings.HasPrefix(path, skillPrefix)
}
