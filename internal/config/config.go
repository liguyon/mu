// Package config loads user settings and defines the context budget.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Supported reasoning modes and edit/write approval policies.
const (
	ReasoningOff    = "off"
	ReasoningBudget = "budget"
	ApprovalPrompt  = "prompt"
	ApprovalAuto    = "auto"
)

// Config holds user settings. A nil ReasoningCap uses the full budget computed
// from the server context window and the configured ceiling.
type Config struct {
	ReasoningCap      *int     `toml:"reasoning_cap"`
	Reasoning         string   `toml:"reasoning"`
	EditWriteApproval string   `toml:"edit_write_approval"`
	ServerURL         string   `toml:"server_url"`
	BashAllowlist     []string `toml:"bash_allowlist"`
	Ceiling           int      `toml:"ceiling"`
	IterationCap      int      `toml:"iteration_cap"`
	ToolCallCap       int      `toml:"tool_call_cap"`
}

// Defaults returns the settings used for an absent config file.
func Defaults() Config {
	return Config{
		Ceiling:           DefaultCeiling,
		Reasoning:         ReasoningOff,
		IterationCap:      50,
		ToolCallCap:       4,
		EditWriteApproval: ApprovalPrompt,
		BashAllowlist: []string{
			"ls", "cat", "head", "tail", "wc", "pwd", "rg", "fd",
			"git status", "git diff", "git log", "git show",
		},
		ServerURL: "http://127.0.0.1:9931",
	}
}

// Load reads ~/.config/mu/config.toml, falling back to defaults for missing keys.
func Load() (Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Config{}, fmt.Errorf("locate mu config: %w", err)
	}

	path := filepath.Join(home, ".config", "mu", "config.toml")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read mu config: %w", err)
	}

	cfg := Defaults()
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return Config{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("invalid %s: %w", path, err)
	}
	return cfg, nil
}

func (c Config) validate() error {
	switch {
	case c.Ceiling < MinimumWindow || c.Ceiling > MaximumCeiling:
		return fmt.Errorf("ceiling must be between %d and %d", MinimumWindow, MaximumCeiling)
	case c.Reasoning != ReasoningOff && c.Reasoning != ReasoningBudget:
		return fmt.Errorf("reasoning must be %q or %q", ReasoningOff, ReasoningBudget)
	case c.ReasoningCap != nil && *c.ReasoningCap < 0:
		return errors.New("reasoning_cap must be nonnegative")
	case c.IterationCap < 1:
		return errors.New("iteration_cap must be positive")
	case c.ToolCallCap < 1:
		return errors.New("tool_call_cap must be positive")
	case c.EditWriteApproval != ApprovalPrompt && c.EditWriteApproval != ApprovalAuto:
		return fmt.Errorf("edit_write_approval must be %q or %q", ApprovalPrompt, ApprovalAuto)
	}
	return nil
}
