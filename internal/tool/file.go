package tool

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/liguyon/mu/internal/core"
)

const (
	maxLine     = math.MaxInt
	skillPrefix = "skill:"
)

var errOutside = errors.New("path is outside the workspace")

func (r *Runner) runFile(name, requestedPath string, args arguments) core.ToolOutput {
	label := name + " " + requestedPath
	path := requestedPath
	if name == ReadTool && isArtifact(path) {
		if r.resolver == nil {
			return fileCallFailure(label, "artifact lookup is disabled. Use a workspace path.")
		}
		path = r.resolver.ArtifactPath(path[1:])
		if path == "" {
			return fileCallFailure(label, "the artifact could not be resolved. Use an existing artifact.")
		}
	}
	if r.rootErr != nil {
		output := fileCallFailure(label, fmt.Sprintf("the workspace path is invalid (%v). Set a valid workspace root.", r.rootErr))
		output.Display = "the workspace path is invalid. Set a valid workspace root."
		return output
	}
	relative, err := workspacePath(r.root, path)
	if err != nil {
		return fileFailure(label, err)
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		output := fileCallFailure(label, fmt.Sprintf("the workspace could not be opened (%v). Check the workspace root.", err))
		output.Display = "the workspace could not be opened. Check the workspace root."
		return output
	}
	defer root.Close() //nolint:errcheck // Root.Close always returns nil.

	if name != ReadTool {
		r.mutations.Lock()
		defer r.mutations.Unlock()
	}
	resolved, info, err := resolveFile(root, relative, name == WriteTool)
	if err != nil {
		return fileFailure(label, err)
	}
	switch name {
	case ReadTool:
		retrieval := filepath.Clean(relative)
		if hasParentComponent(relative) {
			retrieval = resolved
		}
		if strings.HasPrefix(retrieval, skillPrefix) {
			retrieval = "." + string(filepath.Separator) + retrieval
		}
		return readFile(root, label, retrieval, resolved, args, !isArtifact(requestedPath))
	case EditTool:
		return editFile(root, label, resolved, info.Mode(), args)
	default:
		return writeFile(root, label, resolved, info, args)
	}
}

func (r *Runner) runSkillAlias(toolName, alias string, args arguments) core.ToolOutput {
	label := toolName + " " + alias
	if toolName != ReadTool {
		output := argumentFailure(label, readOnlySkillAlias(alias))
		output.Display = "skill alias is read-only. Use a workspace file path to change a skill."
		return output
	}
	name, resource, hasResource := strings.Cut(strings.TrimPrefix(alias, skillPrefix), "/")
	if name == "." || !filepath.IsLocal(name) || strings.ContainsAny(name, "/\\\x00") {
		return fileCallFailure(label, "the skill name is invalid. Use skill:<name> or skill:<name>/<path>.")
	}
	if hasResource && resource == "" {
		return fileCallFailure(label, "skill resource path is empty. Use skill:<name>/<path>.")
	}
	resolver, ok := r.resolver.(skillResolver)
	if !ok {
		return fileCallFailure(label, "skill lookup is disabled. Use a workspace path.")
	}
	start, end, err := readBounds(args)
	if err != nil {
		return fileCallFailure(label, fmt.Sprintf("%v.", err))
	}
	directory, body, err := resolver.ReadSkill(name, resource)
	if err != nil {
		output := fileCallFailure(label, fmt.Sprintf("%v. Check the skill name and its SKILL.md.", err))
		output.Display = "the skill could not be read. Check the skill name and its SKILL.md."
		return output
	}
	var header string
	if !hasResource {
		header = fmt.Sprintf("Skill directory: %q\n", directory)
	}
	return renderRead(label, "", header, body, start, end)
}

func readOnlySkillAlias(alias string) error {
	return fmt.Errorf("skill alias %q is read-only. Use a workspace file path to change a skill", alias)
}

func isArtifact(path string) bool {
	digits, ok := strings.CutPrefix(path, "@a")
	return ok && digits != "" && strings.Trim(digits, "0123456789") == ""
}

func workspacePath(root, path string) (string, error) {
	path = filepath.FromSlash(path)
	if filepath.IsAbs(path) {
		return absoluteWorkspacePath(root, path)
	}
	if filepath.VolumeName(path) != "" || strings.HasPrefix(path, string(filepath.Separator)) {
		return "", errOutside
	}
	return path, nil
}

// ReadWorkspaceFile reads a regular file while enforcing the same workspace
// containment and symlink rules as the read tool.
func (r *Runner) ReadWorkspaceFile(path string) ([]byte, error) {
	if r.rootErr != nil {
		return nil, r.rootErr
	}
	relative, err := workspacePath(r.root, path)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return nil, err
	}
	defer root.Close() //nolint:errcheck // Root.Close always returns nil.
	resolved, _, err := resolveFile(root, relative, false)
	if err != nil {
		return nil, err
	}
	return root.ReadFile(resolved)
}

func absoluteWorkspacePath(root, path string) (string, error) {
	// Preserve parent steps after the root prefix. A preceding symlink can
	// change which directory the step backs out of.
	separator := string(filepath.Separator)
	prefix := strings.TrimSuffix(root, separator) + separator
	if relative, ok := strings.CutPrefix(path, prefix); ok {
		return strings.TrimLeft(relative, separator), nil
	}
	if hasParentComponent(path) {
		return "", errOutside
	}
	relative, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(relative) {
		return "", errOutside
	}
	return relative, nil
}

func hasParentComponent(path string) bool {
	for part := range strings.SplitSeq(path, string(filepath.Separator)) {
		if part == ".." {
			return true
		}
	}
	return false
}

// resolveFile follows links using only root-scoped lookups. Returning the
// referent lets an atomic rename update the file and leave its links intact.
func resolveFile(root *os.Root, path string, create bool) (string, os.FileInfo, error) {
	const maxLinks = 40
	pending := strings.Split(path, string(filepath.Separator))
	current := "."
	links := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if current == "." {
				return "", nil, errOutside
			}
			current = filepath.Dir(current)
			continue
		}

		candidate := filepath.Join(current, part)
		info, err := root.Lstat(candidate)
		if err != nil {
			return missingFile(candidate, err, create, len(pending) == 0)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			if links > maxLinks {
				return "", nil, errLinkLoop
			}
			base, target, err := linkTarget(root, current, candidate)
			if err != nil {
				return "", nil, err
			}
			current = base
			pending = append(strings.Split(target, string(filepath.Separator)), pending...)
			continue
		}
		if info.IsDir() {
			current = candidate
			continue
		}
		return regularFile(candidate, info, len(pending) == 0)
	}
	return "", nil, errDirectory
}

func missingFile(path string, err error, create, last bool) (string, os.FileInfo, error) {
	if !create || !errors.Is(err, os.ErrNotExist) {
		return "", nil, err
	}
	if !last {
		return "", nil, errMissingParent
	}
	return path, nil, nil
}

func regularFile(path string, info os.FileInfo, last bool) (string, os.FileInfo, error) {
	if last && info.Mode().IsRegular() {
		return path, info, nil
	}
	return "", nil, errNotFile
}

func linkTarget(root *os.Root, base, path string) (string, string, error) {
	target, err := root.Readlink(path)
	if err != nil {
		return "", "", err
	}
	target = filepath.FromSlash(target)
	if !filepath.IsAbs(target) {
		return base, target, nil
	}
	relative, err := absoluteWorkspacePath(root.Name(), target)
	return ".", relative, err
}

var (
	errMissingParent = errors.New("parent directory does not exist")
	errLinkLoop      = errors.New("too many symbolic links")
	errNotFile       = errors.New("path does not refer to a regular file")
	errDirectory     = errors.New("path is a directory")
)

func fileCallFailure(label, reason string) core.ToolOutput {
	output := failure(label + " failed because " + reason)
	reason = oneLine(reason)
	first, size := utf8.DecodeRuneInString(reason)
	if size > 0 {
		output.Display = string(unicode.ToUpper(first)) + reason[size:]
	}
	return output
}

func fileFailure(label string, err error) core.ToolOutput {
	var reason, next string
	switch {
	case errors.Is(err, errOutside):
		reason, next = errOutside.Error(), "Use a path inside the workspace"
	case errors.Is(err, errMissingParent):
		reason, next = errMissingParent.Error(), "Create the directory first"
	case errors.Is(err, os.ErrNotExist):
		output := fileCallFailure(label, "the file does not exist. Check the path.")
		output.Display = "File does not exist. Check the path."
		return output
	case errors.Is(err, errDirectory), errors.Is(err, errNotFile):
		reason, next = err.Error(), "Use a file path"
	case errors.Is(err, errLinkLoop):
		reason, next = errLinkLoop.Error(), "Use a direct path to the file"
	default:
		next = "Check the path and its permissions inside the workspace"
		output := fileCallFailure(label, err.Error()+". "+next+".")
		if pathErr, ok := errors.AsType[*os.PathError](err); ok {
			output.Display = oneLine(fmt.Sprintf("%s: %v. %s.", pathErr.Op, pathErr.Err, next))
		}
		return output
	}
	return fileCallFailure(label, reason+". "+next+".")
}

func readFile(root *os.Root, label, relative, resolved string, args arguments, workspace bool) core.ToolOutput {
	start, end, err := readBounds(args)
	if err != nil {
		return fileCallFailure(label, fmt.Sprintf("%v.", err))
	}
	content, err := root.ReadFile(resolved)
	if err != nil {
		return fileFailure(label, err)
	}
	output := renderRead(label, relative, "", string(content), start, end)
	if workspace && start == 0 && end == 0 {
		output.Outline = func() []string { return readOutline(resolved, content) }
	}
	return output
}

func readBounds(args arguments) (int64, int64, error) {
	start, err := args.positiveInt(startLineArg, maxLine)
	if err != nil {
		return 0, 0, err
	}
	end, err := args.positiveInt(endLineArg, maxLine)
	if err != nil {
		return 0, 0, err
	}
	if end != 0 && end < start {
		return 0, 0, errors.New("end_line precedes start_line. Set end_line at or after start_line")
	}
	return start, end, nil
}

func renderRead(label, relative, header, content string, start, end int64) core.ToolOutput {
	first := int(max(start, 1))
	var output strings.Builder
	output.WriteString(header)
	line, count := 0, 0
	for text := range strings.Lines(content) {
		line++
		if line < first {
			continue
		}
		count++
		fmt.Fprintf(&output, "%d: %s\n", line, strings.TrimSuffix(text, "\n"))
		if int64(line) == end {
			break
		}
	}
	if start > int64(line) {
		source := "the file"
		if header != "" {
			source = "the skill body"
		}
		return fileCallFailure(label, fmt.Sprintf("%s has %s. Choose a start_line within %s, or omit it.", source, lineCount(line), source))
	}
	// Clipped skill reads are retrieved from the stored result.
	if relative == "" {
		return core.ToolOutput{Kind: core.ToolOutputOther, Raw: output.String(), Summary: lineCount(count)}
	}
	return core.ToolOutput{
		Kind: core.ToolOutputFileRead, Raw: output.String(), Summary: lineCount(count),
		FilePath: relative, FirstLine: first,
	}
}

func lineCount(count int) string {
	if count == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", count)
}

func editFile(root *os.Root, label, path string, mode os.FileMode, args arguments) core.ToolOutput {
	old, err := args.text(oldStringArg)
	if err != nil {
		return fileCallFailure(label, fmt.Sprintf("%v.", err))
	}
	if old == "" {
		return fileCallFailure(label, "old_string is empty. Provide a nonempty old_string.")
	}
	replacement, err := args.text(newStringArg)
	if err != nil {
		return fileCallFailure(label, fmt.Sprintf("%v.", err))
	}
	data, err := root.ReadFile(path)
	if err != nil {
		return fileFailure(label, err)
	}
	content := string(data)
	first, lines := matchLines(content, old)
	end := first + len(old)
	if len(lines) == 0 {
		match, matches := matchWhitespace(content, old)
		lines = matches
		if len(lines) == 1 {
			first, end = match.start, match.end
			replacement = match.replacement(replacement)
		}
	}
	switch len(lines) {
	case 0:
		return fileCallFailure(label, "old_string does not match. Copy the exact text from the file.")
	case 1:
		updated := content[:first] + replacement + content[end:]
		if err := replaceFile(root, path, updated, mode.Perm()); err != nil {
			return fileFailure(label, err)
		}
	default:
		output := fileCallFailure(label, fmt.Sprintf("old_string matches %d places (lines %s). Add surrounding lines to make it unique.", len(lines), strings.Join(lines, ", ")))
		output.Display = fmt.Sprintf("old_string matches %d places. Add surrounding lines to make it unique.", len(lines))
		return output
	}
	added, removed := 0, 0
	for range strings.Lines(replacement) {
		added++
	}
	for range strings.Lines(content[first:end]) {
		removed++
	}
	const outcome = "1 replacement"
	return core.ToolOutput{
		Kind: core.ToolOutputOther, Raw: outcome, Summary: fmt.Sprintf("%s · +%d −%d", outcome, added, removed),
	}
}

// matchLines includes overlapping occurrences and reports their starting lines.
func matchLines(content, old string) (int, []string) {
	first := 0
	var lines []string
	line := 1
	for offset := 0; offset < len(content); {
		index := strings.Index(content[offset:], old)
		if index < 0 {
			break
		}
		if len(lines) == 0 {
			first = offset + index
		}
		line += strings.Count(content[offset:offset+index], "\n")
		lines = append(lines, strconv.Itoa(line))
		offset += index + 1
		if content[offset-1] == '\n' {
			line++
		}
	}
	return first, lines
}

func writeFile(root *os.Root, label, path string, info os.FileInfo, args arguments) core.ToolOutput {
	content, err := args.text(contentArg)
	if err != nil {
		return fileCallFailure(label, fmt.Sprintf("%v.", err))
	}
	mode := os.FileMode(0o600)
	action := "Created"
	if info != nil {
		mode = info.Mode().Perm()
		action = "Overwrite"
	}
	if err := replaceFile(root, path, content, mode); err != nil {
		return fileFailure(label, err)
	}
	summary := fmt.Sprintf("%s file (%d bytes)", action, len(content))
	output := core.ToolOutput{Kind: core.ToolOutputOther, Raw: summary, Summary: summary}
	if info != nil {
		output.OverwritePath = path
	}
	return output
}

func replaceFile(root *os.Root, path, content string, mode os.FileMode) error {
	temp := filepath.Join(filepath.Dir(path), ".mu-write-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := file.WriteString(content)
	if err := errors.Join(writeErr, file.Chmod(mode), file.Close()); err != nil {
		return errors.Join(err, root.Remove(temp))
	}
	if err := root.Rename(temp, path); err != nil {
		return errors.Join(err, root.Remove(temp))
	}
	return nil
}
