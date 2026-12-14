package ui

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
)

type activityClock struct{ start time.Time }

type activityTick struct{ clock *activityClock }

func (m *model) nextActivityTick() tea.Cmd {
	ctx, clock := m.ctx, m.activityClock
	return func() tea.Msg {
		timer := time.NewTimer(time.Second - time.Since(clock.start)%time.Second)
		defer timer.Stop()
		select {
		case <-timer.C:
			return activityTick{clock: clock}
		case <-ctx.Done():
			return nil
		}
	}
}

func (m *model) activityLabel() string {
	if s := m.startup; s != nil && s.phase != "" {
		return s.phase
	}
	if m.activeApproval() != nil {
		return "awaiting approval"
	}
	if _, ok := m.interaction.(*skillInvocation); ok {
		return "loading skill"
	}
	if _, ok := m.interaction.(*turnAdmission); ok {
		return "Checking model"
	}
	if op, ok := m.interaction.(*runningOperation); ok && op.activity != "" {
		return op.activity
	}
	return m.activity
}

func (m *model) hasModelStatus() bool {
	switch m.interaction.(type) {
	case *modelCatalogLookup, *modelSwitch, *turnAdmission:
		return true
	}
	return m.modelStatus != "" || m.startup != nil
}

func (m *model) activityLine() string {
	switch op := m.interaction.(type) {
	case *modelCatalogLookup:
		return "Reading model catalog"
	case *modelSwitch:
		label := "Preparing model"
		if op.canceled {
			label = "Canceling model preparation"
		} else if m.modelStatus != "" {
			label = m.modelStatus
		}
		return label + " · " + oneLineModelText(op.id)
	}
	if m.modelStatus != "" {
		return m.modelStatus
	}
	if m.startup != nil && m.startup.phase == "" {
		return "Choose a model with /model"
	}
	label := m.activityLabel()
	if m.activityClock == nil || (m.startup != nil && m.startup.attempt == nil) {
		return label
	}
	seconds := int64(time.Since(m.activityClock.start) / time.Second)
	if seconds < 60 {
		return fmt.Sprintf("%s · %ds", label, seconds)
	}
	return fmt.Sprintf("%s · %dm%02ds", label, seconds/60, seconds%60)
}
