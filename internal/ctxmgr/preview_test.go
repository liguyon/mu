package ctxmgr_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

type previewOverheadCounter struct {
	fourByteCounter
}

func (c previewOverheadCounter) Pieces(text string) ([]core.Piece, error) {
	pieces, err := c.fourByteCounter.Pieces(text)
	// Model a tokenizer whose count changes at the preview joins.
	if strings.HasPrefix(text, "record ") && strings.Contains(text, "lines elided") {
		pieces = append(pieces, make([]core.Piece, 32)...)
	}
	return pieces, err
}

func TestIngestRecountsCombinedPreview(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	lines := outputLines()
	raw := strings.Join(lines, "")
	source := ctxmgr.ResultSource{Kind: ctxmgr.Other, Artifact: testArtifact()}
	counter := previewOverheadCounter{}
	preview, err := ctxmgr.Ingest(raw, source, budget, counter)
	if err != nil {
		t.Fatal(err)
	}
	pieces, err := counter.Pieces(preview)
	if err != nil {
		t.Fatal(err)
	}
	if len(pieces) > budget.PerResultCap {
		t.Errorf("combined preview uses %d tokens, want at most %d", len(pieces), budget.PerResultCap)
	}
	checkArtifactPreview(t, preview, lines, 70, "")
}

func TestIngestKeepsUTF8AtTokenCuts(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	raw := strings.Repeat("界", 3000)
	source := ctxmgr.ResultSource{Kind: ctxmgr.FileRead, FilePath: "/work/notes.txt", FirstLine: 40}
	preview, err := ctxmgr.Ingest(raw, source, budget, fourByteCounter{})
	if err != nil {
		t.Fatal(err)
	}
	head, marker, found := strings.Cut(preview, "\n")
	if !found || head == "" || !utf8.ValidString(preview) || len(head)%4 != 0 || !strings.HasPrefix(raw, head) {
		t.Fatal("want a nonempty prefix ending at both a UTF-8 and token boundary")
	}
	checkMarker(t, marker, "lines 1-1 of 1", "tokens elided", source.FilePath, "40-40")
	checkPreviewCap(t, preview, budget.PerResultCap)
}

func TestArtifactPreviewIdentifiesPartiallyOmittedLine(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	raw := strings.Repeat("plain output ", 1000)
	source := ctxmgr.ResultSource{Kind: ctxmgr.Other, Artifact: testArtifact()}
	counter := fourByteCounter{}
	pieces, err := counter.Pieces(raw)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := ctxmgr.PreviewFragment(raw, pieces, source, budget.PerResultCap, counter.Pieces)
	if err != nil {
		t.Fatal(err)
	}
	checkMarker(t, preview.Marker, "tokens elided", "@"+source.Artifact.ID, "lines 1-1", source.Artifact.Path)
	checkPreviewCap(t, preview.Text, budget.PerResultCap)
}
