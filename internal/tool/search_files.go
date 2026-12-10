package tool

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

var (
	errSearchDirectory = errors.New("path is not a directory")
	errSearchLink      = errors.New("path contains a symbolic link")
	errGitUnavailable  = errors.New("git is unavailable in PATH")
)

// searchDirectory validates components in order so that cleaning a path cannot
// hide a symlink or a parent step that would escape the workspace.
func searchDirectory(root *os.Root, path string) (string, error) {
	current := "."
	for part := range strings.SplitSeq(path, string(filepath.Separator)) {
		switch part {
		case "", ".":
			continue
		case "..":
			if current == "." {
				return "", errOutside
			}
			current = filepath.Dir(current)
		default:
			current = filepath.Join(current, part)
			info, err := root.Lstat(current)
			switch {
			case err != nil:
				return "", err
			case info.Mode()&os.ModeSymlink != 0:
				return "", errSearchLink
			case !info.IsDir():
				return "", errSearchDirectory
			}
		}
	}
	return current, nil
}

func searchFiles(ctx context.Context, root *os.Root, directory string) ([]string, error) {
	workTree, err := inGitWorkTree(ctx, filepath.Join(root.Name(), directory))
	if err != nil {
		return nil, err
	}
	list := walkSearchFiles
	if workTree {
		list = gitSearchFiles
	}
	files, err := list(ctx, root, directory)
	slices.Sort(files)
	return files, err
}

func inGitWorkTree(ctx context.Context, directory string) (bool, error) {
	out, err := searchGit(ctx, directory, "rev-parse", "--is-inside-work-tree").CombinedOutput()
	switch {
	case err == nil:
		return strings.TrimSpace(string(out)) == "true", nil
	case ctx.Err() != nil:
		return false, ctx.Err()
	case strings.HasPrefix(string(out), "fatal: not a git repository"):
		return false, nil
	case errors.Is(err, exec.ErrNotFound):
		return false, checkGitAvailable(directory)
	default:
		detail := strings.TrimSpace(string(out))
		if detail == "" {
			detail = err.Error()
		}
		return false, fmt.Errorf("git could not inspect the search directory (%s)", detail)
	}
}

// A filesystem walk needs no Git executable, but a worktree needs Git to
// distinguish ignored paths from tracked files.
func checkGitAvailable(directory string) error {
	for {
		dotGit := filepath.Join(directory, ".git")
		if info, err := os.Stat(dotGit); err == nil {
			if !info.IsDir() {
				return errGitUnavailable
			}
			if _, err := os.Lstat(filepath.Join(dotGit, "HEAD")); err == nil {
				return errGitUnavailable
			}
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return nil
		}
		directory = parent
	}
}

func searchGit(ctx context.Context, directory string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = directory
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")
	return cmd
}

func gitSearchFiles(ctx context.Context, root *os.Root, directory string) ([]string, error) {
	cmd := searchGit(ctx, filepath.Join(root.Name(), directory), "ls-files", "-z", "-co", "--exclude-standard", "--", ".")
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git could not list workspace files: %w", err)
	}
	seen := make(map[string]struct{})
	var files []string
	for name := range strings.SplitSeq(string(output), "\x00") {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name = filepath.FromSlash(name)
		if !filepath.IsLocal(name) || hasParentComponent(name) {
			continue
		}
		path := filepath.Join(directory, name)
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		regular, err := isGitSearchFile(root, path)
		if err != nil {
			return nil, err
		}
		if regular {
			files = append(files, path)
		}
	}
	return files, nil
}

func isGitSearchFile(root *os.Root, path string) (bool, error) {
	if _, err := searchDirectory(root, filepath.Dir(path)); err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errSearchDirectory) || errors.Is(err, errSearchLink) {
			return false, nil
		}
		return false, err
	}
	info, err := root.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.Mode().IsRegular(), nil
}

func walkSearchFiles(ctx context.Context, root *os.Root, directory string) ([]string, error) {
	for part := range strings.SplitSeq(directory, string(filepath.Separator)) {
		if part == ".git" {
			return nil, nil
		}
	}
	var files []string
	err := fs.WalkDir(root.FS(), filepath.ToSlash(directory), func(path string, entry fs.DirEntry, err error) error {
		if canceled := ctx.Err(); canceled != nil {
			return canceled
		}
		if err != nil {
			return err
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.Type().IsRegular() {
			files = append(files, filepath.FromSlash(path))
		}
		return nil
	})
	return files, err
}
