package policy_test

import (
	"encoding/json/v2"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

func TestDefaultBashPolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := policy.New()
	for _, tt := range []struct {
		name, command string
		want          agent.Verdict
	}{
		{"ls", `ls -la "two words"`, agent.Allow},
		{"cat", `cat two\ words`, agent.Allow},
		{"head", `head -n 2 sample.txt`, agent.Allow},
		{"tail", `tail -n 2 sample.txt`, agent.Allow},
		{"wc", `wc -l sample.txt`, agent.Allow},
		{"pwd", `pwd`, agent.Allow},
		{"rg", `rg -n needle sample.txt`, agent.Allow},
		{"fd", `fd '\.go$'`, agent.Allow},
		{"find", `find . -maxdepth 2 -type f \( -name '*.go' -o -name '*.mod' \) -print`, agent.Allow},
		{"find prune", `find . -path './.git' -prune -o -type f -print0`, agent.Allow},
		{"sort", `cat sample.txt | sort -nu`, agent.Allow},
		{"sort by key", `sort -t ':' -k2,2 sample.txt`, agent.Allow},
		{"git status", `git status --short`, agent.Allow},
		{"git diff", `git diff --stat`, agent.Allow},
		{"git log", `git log -n 1`, agent.Allow},
		{"git show", `git show HEAD`, agent.Allow},
		{"git ls-files", `git ls-files --cached -z -- internal/`, agent.Allow},
		{"all segments match", "pwd; cat sample.txt | wc -l && git status --short || ls\nhead sample.txt", agent.Allow},
		{"quoted separators", `cat 'a; b | c && d > e'`, agent.Allow},
		{"allowlisted nested substitution", `cat -- "$(cat -- "$(pwd)")"`, agent.Allow},
		{"null redirect", `cat sample.txt >/dev/null 2>&1`, agent.Allow},
		{"flag spelling used as operand", `rg -- --pre sample.txt`, agent.Allow},
		{"pipe contains unmatched segment", `cat sample.txt | uniq`, agent.Prompt},
		{"list contains unmatched segment", `pwd; uniq sample.txt`, agent.Prompt},
		{"conditional contains unmatched segment", `pwd && uniq sample.txt`, agent.Prompt},
		{"nested substitution contains unmatched segment", `cat -- "$(cat -- "$(uniq sample.txt)")"`, agent.Prompt},
		{"substitution can set options", `rg "$(cat options.txt)" sample.txt`, agent.Prompt},
		{"expanded command", `"$PROGRAM" sample.txt`, agent.Prompt},
		{"output redirect", `cat sample.txt > output.txt`, agent.Prompt},
		{"input redirect", `wc -l < sample.txt`, agent.Prompt},
		{"expanded redirect", `pwd > "$TARGET"`, agent.Prompt},
		{"unclosed quote", `cat "sample.txt`, agent.Prompt},
		{"unfinished pipe", `pwd |`, agent.Prompt},
		{"rg preprocessor", `rg --pre cat needle sample.txt`, agent.Prompt},
		{"rg preprocessor with attached value", `rg --pre=cat needle sample.txt`, agent.Prompt},
		{"fd execute", `fd -x cat`, agent.Prompt},
		{"git external diff", `git diff --ext-diff`, agent.Prompt},
		{"git output file", `git diff --output=changes.txt`, agent.Prompt},
		{"git mutating subcommand", `git add sample.txt`, agent.Prompt},
		{"find execute", `find . -exec cat {} +`, agent.Prompt},
		{"find execute after separator", `find -- . -execdir cat {} +`, agent.Prompt},
		{"find delete", `find . -delete`, agent.Prompt},
		{"find output file", `find . -type f -fprint output.txt`, agent.Prompt},
		{"find expanded starting path", `find * -type f`, agent.Prompt},
		{"find missing predicate argument", `find . -name`, agent.Prompt},
		{"sort output file", `sort -uooutput.txt sample.txt`, agent.Prompt},
		{"sort output long option", `sort --output=output.txt sample.txt`, agent.Prompt},
		{"sort external program", `sort --compress-program=cat sample.txt`, agent.Prompt},
		{"git ls-files recursion", `git ls-files --recurse-submodules`, agent.Prompt},
	} {
		t.Run(tt.name, func(t *testing.T) {
			args, err := json.Marshal(map[string]string{"command": tt.command})
			if err != nil {
				t.Fatal(err)
			}
			call := core.ToolCall{Name: "bash", Arguments: string(args)}
			if got := p.Check(call); got != tt.want {
				t.Errorf("Check(%q) = %v, want %v", tt.command, got, tt.want)
			}
		})
	}
}
