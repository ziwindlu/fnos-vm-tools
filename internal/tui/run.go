package tui

import tea "github.com/charmbracelet/bubbletea"

// Run starts the interactive program and blocks until the user quits. It is the
// only function in the package that touches a terminal; everything else is
// testable through Model.Update/View.
func Run(m Model) error {
	_, err := tea.NewProgram(m).Run()
	return err
}
