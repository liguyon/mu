package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/liguyon/mu/internal/agent"
)

// ModelEntry is the router information needed by the picker.
type ModelEntry struct {
	ID     string
	Status string
}

type modelPicker struct {
	entries []ModelEntry
	index   int
}

func (*modelPicker) interactionState() {}

type modelCatalogLookup struct {
	cancel context.CancelFunc
	id     string
}

func (*modelCatalogLookup) interactionState() {}

type modelCatalogResult struct {
	owner   *modelCatalogLookup
	err     error
	entries []ModelEntry
}

type modelSwitch struct {
	cancel   context.CancelFunc
	id       string
	canceled bool
}

func (*modelSwitch) interactionState() {}

type modelSwitchResult struct {
	owner   *modelSwitch
	err     error
	outcome agent.SessionOutcome
}

func (m *model) openModelPicker(entries []ModelEntry) {
	if len(entries) == 0 {
		m.modelStatus = "Model catalog is empty"
		return
	}
	active := slices.IndexFunc(entries, func(entry ModelEntry) bool { return entry.ID == m.footer.info.ModelID })
	m.interaction = &modelPicker{entries: entries, index: max(0, active)}
	m.completion = completion{}
}

func (m *model) onModelPickerKey(p *modelPicker, key tea.KeyPressMsg) tea.Cmd {
	switch key.Keystroke() {
	case "esc":
		m.interaction = editing{}
		return m.refreshCompletion()
	case "up":
		p.index = max(0, p.index-1)
	case "down":
		p.index = min(len(p.entries)-1, p.index+1)
	case "enter":
		m.interaction = editing{}
		return m.selectModel(p.entries[p.index].ID)
	}
	return nil
}

func (p *modelPicker) viewport(height int) int {
	return min(max(0, p.index-height+1), max(0, len(p.entries)-height))
}

func (p *modelPicker) rows(width, height int, active string) []string {
	start := p.viewport(height)
	rows := make([]string, 0, height)
	for i, entry := range p.entries[start:min(len(p.entries), start+height)] {
		marker := "  "
		if start+i == p.index {
			marker = "› "
		}
		label := marker + oneLineModelText(entry.ID) + " · " + oneLineModelText(entry.Status)
		if entry.ID == active {
			label += " · active"
		}
		rows = append(rows, fitLine(label, width))
	}
	return rows
}

func oneLineModelText(value string) string {
	var text strings.Builder
	for _, r := range value {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control) {
			escaped := strconv.QuoteRune(r)
			text.WriteString(escaped[1 : len(escaped)-1])
		} else {
			text.WriteRune(r)
		}
	}
	return text.String()
}

func (m *model) startModelCatalog(id string) tea.Cmd {
	if m.catalog == nil {
		m.modelStatus = "Model catalog is unavailable"
		return nil
	}
	if lookup, ok := m.interaction.(*modelCatalogLookup); ok {
		m.dismissModelCatalog(lookup)
	}
	if m.startup != nil && (m.startup.attempt != nil || m.startup.phase == loadingModel) {
		m.stopStartup("Model preparation canceled · " + retryModel)
	}
	ctx, cancel := context.WithCancel(m.ctx)
	lookup := &modelCatalogLookup{cancel: cancel, id: id}
	m.interaction, m.modelStatus = lookup, ""
	catalog := m.catalog
	return func() tea.Msg {
		entries, err := catalog(ctx)
		return modelCatalogResult{owner: lookup, entries: entries, err: err}
	}
}

func (m *model) dismissModelCatalog(lookup *modelCatalogLookup) {
	lookup.cancel()
	m.interaction = editing{}
}

func (m *model) finishModelCatalog(result modelCatalogResult) tea.Cmd {
	if result.owner == nil || m.interaction != result.owner || m.ctx.Err() != nil {
		return nil
	}
	m.dismissModelCatalog(result.owner)
	id := result.owner.id
	switch {
	case result.err != nil:
		m.modelStatus = "Read model catalog · " + oneLineModelText(result.err.Error())
	case id == "":
		m.openModelPicker(result.entries)
	case slices.ContainsFunc(result.entries, func(entry ModelEntry) bool { return entry.ID == id }):
		return m.selectModel(id)
	default:
		m.modelStatus = fmt.Sprintf("Unknown model ID %q", id)
	}
	return nil
}

func (m *model) selectModel(id string) tea.Cmd {
	if m.startup != nil {
		m.startup.id, m.footer.info.Model = id, oneLineModelText(id)
		return m.beginStartup()
	}
	if id == m.footer.info.ModelID {
		return m.refreshCompletion()
	}
	a, ok := m.agent.(interface {
		SwitchModel(context.Context, string) (agent.SessionOutcome, error)
	})
	if !ok {
		m.modelStatus = "Model switching is unavailable"
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	op := &modelSwitch{cancel: cancel, id: id}
	m.interaction, m.modelStatus = op, ""
	return func() tea.Msg {
		outcome, err := a.SwitchModel(ctx, id)
		return modelSwitchResult{owner: op, outcome: outcome, err: err}
	}
}

func (m *model) finishModelSwitch(result modelSwitchResult) {
	if result.owner == nil || m.interaction != result.owner || m.ctx.Err() != nil {
		return
	}
	result.owner.cancel()
	m.interaction, m.modelStatus = editing{}, ""
	if result.outcome.Committed {
		m.applySession(newSession, result.outcome.View, result.outcome.HeadReport)
	}
	switch {
	case !result.outcome.Committed && (result.owner.canceled || errors.Is(result.err, context.Canceled)):
		m.modelStatus = "Model preparation canceled"
	case result.err != nil:
		m.modelStatus = oneLineModelText(result.err.Error())
	}
}
