package tui

import (
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/discover"
)

// Started in a repo or folder (hop ., -c, -f, --view, a file), hop stays
// there: that is home. Started with the list, there is no home and leaving a
// repo shows Places. A list started in a folder keeps to it with baseScopes.

func (m *model) atHome() bool { return m.home != "" && m.activeProjectRoot() == m.home }

// goBack leaves the open repo for where hop was started (0).
func (m *model) goBack() (tea.Model, tea.Cmd) {
	if m.atHome() {
		m.flash = "hop started here. For every repo: ^k, All places"
		return m, nil
	}
	if m.home == "" {
		return m.showPlaces()
	}
	if _, err := os.Stat(m.home); err != nil {
		return m.showAllPlaces() // deleted meanwhile
	}
	m.saveProjectState()
	return m, m.openView(m.home, discover.IsRepo(m.home), "")
}

// stepOut is esc with nothing left to close in a repo: home is the first
// screen, so there it quits.
func (m *model) stepOut() (tea.Model, tea.Cmd) {
	if m.atHome() {
		return m.quitFirst()
	}
	return m.goBack()
}

// stepLeft is ← and backspace: like esc, but it never quits.
func (m *model) stepLeft() (tea.Model, tea.Cmd) {
	if m.atHome() {
		return m, nil
	}
	return m.goBack()
}

// quitKey is q in a repo.
func (m *model) quitKey() (tea.Model, tea.Cmd) {
	if m.env.KeepOpen {
		return m.stepOut()
	}
	return m.quit()
}

// quitFirst is esc on the first screen.
func (m *model) quitFirst() (tea.Model, tea.Cmd) {
	if m.env.KeepOpen {
		m.flash = "ctrl+c quits"
		return m, nil
	}
	return m.quit()
}

// confined reports whether hop keeps to the folder it was started in.
func (m *model) confined() bool { return m.home != "" || m.baseScopes > 0 }

// showAllPlaces leaves the folder hop was started in for the whole list.
func (m *model) showAllPlaces() (tea.Model, tea.Cmd) {
	m.home, m.scopes, m.baseScopes = "", nil, 0
	return m.showPlaces()
}

// backName is where goBack leads.
func (m *model) backName() string {
	if m.home == "" {
		return "Places"
	}
	return filepath.Base(m.home)
}

// backHint is the footer's way out of the open repo.
func (m *model) backHint() [2]string {
	switch {
	case !m.atHome():
		if m.home == "" {
			return [2]string{"0", "places"}
		}
		return [2]string{"0", m.backName()}
	case m.env.KeepOpen:
		return [2]string{"^c", "quit"}
	}
	return [2]string{"q", "quit"}
}
