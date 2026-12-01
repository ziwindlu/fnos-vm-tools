package tui

import (
	"github.com/charmbracelet/lipgloss"

	"github.com/ziwindlu/fnos-vm-tools/internal/engine"
)

// theme holds the pre-built styles for one model. When colors are disabled
// every style is the zero style, so View emits plain text with no ANSI
// attributes at all (--no-color / NO_COLOR, contract 8).
type theme struct {
	title    lipgloss.Style
	dim      lipgloss.Style
	selected lipgloss.Style
	accent   lipgloss.Style
	ok       lipgloss.Style
	fail     lipgloss.Style
	warn     lipgloss.Style
}

func newTheme(noColor bool) *theme {
	t := &theme{
		title:    lipgloss.NewStyle(),
		dim:      lipgloss.NewStyle(),
		selected: lipgloss.NewStyle(),
		accent:   lipgloss.NewStyle(),
		ok:       lipgloss.NewStyle(),
		fail:     lipgloss.NewStyle(),
		warn:     lipgloss.NewStyle(),
	}
	if noColor {
		return t
	}
	t.title = t.title.Bold(true).Foreground(lipgloss.Color("39"))
	t.dim = t.dim.Foreground(lipgloss.Color("244"))
	t.selected = t.selected.Bold(true).Foreground(lipgloss.Color("212"))
	t.accent = t.accent.Foreground(lipgloss.Color("81"))
	t.ok = t.ok.Foreground(lipgloss.Color("42"))
	t.fail = t.fail.Foreground(lipgloss.Color("203"))
	t.warn = t.warn.Foreground(lipgloss.Color("214"))
	return t
}

// stepStatusStyle colors one apply step by its lifecycle state.
func stepStatusStyle(t *theme, status engine.StepStatus) lipgloss.Style {
	switch status {
	case engine.StatusOK:
		return t.ok
	case engine.StatusFail:
		return t.fail
	case engine.StatusRunning:
		return t.accent
	case engine.StatusSkipped:
		return t.dim
	default:
		return t.dim
	}
}
