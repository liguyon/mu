package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/liguyon/mu/internal/core"
	"github.com/liguyon/mu/internal/ctxmgr"
)

func (a *Agent) recordInput(ctx context.Context, input Input) turnStop {
	preview, artifactID, stop := a.ingest(ctx, input.Text, ctxmgr.ResultSource{}, a.options.Budget.InputCap, false)
	if stop.reason != "" {
		return stop
	}
	user := &core.User{Text: preview.Text, Truncation: preview.Marker, ArtifactID: artifactID}
	if input.Invocation != "" {
		user.Display = fmt.Sprintf("%s · %d tok", input.Invocation, preview.OriginalTokens)
	} else if input.Display != input.Text {
		user.Display = input.Display
	}
	if err := a.log.Append(user); err != nil {
		return failed(PersistenceError, fmt.Errorf("append user input: %w", err))
	}
	if input.Invocation != "" {
		a.events <- UserRecorded{Display: user.Display}
	}
	if preview.Marker != "" {
		if err := a.recordTrace("cut", strings.TrimSpace(preview.Marker)); err != nil {
			return failed(PersistenceError, fmt.Errorf("append input cut trace: %w", err))
		}
	}
	return turnStop{}
}

func (a *Agent) ingest(ctx context.Context, raw string, source ctxmgr.ResultSource, capTokens int, retainFull bool) (ctxmgr.Preview, string, turnStop) {
	if retainFull {
		ref, err := a.storeArtifact(raw)
		if err != nil {
			return ctxmgr.Preview{}, "", failed(PersistenceError, err)
		}
		source.Artifact = ref
	}
	tokenize := func(text string) ([]core.Piece, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return a.model.Tokenize(ctx, text)
	}
	pieces, err := tokenize(raw)
	if err != nil {
		return ctxmgr.Preview{}, "", modelFailure(ctx, TokenCountError, err)
	}
	if len(pieces) > capTokens && source.Kind != ctxmgr.FileRead && source.Artifact.ID == "" {
		ref, storeErr := a.storeArtifact(raw)
		if storeErr != nil {
			return ctxmgr.Preview{}, "", failed(PersistenceError, storeErr)
		}
		source.Artifact = ref
	}
	preview, err := ctxmgr.PreviewFragment(raw, pieces, source, capTokens, tokenize)
	if err != nil {
		return ctxmgr.Preview{}, "", modelFailure(ctx, TokenCountError, err)
	}
	return preview, source.Artifact.ID, turnStop{}
}

func (a *Agent) storeArtifact(raw string) (ctxmgr.ArtifactRef, error) {
	id, err := a.log.ReserveArtifact()
	if err != nil {
		return ctxmgr.ArtifactRef{}, fmt.Errorf("reserve artifact: %w", err)
	}
	if err := a.log.WriteArtifact(id, []byte(raw)); err != nil {
		return ctxmgr.ArtifactRef{}, fmt.Errorf("write artifact @%s: %w", id, err)
	}
	return ctxmgr.ArtifactRef{ID: id, Path: a.log.ArtifactPath(id)}, nil
}
