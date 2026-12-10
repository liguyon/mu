package ctxmgr_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/liguyon/mu/internal/config"
	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

const artifactID = "a17"
const artifactPath = "/work/project/.mu/sessions/example/artifacts/" + artifactID

type fourByteCounter struct {
	err error
}

func (fourByteCounter) Count(core.Request) (int, error) {
	return 0, errors.New("ingestion must use fragment tokenization")
}

func (c fourByteCounter) Pieces(text string) ([]core.Piece, error) {
	if c.err != nil {
		return nil, c.err
	}
	const width = 4
	pieces := make([]core.Piece, 0, (len(text)+width-1)/width)
	for i := 0; i < len(text); i += width {
		pieces = append(pieces, core.Piece{ID: i / width, Text: text[i:min(i+width, len(text))]})
	}
	return pieces, nil
}

func TestIngestPassThrough(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	sources := []ctxmgr.ResultSource{
		{Kind: ctxmgr.FileRead, FilePath: "/work/project/notes.txt", FirstLine: 1},
		{Kind: ctxmgr.Command, Artifact: testArtifact(), ExitCode: 7},
		{Kind: ctxmgr.Other, Artifact: testArtifact()},
	}
	for _, source := range sources {
		for _, raw := range []string{"", "Short result.\n", strings.Repeat("x", 4*budget.PerResultCap)} {
			got, err := ctxmgr.Ingest(raw, source, budget, fourByteCounter{})
			if err != nil || got != raw {
				t.Errorf("Ingest kind %v with %d bytes: got %d bytes, err %v, want exact output", source.Kind, len(raw), len(got), err)
			}
		}
	}
}

func TestIngestArtifactPreviews(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	lines := outputLines()
	raw := strings.Join(lines, "")
	for _, tc := range []struct {
		name        string
		metadata    string
		kind        ctxmgr.Kind
		headPercent int
	}{
		{name: "command", kind: ctxmgr.Command, headPercent: 25, metadata: "exit code 7"},
		{name: "other", kind: ctxmgr.Other, headPercent: 70},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := ctxmgr.ResultSource{Kind: tc.kind, Artifact: testArtifact(), ExitCode: 7}
			got, err := ctxmgr.Ingest(raw, source, budget, fourByteCounter{})
			if err != nil {
				t.Fatal(err)
			}
			checkPreviewCap(t, got, budget.PerResultCap)
			checkArtifactPreview(t, got, lines, tc.headPercent, tc.metadata)
		})
	}
}

func TestIngestFileWindow(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	lines := outputLines()
	source := ctxmgr.ResultSource{
		Kind: ctxmgr.FileRead, FilePath: "/work/project/notes.txt", FirstLine: 40,
	}
	got, err := ctxmgr.Ingest(strings.Join(lines, ""), source, budget, fourByteCounter{})
	if err != nil {
		t.Fatal(err)
	}
	checkPreviewCap(t, got, budget.PerResultCap)
	kept, marker := takePreviewHead(got, lines)
	if kept == 0 || kept >= len(lines) {
		t.Fatalf("want a leading window of whole lines, got %d lines", kept)
	}
	checkMarker(t, marker,
		fmt.Sprintf("lines 1-%d of %d", kept, len(lines)),
		fmt.Sprintf("%d lines elided", len(lines)-kept),
		source.FilePath,
		fmt.Sprintf("%d-%d", source.FirstLine+kept, source.FirstLine+len(lines)-1),
	)
	if strings.Contains(marker, "record ") {
		t.Errorf("file preview contains source content outside its leading window")
	}
}

func TestIngestCutsOversizedLineOnTokenBoundaries(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	raw := strings.Repeat("x", 4096) + strings.Repeat("y", 4096)
	source := ctxmgr.ResultSource{Kind: ctxmgr.Other, Artifact: testArtifact()}
	got, err := ctxmgr.Ingest(raw, source, budget, fourByteCounter{})
	if err != nil {
		t.Fatal(err)
	}
	checkPreviewCap(t, got, budget.PerResultCap)
	body := strings.TrimSpace(got)
	afterHead := strings.TrimLeft(body, "x")
	marker := strings.TrimRight(afterHead, "y")
	headBytes := len(body) - len(afterHead)
	tailBytes := len(afterHead) - len(marker)
	if headBytes == 0 || tailBytes == 0 || headBytes%4 != 0 || tailBytes%4 != 0 {
		t.Errorf("want nonempty head and tail ending on token boundaries, got %d and %d bytes", headBytes, tailBytes)
	}
	checkMarker(t, marker, "elided", "@"+artifactID, artifactPath)
}

func TestIngestInputCap(t *testing.T) {
	t.Parallel()
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	for _, raw := range []string{"Short request.\n", strings.Repeat("x", 4*budget.InputCap)} {
		got, cut, err := ctxmgr.IngestInput(raw, ctxmgr.ArtifactRef{}, budget, fourByteCounter{})
		if err != nil || cut || got != raw {
			t.Errorf("IngestInput with %d bytes: got %d bytes, cut %v, err %v, want exact input", len(raw), len(got), cut, err)
		}
	}

	lines := outputLines()
	got, cut, err := ctxmgr.IngestInput(strings.Join(lines, ""), testArtifact(), budget, fourByteCounter{})
	if err != nil || !cut {
		t.Fatalf("oversized input: cut %v, err %v, want a successful cut", cut, err)
	}
	checkPreviewCap(t, got, budget.InputCap)
	checkArtifactPreview(t, got, lines, 70, "")
}

func TestIngestTokenizationFailure(t *testing.T) {
	t.Parallel()
	tokenErr := errors.New("tokenizer unavailable")
	counter := fourByteCounter{err: tokenErr}
	budget := ctxmgr.NewBudget(config.MinimumWindow)
	source := ctxmgr.ResultSource{Kind: ctxmgr.Other, Artifact: testArtifact()}
	if _, err := ctxmgr.Ingest("output", source, budget, counter); !errors.Is(err, tokenErr) {
		t.Errorf("Ingest error = %v, want %v", err, tokenErr)
	}
	if _, _, err := ctxmgr.IngestInput("input", testArtifact(), budget, counter); !errors.Is(err, tokenErr) {
		t.Errorf("IngestInput error = %v, want %v", err, tokenErr)
	}
}

func testArtifact() ctxmgr.ArtifactRef {
	return ctxmgr.ArtifactRef{ID: artifactID, Path: artifactPath}
}

func outputLines() []string {
	lines := make([]string, 512)
	for i := range lines {
		lines[i] = fmt.Sprintf("record %03d abcdefghijklmnopqrst\n", i+1)
	}
	return lines
}

func checkPreviewCap(t *testing.T, preview string, capTokens int) {
	t.Helper()
	pieces, err := (fourByteCounter{}).Pieces(preview)
	if err != nil {
		t.Fatal(err)
	}
	if len(pieces) > capTokens {
		t.Errorf("preview uses %d tokens, want at most %d including the marker", len(pieces), capTokens)
	}
}

func takePreviewHead(preview string, lines []string) (int, string) {
	remaining := preview
	for i, line := range lines {
		var ok bool
		if remaining, ok = strings.CutPrefix(remaining, line); !ok {
			return i, remaining
		}
	}
	return len(lines), remaining
}

func checkArtifactPreview(t *testing.T, preview string, lines []string, headPercent int, metadata string) {
	t.Helper()
	head, remainder := takePreviewHead(preview, lines)
	marker := strings.TrimRight(remainder, "\n")
	tail := 0
	for i := len(lines) - 1; i >= head; i-- {
		var ok bool
		if marker, ok = strings.CutSuffix(marker, strings.TrimSuffix(lines[i], "\n")); !ok {
			break
		}
		marker = strings.TrimSuffix(marker, "\n")
		tail++
	}
	omitted := len(lines) - head - tail
	if head == 0 || tail == 0 || omitted <= 0 {
		t.Fatalf("want intact head and tail around an elision, got %d head, %d tail, %d omitted lines", head, tail, omitted)
	}
	gotPercent := 100 * head / (head + tail)
	if gotPercent < headPercent-5 || gotPercent > headPercent+5 {
		t.Errorf("head contains %d%% of retained lines, want about %d%%", gotPercent, headPercent)
	}
	checkMarker(t, marker, fmt.Sprintf("%d lines elided", omitted), "@"+artifactID, artifactPath, metadata)
	if strings.Contains(marker, "record ") {
		t.Error("preview contains source content outside its head and tail")
	}
}

func checkMarker(t *testing.T, marker string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(marker, part) {
			t.Errorf("marker %q does not include %q", marker, part)
		}
	}
}
