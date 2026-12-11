package main

import "testing"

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
