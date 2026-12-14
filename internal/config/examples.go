package config

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

type exampleSetting struct {
	value       any
	key         string
	description string
	commented   bool
}

// Examples renders the config and supplemental approval examples from defaults.
func Examples() (configExample, allowExample string, err error) {
	cfg := Defaults()
	configExample, err = renderExample([]exampleSetting{
		{value: cfg.ServerURL, key: "server_url", description: "Base URL of llama-server."},
		optionalExample("model", "Exact model ID from the router catalog. Unset selects the sole loaded model.", cfg.Model, "my-model"),
		{value: cfg.Ceiling, key: "ceiling", description: fmt.Sprintf("Working context ceiling in tokens, from %d to %d.", MinimumWindow, MaximumCeiling)},
		{value: cfg.FoldMode, key: "fold_mode", description: `Use "auto" to fold at the trigger or "manual" to fold on demand with /fold.`},
		optionalExample("temperature", "Sampling temperature. Unset uses the server default.\nUse 0 for greedy sampling. Values must be finite and fit in a nonnegative float32.", cfg.Temperature, 0.8),
		optionalExample("top_p", "Nucleus sampling probability threshold, from 0 to 1. Unset uses the server default.", cfg.TopP, 0.95),
		optionalExample("top_k", "Candidate limit, from 0 to 2147483647. Use 0 to disable the limit.\nUnset uses the server default.", cfg.TopK, 40),
		optionalExample("min_p", "Minimum probability relative to the most likely token, from 0 to 1.\nUnset uses the server default.", cfg.MinP, 0.05),
		optionalExample("seed", "Sampling seed, from -1 to 4294967295. Unset uses the server default.\nBoth -1 and 4294967295 request a random seed.", cfg.Seed, 42),
		{value: cfg.Reasoning, key: "reasoning", description: `Use "off" to disable thinking or "budget" to enable it with a token budget.`},
		optionalExample("reasoning_effort", `Template-dependent thinking effort. Use "none" or "off" to disable thinking
when supported. In budget mode, an explicit value must enable thinking and
be advertised by the server's chat template. When unset, budget mode uses
the template's default effort. Off mode selects a disabling effort when supported.`, cfg.ReasoningEffort, "off"),
		optionalExample("reasoning_cap", fmt.Sprintf("Optional nonnegative limit on reasoning tokens in budget mode.\nWhen unset, the budget is the smaller of %d and one eighth of the smaller\nof the server context window and the configured ceiling.", reserveLimit), cfg.ReasoningCap, 1024),
		{value: cfg.IterationCap, key: "iteration_cap", description: "Maximum model iterations per turn. Must be positive."},
		{value: cfg.ToolCallCap, key: "tool_call_cap", description: "Maximum tool calls per model reply. Must be positive."},
		{value: cfg.EditWriteApproval, key: "edit_write_approval", description: `Use "prompt" to ask before edits and writes or "auto" to approve them automatically.`},
		{value: cfg.BashAllowlist, key: "bash_allowlist", description: "Baseline Bash rules for commands eligible to run without prompting.\nBash safety checks and argument restrictions still apply."},
	})
	if err != nil {
		return "", "", err
	}

	// Use non-nil empty slices so the encoder emits both default arrays.
	additions := ApprovalAdditions{
		BashAllowlist:      []string{},
		BashExactApprovals: [][]string{},
	}
	allowExample, err = renderExample([]exampleSetting{
		{value: additions.BashAllowlist, key: "bash_allowlist", description: "Additional Bash rules beyond the baseline in config.example.toml."},
		{value: additions.BashExactApprovals, key: "bash_exact_approvals", description: "Saved exact Bash command argument vectors. Each entry is an array of arguments\nstarting with the command name."},
	})
	return configExample, allowExample, err
}

func optionalExample[T any](key, description string, value *T, example T) exampleSetting {
	if value != nil {
		return exampleSetting{value: *value, key: key, description: description}
	}
	return exampleSetting{value: example, key: key, description: description, commented: true}
}

func renderExample(settings []exampleSetting) (string, error) {
	var output strings.Builder
	for i, setting := range settings {
		if i > 0 {
			output.WriteByte('\n')
		}
		for line := range strings.SplitSeq(setting.description, "\n") {
			output.WriteString("# " + line + "\n")
		}
		if setting.commented {
			output.WriteString("# ")
		}
		if err := toml.NewEncoder(&output).Encode(map[string]any{setting.key: setting.value}); err != nil {
			return "", fmt.Errorf("encode example setting %s: %w", setting.key, err)
		}
	}
	return output.String(), nil
}
