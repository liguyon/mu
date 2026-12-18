package main

import (
	"strings"
	"testing"
)

func TestCommandHelp(t *testing.T) {
	tests := []struct {
		name string
		want string
		args []string
	}{
		{name: "help", args: []string{"help"}, want: rootHelp},
		{name: "long root option", args: []string{"--help"}, want: rootHelp},
		{name: "short root option", args: []string{"-h"}, want: rootHelp},
		{name: "help run", args: []string{"help", "run"}, want: runHelp},
		{name: "long run option", args: []string{"run", "--help"}, want: runHelp},
		{name: "short run option", args: []string{"run", "-h"}, want: runHelp},
		{name: "no arguments"},
		{name: "run", args: []string{"run"}},
		{name: "task", args: []string{"run", "inspect the parser"}},
		{name: "literal help task", args: []string{"run", "--", "--help"}},
		{name: "resumed literal help task", args: []string{"run", "--resume", "ID", "--", "--help"}},
		{name: "literal help task with tools", args: []string{"run", "--tools", "none", "--", "--help"}},
		{name: "extra argument", args: []string{"run", "--help", "extra"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := commandHelp(tt.args); got != tt.want {
				t.Errorf("commandHelp(%q) = %q, want %q", tt.args, got, tt.want)
			}
		})
	}
}

func TestToolSelectionHelp(t *testing.T) {
	for _, help := range []struct{ name, text, placement string }{
		{"root", rootHelp, "directly after mu"},
		{"run", runHelp, "before -- and before TASK"},
	} {
		t.Run(help.name, func(t *testing.T) {
			for _, phrase := range []string{
				"--tools LIST", "comma-separated", "case-sensitive", "read, edit, write, bash, grep, and glob",
				"all or none on its own", "all six tools by default", help.placement,
			} {
				if !strings.Contains(help.text, phrase) {
					t.Errorf("help is missing %q", phrase)
				}
			}
		})
	}
	for _, phrase := range []string{
		"--resume ID [--tools LIST] [--] [TASK]", "--resume ID --pending", "--approve TOKEN",
		"--deny TOKEN [--reason TEXT]", "Use -- before a task", "skip stdin", "approval_id",
		"invalid_input", "approval_pending", "no_pending_approval", "stale_approval",
		"invalid_tool_selection", "invalid_session", "Inspect the workspace for side effects",
	} {
		if !strings.Contains(runHelp, phrase) {
			t.Errorf("run help is missing %q", phrase)
		}
	}
}
