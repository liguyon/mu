package policy_test

import (
	"encoding/json/v2"
	"testing"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
)

func TestDefaultBashPolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := policy.New()
	for _, tt := range []struct {
		name, command string
		want          policy.Verdict
	}{
		{"ls", `ls -la "two words"`, policy.Allow},
		{"cat", `cat two\ words`, policy.Allow},
		{"head", `head -n 2 sample.txt`, policy.Allow},
		{"tail", `tail -n 2 sample.txt`, policy.Allow},
		{"sed range", `sed -n '10,20p' file.go`, policy.Allow},
		{"sed quoted arguments", `sed "-n" '10,'20p "two words.go"`, policy.Allow},
		{"sed pipeline", `cat file.go | sed -n '10,20p'`, policy.Allow},
		{"sed explicit stdin", `cat file.go | sed -n '10,20p' - file.go`, policy.Allow},
		{"sed dash-prefixed filename", `sed -n '10,20p' -- -i`, policy.Allow},
		{"wc", `wc -l sample.txt`, policy.Allow},
		{"pwd", `pwd`, policy.Allow},
		{"rg", `rg -n needle sample.txt`, policy.Allow},
		{"fd", `fd '\.go$'`, policy.Allow},
		{"find", `find . -maxdepth 2 -type f \( -name '*.go' -o -name '*.mod' \) -print`, policy.Allow},
		{"find prune", `find . -path './.git' -prune -o -type f -print0`, policy.Allow},
		{"sort", `cat sample.txt | sort -nu`, policy.Allow},
		{"sort by key", `sort -t ':' -k2,2 sample.txt`, policy.Allow},
		{"git status", `git status --short`, policy.Allow},
		{"git diff", `git diff --stat`, policy.Allow},
		{"git log", `git log -n 1`, policy.Allow},
		{"git show", `git show HEAD`, policy.Allow},
		{"git ls-files", `git ls-files --cached -z -- internal/`, policy.Allow},
		{"all segments match", "pwd; cat sample.txt | wc -l && git status --short || ls\nhead sample.txt", policy.Allow},
		{"quoted separators", `cat 'a; b | c && d > e'`, policy.Allow},
		{"allowlisted nested substitution", `cat -- "$(cat -- "$(pwd)")"`, policy.Allow},
		{"null redirect", `cat sample.txt >/dev/null 2>&1`, policy.Allow},
		{"flag spelling used as operand", `rg -- --pre sample.txt`, policy.Allow},
		{"pipe contains unmatched segment", `cat sample.txt | uniq`, policy.Prompt},
		{"list contains unmatched segment", `pwd; uniq sample.txt`, policy.Prompt},
		{"conditional contains unmatched segment", `pwd && uniq sample.txt`, policy.Prompt},
		{"nested substitution contains unmatched segment", `cat -- "$(cat -- "$(uniq sample.txt)")"`, policy.Prompt},
		{"substitution can set options", `rg "$(cat options.txt)" sample.txt`, policy.Prompt},
		{"expanded command", `"$PROGRAM" sample.txt`, policy.Prompt},
		{"output redirect", `cat sample.txt > output.txt`, policy.Prompt},
		{"input redirect", `wc -l < sample.txt`, policy.Prompt},
		{"expanded redirect", `pwd > "$TARGET"`, policy.Prompt},
		{"unclosed quote", `cat "sample.txt`, policy.Prompt},
		{"unfinished pipe", `pwd |`, policy.Prompt},
		{"rg preprocessor", `rg --pre cat needle sample.txt`, policy.Prompt},
		{"rg preprocessor with attached value", `rg --pre=cat needle sample.txt`, policy.Prompt},
		{"fd execute", `fd -x cat`, policy.Prompt},
		{"git external diff", `git diff --ext-diff`, policy.Prompt},
		{"git output file", `git diff --output=changes.txt`, policy.Prompt},
		{"git mutating subcommand", `git add sample.txt`, policy.Prompt},
		{"find execute", `find . -exec cat {} +`, policy.Prompt},
		{"find execute after separator", `find -- . -execdir cat {} +`, policy.Prompt},
		{"find delete", `find . -delete`, policy.Prompt},
		{"find output file", `find . -type f -fprint output.txt`, policy.Prompt},
		{"find expanded starting path", `find * -type f`, policy.Prompt},
		{"find missing predicate argument", `find . -name`, policy.Prompt},
		{"sed missing flag", `sed '10,20p' file.go`, policy.Prompt},
		{"sed different flag", `sed -E '10,20p' file.go`, policy.Prompt},
		{"sed leading in-place flag", `sed -i -n '10,20p' file.go`, policy.Prompt},
		{"sed trailing in-place flag", `sed -n '10,20p' file.go -i`, policy.Prompt},
		{"sed leading expression flag", `sed -n -e '10,20p' file.go`, policy.Prompt},
		{"sed trailing expression flag", `sed -n '10,20p' file.go -e p`, policy.Prompt},
		{"sed leading script file flag", `sed -n -f script.sed file.go`, policy.Prompt},
		{"sed trailing script file flag", `sed -n '10,20p' file.go -f script.sed`, policy.Prompt},
		{"sed misplaced separator", `sed -n '10,20p' file.go -- -i`, policy.Prompt},
		{"sed write command", `sed -n '10,20w output.txt' file.go`, policy.Prompt},
		{"sed execute command", `sed -n '10,20e pwd' file.go`, policy.Prompt},
		{"sed multiline script", "sed -n '10,20p\n' file.go", policy.Prompt},
		{"sed single-line address", `sed -n '10p' file.go`, policy.Prompt},
		{"sed nonnumeric address", `sed -n '10,$p' file.go`, policy.Prompt},
		{"sed zero address", `sed -n '0,20p' file.go`, policy.Prompt},
		{"sed leading-zero address", `sed -n '10,020p' file.go`, policy.Prompt},
		{"sed expanded script", `sed -n "$SCRIPT" file.go`, policy.Prompt},
		{"sed expanded filename", `sed -n '10,20p' -- "$FILE"`, policy.Prompt},
		{"sed empty filename", `sed -n '10,20p' -- ''`, policy.Prompt},
		{"sed output redirect", `sed -n '10,20p' file.go > output.txt`, policy.Prompt},
		{"sed unapproved pipeline segment", `uniq file.go | sed -n '10,20p'`, policy.Prompt},
		{"sort output file", `sort -uooutput.txt sample.txt`, policy.Prompt},
		{"sort output long option", `sort --output=output.txt sample.txt`, policy.Prompt},
		{"sort external program", `sort --compress-program=cat sample.txt`, policy.Prompt},
		{"git ls-files recursion", `git ls-files --recurse-submodules`, policy.Prompt},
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
