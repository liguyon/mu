// Package config loads user settings and defines the context budget.
package config

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// Supported reasoning modes, edit/write approval policies, and fold modes.
const (
	ReasoningOff    = "off"
	ReasoningBudget = "budget"
	ApprovalPrompt  = "prompt"
	ApprovalAuto    = "auto"
	FoldAuto        = "auto"
	FoldManual      = "manual"
)

// Config holds user settings. A nil ReasoningCap uses the full budget computed
// from the server context window and the configured ceiling.
type Config struct {
	Temperature       *float64 `toml:"temperature"`
	TopP              *float64 `toml:"top_p"`
	TopK              *int     `toml:"top_k"`
	MinP              *float64 `toml:"min_p"`
	Seed              *int64   `toml:"seed"`
	Model             *string  `toml:"model"`
	ReasoningEffort   *string  `toml:"reasoning_effort"`
	ReasoningCap      *int     `toml:"reasoning_cap"`
	Reasoning         string   `toml:"reasoning"`
	EditWriteApproval string   `toml:"edit_write_approval"`
	FoldMode          string   `toml:"fold_mode"`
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
		FoldMode:          FoldAuto,
		BashAllowlist: []string{
			"ls", "cat", "head", "tail", "sed", "wc", "pwd", "rg", "fd", "find", "sort",
			"git status", "git diff", "git log", "git show", "git ls-files",
		},
		ServerURL: "http://127.0.0.1:9931",
	}
}

// Load reads ~/.mu/config.toml, falling back to defaults for missing keys.
func Load() (Config, error) {
	dir, err := UserDir()
	if err != nil {
		return Config{}, err
	}

	path := filepath.Join(dir, "config.toml")
	cfg := Defaults()
	if err := decodeOptional(path, &cfg); err != nil {
		return Config{}, err
	}
	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("invalid %s: %w", path, err)
	}
	return cfg, nil
}

// UserDir returns the directory for user settings.
func UserDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("locate mu config: %w", err)
	}
	dir, err := filepath.Abs(filepath.Join(home, ".mu"))
	if err != nil {
		return "", fmt.Errorf("locate mu config: %w", err)
	}
	return dir, nil
}

// ApprovalSettings holds the live approval settings from config.toml.
type ApprovalSettings struct {
	EditWriteApproval string   `toml:"edit_write_approval"`
	BashAllowlist     []string `toml:"bash_allowlist"`
}

// ApprovalAdditions holds the live additions from allow.toml.
type ApprovalAdditions struct {
	BashAllowlist      []string   `toml:"bash_allowlist,omitempty"`
	BashExactApprovals [][]string `toml:"bash_exact_approvals,omitempty"`
}

// LoadApproval reads the current approval settings and additions.
func LoadApproval(dir string) (ApprovalSettings, ApprovalAdditions, error) {
	defaults := Defaults()
	settings := ApprovalSettings{
		EditWriteApproval: defaults.EditWriteApproval,
		BashAllowlist:     defaults.BashAllowlist,
	}
	var additions ApprovalAdditions
	path := filepath.Join(dir, "config.toml")
	configErr := decodeOptional(path, &settings)
	allowErr := decodeOptional(filepath.Join(dir, "allow.toml"), &additions)
	if err := errors.Join(configErr, allowErr); err != nil {
		return ApprovalSettings{}, ApprovalAdditions{}, err
	}
	if err := validateApproval(settings.EditWriteApproval); err != nil {
		return ApprovalSettings{}, ApprovalAdditions{}, fmt.Errorf("invalid %s: %w", path, err)
	}
	return settings, additions, nil
}

func decodeOptional(path string, value any) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		// A dangling symlink is an unreadable file rather than an absent one.
		if _, statErr := os.Lstat(path); errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("read %s: expected a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if _, err := toml.Decode(string(data), value); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}

func (c Config) validate() error {
	switch {
	case c.Ceiling < MinimumWindow || c.Ceiling > MaximumCeiling:
		return fmt.Errorf("ceiling must be between %d and %d", MinimumWindow, MaximumCeiling)
	case c.Reasoning != ReasoningOff && c.Reasoning != ReasoningBudget:
		return fmt.Errorf("reasoning must be %q or %q", ReasoningOff, ReasoningBudget)
	case c.ReasoningCap != nil && *c.ReasoningCap < 0:
		return errors.New("reasoning_cap must be nonnegative")
	case c.FoldMode != FoldAuto && c.FoldMode != FoldManual:
		return fmt.Errorf("fold_mode must be %q or %q", FoldAuto, FoldManual)
	case c.IterationCap < 1:
		return errors.New("iteration_cap must be positive")
	case c.ToolCallCap < 1:
		return errors.New("tool_call_cap must be positive")
	}
	if err := c.validateGeneration(); err != nil {
		return err
	}
	return validateApproval(c.EditWriteApproval)
}

func (c Config) validateGeneration() error {
	switch {
	case !optionalFloatInRange(c.Temperature, math.MaxFloat32):
		return errors.New("temperature must be finite and between 0 and the maximum float32 value")
	case !optionalFloatInRange(c.TopP, 1):
		return errors.New("top_p must be between 0 and 1")
	case c.TopK != nil && (*c.TopK < 0 || *c.TopK > math.MaxInt32):
		return errors.New("top_k must be between 0 and 2147483647")
	case !optionalFloatInRange(c.MinP, 1):
		return errors.New("min_p must be between 0 and 1")
	case c.Seed != nil && (*c.Seed < -1 || *c.Seed > math.MaxUint32):
		return errors.New("seed must be between -1 and 4294967295")
	}
	return c.validateReasoningEffort()
}

func optionalFloatInRange(value *float64, maximum float64) bool {
	return value == nil || (*value >= 0 && *value <= maximum)
}

func (c Config) validateReasoningEffort() error {
	if c.ReasoningEffort == nil {
		return nil
	}
	switch *c.ReasoningEffort {
	case "":
		return errors.New("reasoning_effort must not be empty")
	case "none", "off":
		if c.Reasoning == ReasoningBudget {
			return errors.New("reasoning_effort must enable thinking in reasoning budget mode")
		}
	default:
		if c.Reasoning == ReasoningOff {
			return errors.New("reasoning_effort cannot enable thinking in reasoning off mode")
		}
	}
	return nil
}

func validateApproval(setting string) error {
	if setting != ApprovalPrompt && setting != ApprovalAuto {
		return fmt.Errorf("edit_write_approval must be %q or %q", ApprovalPrompt, ApprovalAuto)
	}
	return nil
}
