package ui_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/liguyon/mu/internal/agent"
	"github.com/liguyon/mu/internal/ui"
)

func TestTranscriptStartsAtTopAndFollowsWhenFull(t *testing.T) {
	t.Parallel()
	d := openUIWithFooter(t, ui.FooterInfo{Workspace: t.TempDir(), Model: "test-model"})
	d.typeText("initial request")
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: "initial request"})
	d.event(agent.TextDelta{Text: "short reply"})
	d.event(agent.Done{Reason: agent.ModelFinished})
	view := d.model.View()
	rows := strings.Split(ansi.Strip(view.Content), "\n")
	if len(rows) != 40 {
		t.Fatalf("rendered rows = %d, want 40", len(rows))
	}
	for i, want := range []string{"~ Tools: none", "", "› initial request", "", "• short reply", ""} {
		if got := strings.TrimSpace(rows[i]); got != want {
			t.Errorf("transcript row %d = %q, want %q", i, got, want)
		}
	}
	checkPromptRow(t, d, 40, "›")

	for i := range 60 {
		d.event(agent.Trace{Kind: "warn", Text: fmt.Sprintf("entry %02d", i)})
	}
	d.shows("entry 59")
	d.key(tea.KeyPgUp, 0)
	before, _, _ := strings.Cut(d.model.View().Content, "\n")
	d.event(agent.Trace{Kind: "warn", Text: "entry 60"})
	after, _, _ := strings.Cut(d.model.View().Content, "\n")
	if after != before {
		t.Errorf("top row changed while paged back from %q to %q", before, after)
	}
	d.hides("entry 60")
	for range 2 {
		d.key(tea.KeyPgDown, 0)
	}
	d.shows("entry 60")
	checkPromptRow(t, d, 40, "›")
}

func TestUserInputBackgrounds(t *testing.T) {
	t.Parallel()
	d := openUI(t)
	const width = 24
	d.model, _ = d.model.Update(tea.WindowSizeMsg{Width: width, Height: 20})
	d.typeText(strings.Repeat("x", width+5))
	d.key(tea.KeyEnter, 0)
	d.event(agent.UserRecorded{Display: strings.Repeat("x", width+5)})
	d.event(agent.TextDelta{Text: "assistant reply"})
	d.event(agent.Done{Reason: agent.ModelFinished})
	d.typeText("first draft row")
	d.key(tea.KeyEnter, tea.ModAlt)
	d.typeText("second draft row")

	background := regexp.MustCompile(`\x1b\[(?:[0-9;:]*[;:])?(?:4[0-8]|10[0-7])(?:[;:][0-9;:]*)?m`)
	inputRows := 0
	for row := range strings.SplitSeq(d.model.View().Content, "\n") {
		plain := ansi.Strip(row)
		switch {
		case strings.Contains(plain, "xxx"), strings.Contains(plain, "draft row"):
			inputRows++
			if !background.MatchString(row) || ansi.StringWidth(row) != width {
				t.Errorf("want a full-width background on %q", row)
			}
		case strings.Contains(plain, "assistant reply"):
			if background.MatchString(row) {
				t.Errorf("assistant row has a background: %q", row)
			}
		}
	}
	if inputRows != 4 {
		t.Errorf("found %d user input rows, want two for the message and two for the draft", inputRows)
	}
}
