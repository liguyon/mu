package ctxmgr

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/liguyon/mu/internal/core"
)

// Counter meters complete requests and individual text fragments.
type Counter interface {
	Count(core.Request) (int, error)
	Pieces(string) ([]core.Piece, error)
}

// Kind selects the tool result's preview layout.
type Kind int

// Supported tool result kinds.
const (
	Other Kind = iota
	FileRead
	Command
)

// ArtifactRef identifies the stored full text of an oversized fragment.
type ArtifactRef struct {
	ID   string // Bare alias, such as a17.
	Path string // Real path to the artifact.
}

// ResultSource describes how to retrieve the original tool output.
type ResultSource struct {
	Outline   func() []string // Optional declaration rows for an unbounded workspace read.
	Artifact  ArtifactRef
	FilePath  string
	Kind      Kind
	FirstLine int // One-based source line of the first returned line.
	ExitCode  int
}

// Ingest caps a tool result before it enters the model-visible history.
func Ingest(raw string, source ResultSource, budget Budget, counter Counter) (string, error) {
	preview, err := ingest(raw, source, budget.PerResultCap, counter)
	return preview.Text, err
}

// IngestInput caps user text and reports whether it was shortened.
func IngestInput(raw string, ref ArtifactRef, budget Budget, counter Counter) (text string, truncated bool, err error) {
	preview, err := ingest(raw, ResultSource{Kind: Other, Artifact: ref}, budget.InputCap, counter)
	return preview.Text, preview.Marker != "", err
}

func ingest(raw string, source ResultSource, capTokens int, counter Counter) (Preview, error) {
	pieces, err := counter.Pieces(raw)
	if err != nil {
		return Preview{}, err
	}
	return PreviewFragment(raw, pieces, source, capTokens, counter.Pieces)
}

// Preview contains the model-visible fragment and its exact elision marker.
// Marker is empty when the fragment fits without clipping.
type Preview struct {
	Text           string
	Marker         string
	Retrieval      string // Path and omitted line range included in Marker.
	OriginalTokens int
	RetainedTokens int // Token count of Text, including the marker if present.
	Outlined       bool
}

// PreviewFragment caps previously tokenized text, using tokenize to check the
// size of candidate previews that include a retrieval marker.
func PreviewFragment(raw string, pieces []core.Piece, source ResultSource, capTokens int, tokenize func(string) ([]core.Piece, error)) (Preview, error) {
	if len(pieces) <= capTokens {
		return Preview{Text: raw, OriginalTokens: len(pieces), RetainedTokens: len(pieces)}, nil
	}
	if source.Kind == FileRead && source.FilePath == "" {
		return Preview{}, errors.New("oversized file read requires a source path")
	}
	if source.Kind != FileRead && (source.Artifact.ID == "" || source.Artifact.Path == "") {
		return Preview{}, errors.New("oversized text requires an artifact ID and path")
	}
	if source.Kind == FileRead && source.Outline != nil {
		preview, err := previewOutline(source, strings.Count(raw, "\n"), capTokens, tokenize)
		if err != nil || preview.Outlined {
			preview.OriginalTokens = len(pieces)
			return preview, err
		}
	}
	offsets, err := pieceOffsets(raw, pieces)
	if err != nil {
		return Preview{}, err
	}
	layout := previewLayout{raw: raw, offsets: offsets, source: source, lineEnds: []int{0}}
	end := 0
	for line := range strings.Lines(raw) {
		end += len(line)
		layout.lineEnds = append(layout.lineEnds, end)
	}
	preview, err := layout.fit(capTokens, tokenize)
	if err != nil {
		return Preview{}, err
	}
	preview.OriginalTokens = len(pieces)
	return preview, nil
}

func previewOutline(source ResultSource, lines, capTokens int, tokenize func(string) ([]core.Piece, error)) (Preview, error) {
	rows := source.Outline()
	if len(rows) == 0 {
		return Preview{}, nil
	}
	marker := fmt.Sprintf("[Go outline · %d source lines · use read with start_line and end_line for source. Read large ranges in chunks.]\n", lines)
	retrieval := fmt.Sprintf("%s source lines 1-%d", source.FilePath, lines)
	for n := len(rows); n > 0; n /= 2 {
		text := marker + strings.Join(rows[:n], "\n") + "\n"
		if n < len(rows) {
			text += "[More declarations omitted.]\n"
		}
		pieces, err := tokenize(text)
		if err != nil {
			return Preview{}, err
		}
		if len(pieces) <= capTokens {
			return Preview{Text: text, Marker: marker, Retrieval: retrieval, RetainedTokens: len(pieces), Outlined: true}, nil
		}
	}
	return Preview{}, nil
}

// pieceOffsets maps token boundaries back into the original bytes. Tokenizers
// may add special pieces before or after the text.
func pieceOffsets(raw string, pieces []core.Piece) ([]int, error) {
	var joined strings.Builder
	offsets := make([]int, 1, len(pieces)+1)
	for _, piece := range pieces {
		joined.WriteString(piece.Text)
		offsets = append(offsets, joined.Len())
	}
	start := strings.Index(joined.String(), raw)
	if start < 0 {
		return nil, errors.New("token pieces do not cover the original text")
	}
	for i, offset := range offsets {
		offsets[i] = min(max(offset-start, 0), len(raw))
	}
	return offsets, nil
}

type previewLayout struct {
	raw      string
	offsets  []int
	lineEnds []int // Includes byte zero, followed by each line's end.
	source   ResultSource
}

type previewCut struct {
	headEnd   int
	tailStart int
}

func (p previewLayout) fit(capTokens int, tokenize func(string) ([]core.Piece, error)) (Preview, error) {
	empty := previewCut{tailStart: len(p.raw)}
	fallback := p.preview(empty)
	pieces, err := tokenize(fallback.Text)
	if err != nil {
		return Preview{}, err
	}
	if len(pieces) > capTokens && p.source.Outline != nil {
		p.source.Outline = nil
		return p.fit(capTokens, tokenize)
	}
	fallback.RetainedTokens = len(pieces)
	if fallback.RetainedTokens > capTokens {
		return Preview{}, fmt.Errorf("elision marker exceeds the %d-token cap", capTokens)
	}

	// Combining the marker and retained text can change token boundaries.
	// Recount the actual preview and reduce the content allowance if needed.
	lastCut := empty
	for allowance := capTokens - fallback.RetainedTokens; allowance > 0; {
		cut := p.cut(allowance)
		if cut == lastCut {
			allowance--
			continue
		}
		lastCut = cut
		preview := p.preview(cut)
		pieces, err := tokenize(preview.Text)
		if err != nil {
			return Preview{}, err
		}
		excess := len(pieces) - capTokens
		if excess <= 0 {
			preview.RetainedTokens = len(pieces)
			return preview, nil
		}
		allowance -= excess
	}
	return fallback, nil
}

func (p previewLayout) cut(allowance int) previewCut {
	tokenCount := len(p.offsets) - 1
	// Keep at least one token between the head and tail allowances.
	allowance = min(allowance, tokenCount-1)
	if p.source.Kind == FileRead {
		return previewCut{headEnd: p.headEnd(allowance), tailStart: len(p.raw)}
	}

	const percent = 100
	const commandHead = 25
	const otherHead = 70
	headShare := otherHead
	if p.source.Kind == Command {
		headShare = commandHead
	}
	headTokens := allowance * headShare / percent
	tailTokens := allowance - headTokens
	return previewCut{headEnd: p.headEnd(headTokens), tailStart: p.tailStart(tailTokens)}
}

func (p previewLayout) headEnd(tokens int) int {
	end := p.offsets[tokens]
	line := sort.SearchInts(p.lineEnds, end+1) - 1
	if line > 0 {
		return p.lineEnds[line]
	}
	for end > 0 && end < len(p.raw) && !utf8.RuneStart(p.raw[end]) {
		tokens--
		end = p.offsets[tokens]
	}
	return end
}

func (p previewLayout) tailStart(tokens int) int {
	first := len(p.offsets) - 1 - tokens
	start := p.offsets[first]
	line := sort.SearchInts(p.lineEnds, start)
	if line < len(p.lineEnds)-1 {
		return p.lineEnds[line]
	}
	for start > 0 && start < len(p.raw) && !utf8.RuneStart(p.raw[start]) {
		first++
		start = p.offsets[first]
	}
	return start
}

func (p previewLayout) preview(cut previewCut) Preview {
	headLine := sort.SearchInts(p.lineEnds, cut.headEnd)
	tailLine := sort.SearchInts(p.lineEnds, cut.tailStart)
	headOnLine := p.lineEnds[headLine] == cut.headEnd
	tailOnLine := p.lineEnds[tailLine] == cut.tailStart
	var omitted string
	if headOnLine && tailOnLine {
		omitted = fmt.Sprintf("%d lines elided", tailLine-headLine)
	} else {
		first := sort.SearchInts(p.offsets, cut.headEnd+1)
		last := sort.SearchInts(p.offsets, cut.tailStart)
		omitted = fmt.Sprintf("%d tokens elided", last-first+1)
	}

	prefix := ""
	if cut.headEnd > 0 && p.raw[cut.headEnd-1] != '\n' {
		prefix = "\n"
	}
	firstOmitted := headLine
	if headOnLine {
		firstOmitted++
	}
	var marker, retrieval string
	if p.source.Kind == FileRead {
		firstLine := max(p.source.FirstLine, 1)
		firstShown := min(headLine, 1)
		total := len(p.lineEnds) - 1
		retrieval = fmt.Sprintf("%s source lines %d-%d", p.source.FilePath, firstLine+firstOmitted-1, firstLine+total-1)
		hint := ""
		if p.source.Outline != nil {
			hint = " · use read with start_line and end_line"
		}
		marker = fmt.Sprintf("%s[lines %d-%d of %d · %s · %s%s]\n", prefix, firstShown, headLine, total, omitted, retrieval, hint)
	} else {
		retrieval = fmt.Sprintf("@%s lines %d-%d · %s", p.source.Artifact.ID, firstOmitted, tailLine, p.source.Artifact.Path)
		if p.source.Kind == Command {
			omitted = fmt.Sprintf("exit code %d · %s", p.source.ExitCode, omitted)
		}
		marker = fmt.Sprintf("%s[%s · %s]\n", prefix, omitted, retrieval)
	}
	return Preview{Text: p.raw[:cut.headEnd] + marker + p.raw[cut.tailStart:], Marker: marker, Retrieval: retrieval}
}
