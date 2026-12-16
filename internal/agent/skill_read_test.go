package agent_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/policy"
	"github.com/liguyon/mu/internal/session"
	"github.com/liguyon/mu/internal/skill"
	"github.com/liguyon/mu/internal/tool"
)

type skillArtifactResolver struct {
	*session.Session
	*skill.Registry
}

func TestClippedSkillReadHasRetrievableArtifact(t *testing.T) {
	t.Parallel()
	read := core.ToolCall{ID: "skill", Name: "read", Arguments: `{"path":"skill:guide"}`}
	model := &scriptedModel{steps: []modelStep{reply("", read), reply("Done")}}
	f := newFixture(t, model, 2)
	user := t.TempDir()
	dir := filepath.Join(user, "guide")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const lineCount = 300
	putFile(t, dir, "SKILL.md", numberedFixture(lineCount))
	f.tools = tool.New(f.root, skillArtifactResolver{f.log, skill.New(f.root, user)})
	f.agent = agent.New(model, f.log, f.tools, policy.PromptPolicy{}, f.opts)
	submit(t, f.agent, agent.Input{Text: "Read the guide"})
	outcome := collectTurn(t, f)
	checkStop(t, f, outcome.done, agent.ModelFinished, "model finished")

	log := reopenSession(t, f.log)
	got := results(log)
	if len(got) != 1 {
		t.Fatalf("got %d results, want one", len(got))
	}
	result := got[0]
	if result.IsError || result.Truncation == "" || result.ArtifactID == "" {
		t.Fatalf("result = %+v, want a clipped skill read with an artifact", *result)
	}
	alias := "@" + result.ArtifactID
	header, _, _ := strings.Cut(result.Text, "\n")
	if len(result.Text) > f.opts.Budget.PerResultCap || !strings.Contains(header, dir) || !strings.Contains(result.Truncation, alias) {
		t.Errorf("preview must fit the cap and include the directory header and artifact alias")
	}
	full := readFile(t, log.ArtifactPath(result.ArtifactID))
	checkOmittedRead(t, f, alias, artifactLine(full, 151), 151, 151)
	if !strings.Contains(artifactLine(full, 151), fmt.Sprintf("Fixture line %03d", 150)) {
		t.Error("artifact does not retain the middle of the skill body")
	}
}

func artifactLine(text string, number int) string {
	for line := range strings.Lines(text) {
		number--
		if number == 0 {
			return line
		}
	}
	return ""
}
