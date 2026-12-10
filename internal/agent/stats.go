package agent

import (
	"errors"

	"github.com/liguyon/mu/internal/core"
)

// TokenCost is the measured token count for a named schema, skill, or file.
type TokenCost struct {
	Name   string
	Tokens int
}

// HeadStats accounts for the frozen system message and tool schemas.
type HeadStats struct {
	Core          int
	Schemas       int
	UserContent   int
	Total         int
	Cap           int
	UserAllowance int
}

// HistoryCost describes one model-visible history fragment.
type HistoryCost struct {
	Role   core.Role
	Label  string
	Tokens int
}

// StatsReport describes the active session and optionally a workspace file.
//
//nolint:govet // Group diagnostic fields by meaning.
type StatsReport struct {
	Head            HeadStats
	Schemas         []TokenCost
	SkillIndex      []TokenCost
	OversizedSkills []TokenCost
	History         []HistoryCost
	Wq              int
	FoldTrigger     int
	FoldCount       int
	FoldExhausted   bool
	Path            *TokenCost
}

// Stats measures the active session and, if supplied, a workspace file.
func (*Agent) Stats(string) (StatsReport, error) {
	return StatsReport{}, errors.New("stats are unavailable")
}
