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
		{"sed range", `sed -n '10,20p' file.go`, agent.Allow},
		{"sed quoted arguments", `sed "-n" '10,'20p "two words.go"`, agent.Allow},
		{"sed pipeline", `cat file.go | sed -n '10,20p'`, agent.Allow},
		{"sed explicit stdin", `cat file.go | sed -n '10,20p' - file.go`, agent.Allow},
		{"sed dash-prefixed filename", `sed -n '10,20p' -- -i`, agent.Allow},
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
		{"sed missing flag", `sed '10,20p' file.go`, agent.Prompt},
		{"sed different flag", `sed -E '10,20p' file.go`, agent.Prompt},
		{"sed leading in-place flag", `sed -i -n '10,20p' file.go`, agent.Prompt},
		{"sed trailing in-place flag", `sed -n '10,20p' file.go -i`, agent.Prompt},
		{"sed leading expression flag", `sed -n -e '10,20p' file.go`, agent.Prompt},
		{"sed trailing expression flag", `sed -n '10,20p' file.go -e p`, agent.Prompt},
		{"sed leading script file flag", `sed -n -f script.sed file.go`, agent.Prompt},
		{"sed trailing script file flag", `sed -n '10,20p' file.go -f script.sed`, agent.Prompt},
		{"sed misplaced separator", `sed -n '10,20p' file.go -- -i`, agent.Prompt},
		{"sed write command", `sed -n '10,20w output.txt' file.go`, agent.Prompt},
		{"sed execute command", `sed -n '10,20e pwd' file.go`, agent.Prompt},
		{"sed multiline script", "sed -n '10,20p\n' file.go", agent.Prompt},
		{"sed single-line address", `sed -n '10p' file.go`, agent.Prompt},
		{"sed nonnumeric address", `sed -n '10,$p' file.go`, agent.Prompt},
		{"sed zero address", `sed -n '0,20p' file.go`, agent.Prompt},
		{"sed leading-zero address", `sed -n '10,020p' file.go`, agent.Prompt},
		{"sed expanded script", `sed -n "$SCRIPT" file.go`, agent.Prompt},
		{"sed expanded filename", `sed -n '10,20p' -- "$FILE"`, agent.Prompt},
		{"sed empty filename", `sed -n '10,20p' -- ''`, agent.Prompt},
		{"sed output redirect", `sed -n '10,20p' file.go > output.txt`, agent.Prompt},
		{"sed unapproved pipeline segment", `uniq file.go | sed -n '10,20p'`, agent.Prompt},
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
