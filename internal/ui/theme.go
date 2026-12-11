package ui

import "charm.land/lipgloss/v2"

type theme struct {
	input, selected, muted lipgloss.Style
	meterFill, meterTick   lipgloss.Style
}

func newTheme(light bool) theme {
	bg, fg := lipgloss.ANSIColor(236), lipgloss.ANSIColor(255)
	fill, tick := lipgloss.ANSIColor(6), lipgloss.ANSIColor(3)
	if light {
		bg, fg = lipgloss.ANSIColor(254), lipgloss.ANSIColor(234)
		fill, tick = lipgloss.ANSIColor(30), lipgloss.ANSIColor(94)
	}
	// The editor and transcript already wrapped the text.
	input := lipgloss.NewStyle().Background(bg).Foreground(fg).Inline(true)
	return theme{
		input:     input,
		selected:  input.Reverse(true),
		muted:     lipgloss.NewStyle().Faint(true),
		meterFill: lipgloss.NewStyle().Foreground(fill),
		meterTick: lipgloss.NewStyle().Foreground(tick),
	}
}
