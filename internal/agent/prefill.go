package agent

import (
	"context"
	"errors"

	"github.com/liguyon/mu/internal/core"
)

// PrefillEstimate reports new prompt tokens to process and estimated seconds,
// when a duration can be determined.
type PrefillEstimate struct {
	Seconds *float64
	Tokens  int
}

// EstimatePrefill compares two requests while the agent is idle. A nil previous
// request estimates a full prefill.
func (*Agent) EstimatePrefill(context.Context, *core.Request, core.Request) (PrefillEstimate, error) {
	return PrefillEstimate{}, errors.New("prefill estimation is unimplemented")
}
