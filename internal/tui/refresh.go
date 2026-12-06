package tui

import (
	"context"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

// Git state changes outside hop (another terminal, the editor). hop re-reads
// it on a timer and whenever its window gets focus back, and can fetch repos
// in the background when their last fetch is old (auto_fetch).

// refreshEvery is the tick; the changes view refreshes every tick, the list
// every listEvery ticks (variables so tests can shorten them).
var (
	refreshEvery = 4 * time.Second
	listEvery    = 3
)

type (
	refreshTick  struct{}
	autoFetchMsg struct{ repo string }
)

func (m *model) refreshLater() tea.Cmd {
	return tea.Tick(refreshEvery, func(time.Time) tea.Msg { return refreshTick{} })
}

// refreshNow re-reads git state for what is on screen. all also refreshes
// history and stashes in the changes view.
func (m *model) refreshNow(all bool) tea.Cmd {
	var cmds []tea.Cmd
	switch m.mode {
	case modeChanges, modeLog:
		for _, r := range m.repos {
			cmds = append(cmds, m.requestStatus(r, true))
			if all || m.mode == modeLog {
				cmds = append(cmds, m.requestGitInfo(r))
			}
		}
		if m.changesPreview {
			cmds = append(cmds, m.checkPreviewReload())
		}
		return tea.Batch(cmds...)
	case modeFiles:
		if m.fs.isGit && m.fs.root != "" {
			cmds = append(cmds, m.requestStatus(m.fs.root, true))
		}
		if all && m.fs.root != "" {
			cmds = append(cmds, m.loadFileTree(m.fs.root, m.fs.isGit))
		}
		cmds = append(cmds, m.checkPreviewReload())
		return tea.Batch(cmds...)
	case modeSearch:
		if m.sr.isGit && m.sr.root != "" {
			cmds = append(cmds, m.requestStatus(m.sr.root, true))
		}
		cmds = append(cmds, m.checkPreviewReload())
		return tea.Batch(cmds...)
	}
	for i := m.loff; i < min(len(m.items), m.loff+m.visibleListRows()); i++ {
		cmds = append(cmds, m.requestStatus(place.RepoOf(m.items[i]), true))
	}
	return tea.Batch(cmds...)
}

func (m *model) handleRefresh(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case refreshTick:
		m.ticks++
		var cmd tea.Cmd
		if m.mode != modeList || m.ticks%listEvery == 0 {
			cmd = m.refreshNow(false)
		}
		return tea.Batch(cmd, m.refreshLater()), true
	case tea.FocusMsg:
		return m.refreshNow(true), true
	case autoFetchMsg:
		delete(m.ws, msg.repo)
		cmds := []tea.Cmd{m.requestStatus(msg.repo, true)}
		if m.mode == modeChanges && m.inChanges(msg.repo) {
			cmds = append(cmds, m.requestGitInfo(msg.repo))
		}
		return tea.Batch(cmds...), true
	}
	return nil, false
}

// maybeAutoFetch fetches repo quietly when auto_fetch is on and its last
// fetch is older than that; at most once per repo per session.
func (m *model) maybeAutoFetch(repo string, last time.Time) tea.Cmd {
	every := m.env.AutoFetch
	if every <= 0 || repo == "" || m.autoFetched[repo] || time.Since(last) < every {
		return nil
	}
	m.autoFetched[repo] = true
	sem := m.sem
	return func() tea.Msg {
		sem <- struct{}{}
		defer func() { <-sem }()
		_ = git.Fetch(context.Background(), repo)
		return autoFetchMsg{repo}
	}
}
