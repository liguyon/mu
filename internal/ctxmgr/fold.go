package ctxmgr

import "github.com/liguyon/mu/internal/core"

// FoldMeter supplies fragment counts and retrieval paths for a fold plan.
type FoldMeter struct {
	Pieces       func(string) ([]core.Piece, error)
	ArtifactPath func(string) string
	Counts       map[string]int
}

// PlanFold proposes a batch of masks for a measured prompt.
func PlanFold(_ []core.Event, _ Budget, _ int, _ FoldMeter) (core.Fold, error) {
	return core.Fold{}, nil
}
