package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/config"
)

// TestGenerateConfigProcess runs the actual CLI entry point in a child process.
func TestGenerateConfigProcess(_ *testing.T) {
	if os.Getenv("MU_TEST_GENERATE_CONFIG") != "1" {
		return
	}
	separator := slices.Index(os.Args, "--")
	os.Args = append([]string{"mu"}, os.Args[separator+1:]...)
	main()
	os.Exit(0)
}

func TestGenerateConfig(t *testing.T) {
	t.Parallel()

	configExample, allowExample, err := config.Examples()
	if err != nil {
		t.Fatal(err)
	}
	for _, existing := range []bool{false, true} {
		name := "active files absent"
		if existing {
			name = "active files present"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			testGenerateConfig(t, existing, configExample, allowExample)
		})
	}
}

func testGenerateConfig(t *testing.T, existing bool, configExample, allowExample string) {
	t.Helper()

	dir := newSettingsDirectory(t)
	active := map[string]string{
		"config.toml": "invalid config\n",
		"allow.toml":  "bash_exact_approvals = [['saved-command']]\n",
	}
	if existing {
		for path, content := range active {
			writeCLIFile(t, dir, path, content)
		}
	}

	stdout, stderr, status := invokeGenerateConfig(t, dir, "generate-config")
	if stdout != "./config.example.toml\n./allow.example.toml\n" || stderr != "" || status != 0 {
		t.Fatalf("generation = (%q, %q, %d)", stdout, stderr, status)
	}
	stdout, stderr, status = invokeGenerateConfig(t, dir, "generate-config")
	if stdout != "" || !strings.Contains(stderr, configExamplePath) || status != 1 {
		t.Errorf("repeat invocation = (%q, %q, %d)", stdout, stderr, status)
	}
	assertCLIFile(t, dir, configExamplePath, configExample)
	assertCLIFile(t, dir, allowExamplePath, allowExample)
	for path, content := range active {
		if existing {
			assertCLIFile(t, dir, path, content)
		} else {
			assertCLIPathAbsent(t, dir, path)
		}
	}
}

func TestGenerateConfigHelpAndArguments(t *testing.T) {
	t.Parallel()

	dir := newSettingsDirectory(t)
	for _, args := range [][]string{
		{"generate-config", "--help"}, {"generate-config", "-h"}, {"help", "generate-config"}, {"--help"},
	} {
		stdout, stderr, status := invokeGenerateConfig(t, dir, args...)
		if !strings.Contains(stdout, "mu generate-config") || stderr != "" || status != 0 {
			t.Errorf("mu %v = (%q, %q, %d)", args, stdout, stderr, status)
		}
	}
	for _, args := range [][]string{{"generate-config", "destination"}, {"generate-config", "--help", "extra"}} {
		stdout, stderr, status := invokeGenerateConfig(t, dir, args...)
		if stdout != "" || !strings.Contains(stderr, "accepts no arguments") || status != 1 {
			t.Errorf("mu %v = (%q, %q, %d)", args, stdout, stderr, status)
		}
	}
	assertCLIPathAbsent(t, dir, configExamplePath)
	assertCLIPathAbsent(t, dir, allowExamplePath)
}

func TestGenerateConfigCollisions(t *testing.T) {
	t.Parallel()

	for _, path := range []string{configExamplePath, allowExamplePath} {
		for _, kind := range []string{"file", "symlink"} {
			t.Run(path+"/"+kind, func(t *testing.T) {
				t.Parallel()

				testGenerateConfigCollision(t, path, kind)
			})
		}
	}
}

func testGenerateConfigCollision(t *testing.T, path, kind string) {
	t.Helper()

	dir := newSettingsDirectory(t)
	collision := filepath.Join(dir, path)
	switch kind {
	case "file":
		writeCLIFile(t, dir, path, "existing example")
	case "symlink":
		if err := os.Symlink("missing-target", collision); err != nil {
			t.Fatal(err)
		}
	}

	stdout, stderr, status := invokeGenerateConfig(t, dir, "generate-config")
	if stdout != "" || !strings.Contains(stderr, path) || status != 1 {
		t.Errorf("collision = (%q, %q, %d)", stdout, stderr, status)
	}
	switch kind {
	case "file":
		assertCLIFile(t, dir, path, "existing example")
	case "symlink":
		if target, err := os.Readlink(collision); err != nil || target != "missing-target" {
			t.Errorf("symlink target = %q, error = %v", target, err)
		}
		assertCLIPathAbsent(t, dir, "missing-target")
	}
	other := allowExamplePath
	if path == allowExamplePath {
		other = configExamplePath
	}
	assertCLIPathAbsent(t, dir, other)
}

func newSettingsDirectory(t *testing.T) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), ".config", "mu")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func invokeGenerateConfig(t *testing.T, dir string, args ...string) (stdout, stderr string, status int) {
	t.Helper()

	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary, append([]string{"-test.run=^TestGenerateConfigProcess$", "--"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "MU_TEST_GENERATE_CONFIG=1", "HOME="+filepath.Dir(filepath.Dir(dir)), "GORACE=atexit_sleep_ms=0")
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	output, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
		status = exit.ExitCode()
	}
	return string(output), diagnostics.String(), status
}

func writeCLIFile(t *testing.T, dir, path, content string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertCLIFile(t *testing.T, dir, path, want string) {
	t.Helper()

	got, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil || string(got) != want {
		t.Errorf("%s = %q, error = %v, want %q", path, got, err, want)
	}
}

func assertCLIPathAbsent(t *testing.T, dir, path string) {
	t.Helper()

	if _, err := os.Lstat(filepath.Join(dir, path)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s should be absent, stat error = %v", path, err)
	}
}
