package agent

import (
	"errors"
	"time"

	"github.com/liguyon/mu/internal/core"
)

var errLifecycleUnavailable = errors.New("agent lifecycle is not implemented")

// SessionInfo is the metadata presented in the session picker.
type SessionInfo struct {
	StartedAt     time.Time
	ID            string
	Model         string
	FirstUserLine string
	PeakTokens    int
}

// SessionView contains the active session metadata and replayable events.
type SessionView struct {
	ID     string
	Model  string
	Quant  string
	Events []core.Event
	Wq     int
}

// New creates and activates a fresh session while idle.
func (a *Agent) New() error { return errLifecycleUnavailable }

// Resume prepares a workspace session and waits for cache cost confirmation.
func (a *Agent) Resume(_ string) error { return errLifecycleUnavailable }

// Reload prepares a new head and waits for cache cost confirmation.
func (a *Agent) Reload() error { return errLifecycleUnavailable }

// Sessions lists the workspace sessions.
func (a *Agent) Sessions() ([]SessionInfo, error) { return nil, errLifecycleUnavailable }

// CurrentSession returns a view of the active session.
func (a *Agent) CurrentSession() SessionView { return SessionView{} }
