package agent

import (
	"context"
	"errors"
	"math"

	"github.com/liguyon/mu/internal/core"
)

// PrefillEstimate reports new prompt tokens to process and estimated seconds,
// when a duration can be determined.
type PrefillEstimate struct {
	Seconds *float64
	Tokens  int
}

// EstimatePrefill compares the tokenized prompts for two requests while idle.
// A nil previous request estimates a full prefill.
func (a *Agent) EstimatePrefill(ctx context.Context, previous *core.Request, next core.Request) (PrefillEstimate, error) {
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		return PrefillEstimate{}, errors.New("agent is busy")
	}
	rate := a.lastPrefillRate
	a.mu.Unlock()

	var oldPieces []core.Piece
	var err error
	if previous != nil {
		oldPieces, err = a.countRequest(ctx, *previous)
		if err != nil {
			return PrefillEstimate{}, err
		}
	}
	newPieces, err := a.countRequest(ctx, next)
	if err != nil {
		return PrefillEstimate{}, err
	}
	if err := ctx.Err(); err != nil {
		return PrefillEstimate{}, err
	}
	cost := newSuffixTokens(oldPieces, newPieces)
	result := PrefillEstimate{Tokens: cost}
	if cost == 0 {
		seconds := 0.0
		result.Seconds = &seconds
	} else if validPrefillRate(rate) {
		seconds := float64(cost) / rate
		result.Seconds = &seconds
	}
	return result, nil
}

func (a *Agent) countRequest(ctx context.Context, req core.Request) ([]core.Piece, error) {
	prompt, err := a.model.Render(ctx, req)
	if err != nil {
		return nil, err
	}
	return a.model.Tokenize(ctx, prompt)
}

func newSuffixTokens(previous, next []core.Piece) int {
	shared := 0
	for shared < len(previous) && shared < len(next) && previous[shared].ID == next[shared].ID {
		shared++
	}
	return len(next) - shared
}

func validPrefillRate(rate float64) bool {
	return rate > 0 && !math.IsNaN(rate) && !math.IsInf(rate, 0)
}
