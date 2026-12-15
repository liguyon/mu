// Package skill discovers workspace and user skills.
package skill

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

// Entry is the name and description of a skill or built-in command.
type Entry struct {
	Name        string
	Description string
}

// Body is a current winning skill body, regardless of whether it is indexed.
type Body struct {
	Name string
	Text string
}

// Registry locates skills for discovery and live reads.
type Registry struct {
	roots []string
}

// New creates a registry for a workspace and an explicit user skills directory.
func New(workspace, userSkillsDir string) *Registry {
	roots := []string{filepath.Join(workspace, ".mu", "skills")}
	if userSkillsDir != "" {
		roots = append(roots, userSkillsDir)
	}
	return &Registry{roots: roots}
}

const skillFile = "SKILL.md"

type definition struct {
	description string
	body        string
	resources   []string
	index       bool
}

type discovered struct {
	name string
	path string
	definition
}

// Scan returns the current index entries and nonfatal collision diagnostics.
func (r *Registry) Scan() ([]Entry, []string, error) {
	winners, diagnostics, err := r.winners()
	if err != nil {
		return nil, diagnostics, err
	}

	var entries []Entry
	for _, name := range slices.Sorted(maps.Keys(winners)) {
		if winner := winners[name]; winner.index {
			entries = append(entries, Entry{Name: name, Description: winner.description})
		}
	}
	return entries, diagnostics, nil
}

// Bodies returns current winning skill bodies in name order, including
// definitions excluded from the model index.
func (r *Registry) Bodies() ([]Body, error) {
	winners, _, err := r.winners()
	if err != nil {
		return nil, err
	}
	bodies := make([]Body, 0, len(winners))
	for _, name := range slices.Sorted(maps.Keys(winners)) {
		bodies = append(bodies, Body{Name: name, Text: winners[name].body})
	}
	return bodies, nil
}

// Entries returns current winning skill metadata in name order, including unindexed skills.
func (r *Registry) Entries() ([]Entry, error) {
	winners, _, err := r.winners()
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, 0, len(winners))
	for _, name := range slices.Sorted(maps.Keys(winners)) {
		entries = append(entries, Entry{Name: name, Description: winners[name].description})
	}
	return entries, nil
}

func (r *Registry) winners() (map[string]discovered, []string, error) {
	winners := make(map[string]discovered)
	var diagnostics []string
	for _, directory := range r.roots {
		skills, err := scanRoot(directory)
		if err != nil {
			return nil, diagnostics, err
		}
		for _, found := range skills {
			name := found.name
			switch winner, exists := winners[name]; {
			case reserved(name):
				diagnostics = append(diagnostics, fmt.Sprintf("skill %q at %s is shadowed by built-in /%s", name, found.path, name))
			case exists:
				diagnostics = append(diagnostics, fmt.Sprintf("skill %q at %s is shadowed by %s", name, found.path, winner.path))
			default:
				winners[name] = found
			}
		}
	}
	return winners, diagnostics, nil
}

func scanRoot(directory string) ([]discovered, error) {
	root, err := os.OpenRoot(directory)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close() //nolint:errcheck // Root.Close always returns nil.

	children, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("list skills in %s: %w", directory, err)
	}
	var skills []discovered
	for _, child := range children {
		name := child.Name()
		if !validName(name) || (!child.IsDir() && child.Type()&os.ModeSymlink == 0) {
			continue
		}
		found, err := load(root, name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		skills = append(skills, found)
	}
	return skills, nil
}

// SkillBody loads the current body and directory for a skill name.
func (r *Registry) SkillBody(name string) (directory, body string, err error) {
	return r.ReadSkill(name, "")
}

// ReadSkill reads the winning skill's body or a declared resource within it.
func (r *Registry) ReadSkill(name, resource string) (directory, body string, err error) {
	if !validName(name) {
		return "", "", fmt.Errorf("invalid skill name %q: use a single directory name", name)
	}
	if reserved(name) {
		return "", "", fmt.Errorf("%q is reserved for a built-in command", name)
	}
	if resource != "" {
		path, err := resourcePath(resource)
		if err != nil {
			return "", "", err
		}
		resource = path
	}
	for _, directory := range r.roots {
		found, text, err := lookup(directory, name, resource)
		// Once a skill wins, a missing resource must not fall through.
		if found.path == "" && errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", "", err
		}
		return filepath.Dir(found.path), text, nil
	}
	return "", "", fmt.Errorf("skill %q does not exist: check for %s in %s", name, filepath.Join(name, skillFile), strings.Join(r.roots, " or "))
}

func lookup(directory, name, resource string) (discovered, string, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return discovered{}, "", err
	}
	defer root.Close() //nolint:errcheck // Root.Close always returns nil.
	if resource == "" {
		found, loadErr := load(root, name)
		return found, found.body, loadErr
	}

	// Read the manifest and resource through the same skill directory handle.
	dir, err := root.OpenRoot(name)
	if err != nil {
		if info, statErr := root.Stat(name); statErr == nil && !info.IsDir() {
			return discovered{}, "", os.ErrNotExist
		}
		return discovered{}, "", err
	}
	defer dir.Close() //nolint:errcheck // Root.Close always returns nil.
	found, err := load(dir, ".")
	if err != nil {
		return discovered{}, "", err
	}
	if !slices.Contains(found.resources, resource) {
		return found, "", fmt.Errorf("resource %q is not declared by skill %q", resource, name)
	}
	content, err := readResource(dir, resource)
	return found, content, err
}

func resourcePath(resource string) (string, error) {
	path, err := filepath.Localize(resource)
	if err != nil || resource == "." || strings.ContainsAny(resource, "\\\x00\r\n") {
		return "", fmt.Errorf("invalid skill resource path %q: use a slash-separated relative file path", resource)
	}
	return path, nil
}

func readResource(root *os.Root, path string) (string, error) {
	const maxBytes = 256 * 1024
	info, err := root.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("resource %q must be a regular file", path)
	}
	file, err := root.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close() //nolint:errcheck // Read-only file.
	info, err = file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("resource %q must be a regular file", path)
	}
	content, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return "", err
	}
	if len(content) > maxBytes {
		return "", fmt.Errorf("resource %q exceeds %d bytes", path, maxBytes)
	}
	if !utf8.Valid(content) || slices.Contains(content, 0) {
		return "", fmt.Errorf("resource %q must be UTF-8 text", path)
	}
	return string(content), nil
}

func validName(name string) bool {
	return name != "." && filepath.IsLocal(name) && !strings.ContainsAny(name, "/\\\x00")
}

// BuiltinEntries returns the names and descriptions of reserved slash commands.
func BuiltinEntries() []Entry {
	return []Entry{
		{Name: "new", Description: "Start a new session"},
		{Name: "quit", Description: "Quit mu"},
		{Name: "reload", Description: "Reload the session head"},
		{Name: "model", Description: "Choose a model"},
		{Name: "resume", Description: "Resume a session"},
		{Name: "fold", Description: "Fold eligible session history"},
		{Name: "fork", Description: "Fork before a user message"},
		{Name: "stats", Description: "Show token usage and session statistics"},
	}
}

func reserved(name string) bool {
	for _, entry := range BuiltinEntries() {
		if entry.Name == name {
			return true
		}
	}
	return false
}

func load(root *os.Root, name string) (discovered, error) {
	relative := filepath.Join(name, skillFile)
	path := filepath.Join(root.Name(), relative)
	info, err := root.Stat(relative)
	if err != nil {
		// A regular file in place of the skill directory has no SKILL.md.
		if parent, parentErr := root.Stat(name); parentErr == nil && !parent.IsDir() {
			return discovered{}, fmt.Errorf("%s: %w", path, os.ErrNotExist)
		}
		return discovered{}, fmt.Errorf("%s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return discovered{}, fmt.Errorf("%s: expected a regular file", path)
	}
	content, err := root.ReadFile(relative)
	if err != nil {
		return discovered{}, fmt.Errorf("%s: %w", path, err)
	}
	parsed, err := parse(string(content))
	if err != nil {
		return discovered{}, fmt.Errorf("%s: %w", path, err)
	}
	return discovered{name: name, path: path, definition: parsed}, nil
}

func parse(content string) (definition, error) {
	result := definition{body: content, index: true}
	first, rest, _ := strings.Cut(content, "\n")
	if strings.TrimSuffix(first, "\r") != "---" {
		return result, nil
	}

	offset := 0
	for line := range strings.Lines(rest) {
		if strings.TrimRight(line, "\r\n") == "---" {
			result.body = rest[offset+len(line):]
			err := parseMetadata(rest[:offset], &result)
			return result, err
		}
		offset += len(line)
	}
	return definition{}, errors.New("frontmatter is missing its closing --- delimiter")
}

func parseMetadata(frontmatter string, result *definition) error {
	decoder := yaml.NewDecoder(strings.NewReader(frontmatter))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("invalid frontmatter: %w", err)
	}
	if err := decoder.Decode(&yaml.Node{}); !errors.Is(err, io.EOF) {
		return errors.New("frontmatter must contain a single YAML mapping")
	}
	mapping := document.Content[0]
	if mapping.Kind != yaml.MappingNode {
		return errors.New("frontmatter must be a YAML mapping")
	}
	seen := make(map[string]bool)
	for pair := range slices.Chunk(mapping.Content, 2) {
		key, value := pair[0], pair[1]
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" {
			return errors.New("frontmatter keys must be strings")
		}
		if seen[key.Value] {
			return fmt.Errorf("frontmatter field %q is repeated", key.Value)
		}
		seen[key.Value] = true
		if err := setMetadata(result, key.Value, value); err != nil {
			return err
		}
	}
	return nil
}

func setMetadata(result *definition, key string, value *yaml.Node) error {
	if value.Kind == yaml.AliasNode {
		value = value.Alias
	}
	switch key {
	case "description":
		if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!str" {
			return errors.New("frontmatter description must be a string")
		}
		if strings.ContainsAny(value.Value, "\r\n\v\f\u0085\u2028\u2029") {
			return errors.New("frontmatter description must be a single line")
		}
		const maxDescription = 100
		if utf8.RuneCountInString(value.Value) > maxDescription {
			return fmt.Errorf("frontmatter description exceeds %d characters", maxDescription)
		}
		result.description = value.Value
	case "index":
		if value.Kind != yaml.ScalarNode || value.ShortTag() != "!!bool" {
			return errors.New("frontmatter index must be a boolean")
		}
		if err := value.Decode(&result.index); err != nil {
			return fmt.Errorf("invalid frontmatter index: %w", err)
		}
	case "resources":
		return setResources(result, value)
	}
	return nil
}

func setResources(result *definition, value *yaml.Node) error {
	if value.Kind != yaml.SequenceNode {
		return errors.New("frontmatter resources must be a list of relative file paths")
	}
	for _, entry := range value.Content {
		if entry.Kind != yaml.ScalarNode || entry.ShortTag() != "!!str" {
			return errors.New("frontmatter resource paths must be strings")
		}
		path, err := resourcePath(entry.Value)
		if err != nil {
			return err
		}
		result.resources = append(result.resources, path)
	}
	return nil
}
