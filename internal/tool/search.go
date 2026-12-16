package tool

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/liguyon/mu/internal/core"
)

const grepLimit = 100

func describeSearch(root, name string, args arguments) string {
	if _, ok := args[patternArg]; ok {
		if pattern, err := args.text(patternArg); err == nil {
			name += " " + pattern
		}
	}
	if path, err := args.text(pathArg); err == nil && path != "" {
		if relative, err := workspacePath(root, path); err == nil {
			path = relative
		}
		name += " " + filepath.Clean(path)
	}
	return oneLine(name)
}

func (r *Runner) runSearch(ctx context.Context, name string, args arguments) core.ToolOutput {
	if ctx.Err() != nil {
		return searchFailure(name, ctx.Err())
	}
	match, expression, err := searchPattern(name, args)
	if err != nil {
		return argumentFailure(name, err)
	}
	path, err := searchDirectoryArg(args)
	if err != nil {
		return argumentFailure(name, err)
	}
	output, err := r.searchWorkspace(ctx, path, match, expression)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return searchFailure(name, err)
	}
	return output
}

func searchPattern(name string, args arguments) (globMatcher, *regexp.Regexp, error) {
	if _, ok := args[patternArg]; !ok && name == GlobTool {
		return nil, nil, nil
	}
	pattern, err := args.text(patternArg)
	if err != nil {
		return nil, nil, err
	}
	if pattern == "" {
		return nil, nil, errors.New("pattern is empty. Provide a nonempty pattern")
	}
	if name == GrepTool {
		expression, compileErr := regexp.Compile(pattern)
		if compileErr != nil {
			return nil, nil, errors.New("pattern is invalid. Provide a valid Go regular expression")
		}
		return nil, expression, nil
	}
	match, err := prepareGlob(pattern)
	if err != nil {
		return nil, nil, errors.New("pattern is invalid. Provide a valid Go filepath.Match pattern")
	}
	return match, nil, nil
}

func searchDirectoryArg(args arguments) (string, error) {
	if _, ok := args[pathArg]; !ok {
		return ".", nil
	}
	path, err := args.text(pathArg)
	if err == nil && path == "" {
		return "", errors.New("path is empty. Use a workspace directory or omit path")
	}
	return path, err
}

func (r *Runner) searchWorkspace(ctx context.Context, path string, match globMatcher, expression *regexp.Regexp) (core.ToolOutput, error) {
	if r.rootErr != nil {
		return core.ToolOutput{}, r.rootErr
	}
	relative, err := workspacePath(r.root, path)
	if err != nil {
		return core.ToolOutput{}, err
	}
	root, err := os.OpenRoot(r.root)
	if err != nil {
		return core.ToolOutput{}, err
	}
	defer root.Close() //nolint:errcheck // Root.Close always returns nil.

	directory, err := searchDirectory(root, relative)
	if err != nil {
		return core.ToolOutput{}, err
	}
	files, err := searchFiles(ctx, root, directory)
	if err != nil {
		return core.ToolOutput{}, err
	}
	if expression != nil {
		return grepFiles(ctx, root, files, expression)
	}
	return globFiles(ctx, directory, files, match)
}

func searchFailure(name string, err error) core.ToolOutput {
	var reason, next string
	switch {
	case errors.Is(err, context.Canceled):
		reason, next = "the caller canceled it", "Retry the search"
	case errors.Is(err, context.DeadlineExceeded):
		reason, next = "the caller deadline expired", "Retry with a longer deadline"
	case errors.Is(err, errOutside):
		reason, next = errOutside.Error(), "Use a directory inside the workspace"
	case errors.Is(err, errSearchLink):
		reason, next = "a symbolic link can refer outside the workspace", "Use a direct workspace directory path"
	case errors.Is(err, errSearchDirectory), errors.Is(err, os.ErrNotExist):
		reason, next = "the path does not refer to an existing directory", "Use an existing workspace directory"
	case errors.Is(err, errGitUnavailable):
		reason, next = errGitUnavailable.Error(), "Install Git to search this repository"
	default:
		reason, next = err.Error(), "Check the workspace directory and its permissions"
	}
	return failure(fmt.Sprintf("%s failed because %s. %s.", name, reason, next))
}

func globFiles(ctx context.Context, directory string, files []string, match globMatcher) (core.ToolOutput, error) {
	var output strings.Builder
	count := 0
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return core.ToolOutput{}, err
		}
		if match != nil {
			relative := path
			if directory != "." {
				relative = strings.TrimPrefix(path, directory+string(filepath.Separator))
			}
			matches, err := match(relative)
			if err != nil {
				return core.ToolOutput{}, err
			}
			if !matches {
				continue
			}
		}
		output.WriteString(path)
		output.WriteByte('\n')
		count++
	}
	return searchOutput(&output, count, "file", "files"), nil
}

func grepFiles(ctx context.Context, root *os.Root, files []string, expression *regexp.Regexp) (core.ToolOutput, error) {
	var output strings.Builder
	count := 0
	for _, path := range files {
		if err := ctx.Err(); err != nil {
			return core.ToolOutput{}, err
		}
		more, err := grepFile(ctx, root, path, expression, &output, &count)
		if err != nil {
			return core.ToolOutput{}, err
		}
		if more {
			output.WriteString("[More matches exist. Narrow the pattern or path.]\n")
			result := searchOutput(&output, count, "match", "matches")
			result.Summary += " · more available"
			return result, nil
		}
	}
	return searchOutput(&output, count, "match", "matches"), nil
}

func grepFile(ctx context.Context, root *os.Root, path string, expression *regexp.Regexp, output *strings.Builder, count *int) (bool, error) {
	file, err := root.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer file.Close() //nolint:errcheck // The file is read-only.

	reader := bufio.NewReader(file)
	for line := 1; ; line++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		text, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return false, err
		}
		if text == "" {
			return false, nil
		}
		text = searchLine(text)
		if expression.MatchString(text) {
			if *count == grepLimit {
				return true, nil
			}
			fmt.Fprintf(output, "%s:%d:%s\n", path, line, text)
			*count++
		}
		if err == io.EOF {
			return false, nil
		}
	}
}

func searchLine(text string) string {
	if line, ok := strings.CutSuffix(text, "\n"); ok {
		return strings.TrimSuffix(line, "\r")
	}
	return text
}

func searchOutput(output *strings.Builder, count int, singular, plural string) core.ToolOutput {
	noun := plural
	if count == 1 {
		noun = singular
	}
	return core.ToolOutput{Kind: core.ToolOutputOther, Raw: output.String(), Summary: fmt.Sprintf("%d %s", count, noun)}
}
