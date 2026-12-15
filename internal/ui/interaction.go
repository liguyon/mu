package ui

import (
	"context"

	tea "charm.land/bubbletea/v2"
)

type interaction interface{ interactionState() }

type editing struct{}

func (editing) interactionState() {}

type runningTurn struct {
	approval *approval
	canceled bool
}

func (*runningTurn) interactionState() {}

type runningOperation struct {
	cancel              context.CancelFunc
	confirmation        *confirmation
	activity            string
	acceptsConfirmation bool
	canceled            bool
}

func (*runningOperation) interactionState() {}

func (m *model) isEditing() bool {
	_, ok := m.interaction.(editing)
	return ok
}

func (m *model) canEditPrompt() bool {
	switch m.interaction.(type) {
	case editing, *modelCatalogLookup, *modelSwitch, *turnAdmission:
		return true
	}
	return false
}

func (m *model) startOperation(activity string, acceptsConfirmation bool, run func(context.Context, *runningOperation) tea.Msg) tea.Cmd {
	ctx, cancel := context.WithCancel(m.ctx)
	op := &runningOperation{activity: activity, cancel: cancel, acceptsConfirmation: acceptsConfirmation}
	m.interaction = op
	m.clearPrompt()
	return func() tea.Msg { return run(ctx, op) }
}

func (m *model) finishOperation(owner *runningOperation) bool {
	if owner == nil || m.interaction != owner {
		return false
	}
	owner.cancel()
	m.interaction = editing{}
	return true
}

func (m *model) interruptInteraction() {
	switch state := m.interaction.(type) {
	case editing:
		m.modelStatus = ""
		m.clearPrompt()
	case *modelCatalogLookup:
		m.dismissModelCatalog(state)
	case *modelSwitch:
		state.canceled = true
		state.cancel()
	case *skillInvocation:
		m.interaction = editing{}
	case *turnAdmission:
		state.cancel()
		m.interaction = editing{}
	case *sessionPicker, *forkPicker:
		m.interaction = editing{}
	case *runningTurn:
		if !state.canceled {
			state.canceled = true
			m.clearApproval(state)
			m.agent.Interrupt()
		}
	case *runningOperation:
		if !state.canceled {
			state.canceled = true
			state.confirmation = nil
			state.cancel()
			m.agent.Interrupt()
		}
	}
}

func (m *model) routeInput(msg tea.Msg) tea.Cmd {
	if m.inspection.selected != nil {
		return nil
	}
	key, isKey := msg.(tea.KeyPressMsg)
	paste, isPaste := msg.(tea.PasteMsg)
	switch state := m.interaction.(type) {
	case editing, *modelCatalogLookup, *modelSwitch, *turnAdmission:
		return m.routeEditingInput(msg)
	case *runningTurn:
		if a := state.approval; a != nil {
			if isKey {
				m.onApprovalKey(state, key)
			} else if isPaste {
				a.paste(paste.Content)
			}
		}
	case *sessionPicker:
		if isKey {
			return m.onPickerKey(state, key)
		}
	case *forkPicker:
		if isKey {
			return m.onForkPickerKey(state, key)
		}
	case *runningOperation:
		if isKey {
			state.onKey(key)
		}
	}
	return nil
}

func (m *model) routeEditingInput(msg tea.Msg) tea.Cmd {
	admission, admitting := m.interaction.(*turnAdmission)
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		cmd = m.onInputKey(msg)
	case tea.PasteMsg:
		m.pastePrompt(msg.Content)
	}
	if admitting {
		admission.observeDraft(m.input.text)
	}
	if cmd == nil && m.isEditing() {
		return m.refreshCompletion()
	}
	return cmd
}
