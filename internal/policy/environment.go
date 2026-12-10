package policy

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func shellEnvironmentSafe(workspace string) bool {
	if workspace == "" {
		return false
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		switch name {
		case "BASH_ENV", "ENV", "BASHOPTS", "SHELLOPTS":
			return false
		}
		if strings.HasPrefix(name, "BASH_FUNC_") {
			return false
		}
	}
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if len(dirs) == 0 {
		return false
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) || withinWorkspace(workspace, dir) {
			return false
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil && withinWorkspace(workspace, resolved) {
			return false
		}
	}
	return true
}

func withinWorkspace(workspace, dir string) bool {
	rel, err := filepath.Rel(workspace, dir)
	return err != nil || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func helpersDisabled(workspace string, git, ripgrep bool) bool {
	if ripgrep && os.Getenv("RIPGREP_CONFIG_PATH") != "" {
		return false
	}
	return !git || gitConfigurationSafe(workspace)
}

func gitConfigurationSafe(workspace string) bool {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "GIT_") {
			switch name {
			case "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL",
				"GIT_OPTIONAL_LOCKS", "GIT_PAGER", "GIT_TERMINAL_PROMPT":
				// The runner has no terminal and disables optional locks.
			default:
				return false
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = workspace
		return cmd.Output()
	}

	// Inspect every active scope without following includes. An include, or
	// any key outside the inert set, requires approval.
	keys, err := run("config", "--no-includes", "--null", "--name-only", "--list")
	if err != nil {
		return false
	}
	for key := range bytes.SplitSeq(keys, []byte{0}) {
		if len(key) != 0 && !safeGitKey(string(key)) {
			return false
		}
	}

	// A status or diff can consult a submodule's own Git configuration.
	if _, probeErr := run("rev-parse", "--git-dir"); probeErr != nil {
		var exit *exec.ExitError
		return errors.As(probeErr, &exit) && exit.ExitCode() == 128
	}
	index, err := run("ls-files", "--stage", "-z", "--", ":/")
	if err != nil {
		return false
	}
	for entry := range bytes.SplitSeq(index, []byte{0}) {
		if bytes.HasPrefix(entry, []byte("160000 ")) {
			return false
		}
	}
	return true
}

func safeGitKey(key string) bool {
	switch key {
	case "core.bare", "core.filemode", "core.ignorecase", "core.logallrefupdates", "core.precomposeunicode",
		"core.repositoryformatversion", "core.symlinks", "extensions.objectformat", "init.defaultbranch",
		"user.email", "user.name":
		return true
	}
	if strings.HasPrefix(key, "alias.") {
		// Git built-ins take precedence over aliases.
		return true
	}
	switch section, name, _ := strings.Cut(key, "."); section {
	case "branch":
		return strings.HasSuffix(name, ".remote") || strings.HasSuffix(name, ".merge")
	case "remote":
		return strings.HasSuffix(name, ".url") || strings.HasSuffix(name, ".fetch")
	}
	return false
}
