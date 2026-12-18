package tool

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/liguyon/mu/internal/core"
)

// Built-in tool names used by the catalog and approval rules.
const (
	ReadTool  = "read"
	EditTool  = "edit"
	WriteTool = "write"
	BashTool  = "bash"
	GrepTool  = "grep"
	GlobTool  = "glob"
)

type catalogEntry struct {
	handler func(*Runner, context.Context, string, arguments) core.ToolOutput
	schema  catalogSchema
}

var catalog = builtins()

func builtins() []catalogEntry {
	path := property{jsonString, "Workspace-relative path or absolute path inside the workspace."}
	directory := property{jsonString, "Workspace directory to search. Defaults to the workspace root."}
	return []catalogEntry{
		{schema: schema(ReadTool, "Read numbered lines from a file, artifact, or skill. Large unbounded workspace reads may show an outline. Set start_line and end_line to read source in ranges.", []string{pathArg}, map[string]property{
			pathArg:      {jsonString, path.Description + " Also accepts @a1 for an artifact, skill:<name> for a skill body, or skill:<name>/<path> for a declared skill resource."},
			startLineArg: {jsonInteger, "First source line to return, one-based. Defaults to the start."},
			endLineArg:   {jsonInteger, "Last source line to return, inclusive. Defaults to the end."},
		}), handler: (*Runner).runPath},
		{schema: schema(EditTool, "Replace an exact match or a unique whole-line match with equivalent whitespace.", []string{pathArg, oldStringArg, newStringArg}, map[string]property{
			pathArg:      path,
			oldStringArg: {jsonString, "Nonempty text that matches once. Exact matches take priority."},
			newStringArg: {jsonString, "Replacement text. Use an empty string to delete the match."},
		}), handler: (*Runner).runPath},
		{schema: schema(WriteTool, "Create or completely replace a file under an existing directory.", []string{pathArg, contentArg}, map[string]property{
			pathArg:    path,
			contentArg: {jsonString, "Full file contents. An empty string creates an empty file."},
		}), handler: (*Runner).runPath},
		{schema: schema(BashTool, "Run a Bash command in the workspace.", []string{commandArg}, map[string]property{
			commandArg: {jsonString, "Command to execute with Bash."},
			timeoutArg: {jsonInteger, "Positive timeout in milliseconds. Defaults to 30000."},
		}), handler: (*Runner).runBash},
		{schema: schema(GrepTool, "Find lines matching a regular expression in workspace files, up to 100 matches.", []string{patternArg}, map[string]property{
			patternArg: {jsonString, "Nonempty Go regular expression, matched against each source line."},
			pathArg:    directory,
		}), handler: (*Runner).runSearch},
		{schema: schema(GlobTool, "List workspace files. Omit pattern to list files at any depth.", []string{}, map[string]property{
			patternArg: {jsonString, "Pattern relative to the selected directory. A whole ** segment matches across directories. Use **/SKILL.md to find SKILL.md at any depth or internal/** to list files under internal. Other segments use Go filepath.Match syntax."},
			pathArg:    directory,
		}), handler: (*Runner).runSearch},
	}
}

type property struct {
	Type        string `json:"type"`
	Description string `json:"description"`
}

type catalogSchema struct {
	properties  map[string]property
	name        string
	description string
	required    []string
}

func schema(name, description string, required []string, properties map[string]property) catalogSchema {
	return catalogSchema{name: name, description: description, required: required, properties: properties}
}

func (s catalogSchema) parameters() map[string]any {
	return map[string]any{
		"type": "object", "properties": s.properties, "required": s.required,
	}
}

// Selection is an immutable ordered set of tools. Its zero value enables no tools.
type Selection struct {
	entries []catalogEntry
}

// ParseSelection parses a fresh tool selection and orders it by the catalog.
func ParseSelection(list string) (Selection, error) {
	switch list {
	case "all":
		return AllSelection(), nil
	case "none":
		return Selection{}, nil
	}
	names := strings.Split(list, ",")
	for _, name := range names {
		switch {
		case name == "":
			return Selection{}, errors.New("empty tool name")
		case name != strings.TrimSpace(name):
			return Selection{}, fmt.Errorf("whitespace around tool name %q", name)
		case name == "all" || name == "none":
			return Selection{}, fmt.Errorf("%q must be used alone", name)
		}
	}
	selection, err := SelectionFromNames(names)
	if err != nil {
		return Selection{}, err
	}
	return selection.CatalogOrder(), nil
}

// AllSelection enables every built-in tool in catalog order.
func AllSelection() Selection {
	return Selection{entries: catalog}
}

// Names returns the enabled tools in selection order.
func (s Selection) Names() []string {
	names := make([]string, len(s.entries))
	for i, entry := range s.entries {
		names[i] = entry.schema.name
	}
	return names
}

// CatalogOrder returns the same tools ordered for a fresh head.
func (s Selection) CatalogOrder() Selection {
	entries := slices.Clone(s.entries)
	slices.SortFunc(entries, func(a, b catalogEntry) int {
		return toolIndex(catalog, a.schema.name) - toolIndex(catalog, b.schema.name)
	})
	return Selection{entries: entries}
}

// SelectionFromNames binds recorded tool names in their supplied order.
func SelectionFromNames(names []string) (Selection, error) {
	entries := make([]catalogEntry, 0, len(names))
	for _, name := range names {
		index := toolIndex(catalog, name)
		if index < 0 {
			return Selection{}, fmt.Errorf("unknown tool %q", name)
		}
		if toolIndex(entries, name) >= 0 {
			return Selection{}, fmt.Errorf("duplicate tool %q", name)
		}
		entries = append(entries, catalog[index])
	}
	return Selection{entries: entries}, nil
}

func toolIndex(entries []catalogEntry, name string) int {
	return slices.IndexFunc(entries, func(entry catalogEntry) bool {
		return entry.schema.name == name
	})
}

// Schemas reports independent copies of the enabled tool schemas in bound order.
func (r *Runner) Schemas() []core.ToolSchema {
	schemas := make([]core.ToolSchema, 0, len(r.selection.entries))
	for _, entry := range r.selection.entries {
		s := entry.schema
		s.properties = maps.Clone(s.properties)
		s.required = slices.Clone(s.required)
		schemas = append(schemas, core.ToolSchema{Name: s.name, Description: s.description, Parameters: s.parameters()})
	}
	return schemas
}

func (r *Runner) lookup(name string) (catalogEntry, error) {
	entries := r.selection.entries
	if index := toolIndex(entries, name); index >= 0 {
		return entries[index], nil
	}
	reason := "unknown tool"
	if toolIndex(catalog, name) >= 0 {
		reason = "disabled tool"
	}
	if len(entries) == 0 {
		return catalogEntry{}, fmt.Errorf("%s %q. No tools are enabled", reason, name)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.schema.name)
	}
	return catalogEntry{}, fmt.Errorf("%s %q. Use one of %s", reason, name, strings.Join(names, ", "))
}
