package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	t.Run("missing file", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		oldDir := filepath.Join(home, ".config", "mu")
		if err := os.MkdirAll(oldDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(oldDir, "config.toml"), []byte("ceiling = 65536\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		want := Config{
			Ceiling: 32_768, Reasoning: "off", IterationCap: 50, ToolCallCap: 4,
			EditWriteApproval: "prompt", FoldMode: "auto", ServerURL: "http://127.0.0.1:9931",
			BashAllowlist: []string{"ls", "cat", "head", "tail", "sed", "wc", "pwd", "rg", "fd", "find", "sort", "git status", "git diff", "git log", "git show", "git ls-files"},
		}
		if !reflect.DeepEqual(cfg, want) {
			t.Errorf("config = %#v, want %#v", cfg, want)
		}
	})

	t.Run("overrides", func(t *testing.T) {
		writeConfig(t, `
ceiling = 65536
reasoning = "budget"
reasoning_cap = 0
iteration_cap = 20
tool_call_cap = 2
edit_write_approval = "auto"
fold_mode = "manual"
bash_allowlist = ["git status"]
server_url = "http://127.0.0.1:8080"
`)
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		want := Config{
			Ceiling: 65_536, Reasoning: ReasoningBudget, ReasoningCap: new(0), IterationCap: 20,
			ToolCallCap: 2, EditWriteApproval: ApprovalAuto, FoldMode: FoldManual, BashAllowlist: []string{"git status"},
			ServerURL: "http://127.0.0.1:8080",
		}
		if !reflect.DeepEqual(cfg, want) {
			t.Errorf("config = %#v, want %#v", cfg, want)
		}
	})

	t.Run("partial overrides", func(t *testing.T) {
		writeConfig(t, "bash_allowlist = []\nfold_mode = \"auto\"")

		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		want := Defaults()
		want.BashAllowlist = []string{}
		if !reflect.DeepEqual(cfg, want) {
			t.Errorf("config = %#v, want %#v", cfg, want)
		}
	})

	t.Run("invalid ceiling", func(t *testing.T) {
		path := writeConfig(t, "ceiling = 8192")
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "ceiling") {
			t.Errorf("load error = %v, want the config path and invalid key", err)
		}
	})
}

func writeConfig(t *testing.T, data string) string {
	t.Helper()

	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".mu")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadRejectsInvalidGenerationSettings(t *testing.T) {
	for _, tc := range []struct {
		field, value string
	}{
		{"temperature", "-0.1"},
		{"temperature", "nan"},
		{"top_p", "1.1"},
		{"top_k", "-1"},
		{"top_k", "2147483648"},
		{"min_p", "inf"},
		{"seed", "-2"},
		{"seed", "4294967296"},
		{"reasoning_effort", `"low"`},
		{"fold_mode", `""`},
		{"fold_mode", `"AUTO"`},
		{"fold_mode", `"unknown"`},
	} {
		t.Run(tc.field+"="+tc.value, func(t *testing.T) {
			writeConfig(t, tc.field+" = "+tc.value+"\n")
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.field) {
				t.Errorf("Load() error = %v, want an error naming %s", err, tc.field)
			}
		})
	}
}
