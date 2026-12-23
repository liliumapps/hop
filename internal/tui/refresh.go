package tui

import (
	"context"
	"path/filepath"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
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
	autoFetchMsg struct {
		repo  string
		newUp int
		err   error
	}
)

func (m *model) refreshLater() tea.Cmd {
	return tea.Tick(refreshEvery, func(time.Time) tea.Msg { return refreshTick{} })
}

// refreshWorkspaces re-reads the repos behind workspace rows: those of the
// selected one and, as all of them would be a lot of git at once, of one more
// each time. Deleted repos are cheap to notice, so that is checked for all.
func (m *model) refreshWorkspaces(groups []string) tea.Cmd {
	if len(groups) == 0 {
		return nil
	}
	m.wsTurn++
	turn := groups[m.wsTurn%len(groups)]
	sel, _ := m.selected()
	var cmds []tea.Cmd
	for _, g := range groups {
		for _, r := range m.wsRepos(g) {
			if g == turn || g == sel.Path || discover.Gone(r) {
				cmds = append(cmds, m.requestStatus(r, true))
			}
		}
	}
	return tea.Batch(cmds...)
}

// refreshNow re-reads git state for what is on screen. all also refreshes
// history and stashes in the changes view.
func (m *model) refreshNow(all bool) tea.Cmd {
	if m.trees.open {
		return m.loadTrees()
	}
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
	var groups []string
	for _, p := range m.visiblePlaces() {
		if p.Kind == place.Group {
			groups = append(groups, p.Path)
			continue
		}
		cmds = append(cmds, m.requestStatus(place.RepoOf(p), true))
	}
	cmds = append(cmds, m.refreshWorkspaces(groups))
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
		return tea.Batch(cmd, m.autoFetchOnScreen(), m.refreshLater()), true
	case tea.FocusMsg:
		return m.refreshNow(true), true
	case autoFetchMsg:
		if msg.err != nil {
			m.flash = "auto-fetch " + filepath.Base(msg.repo) + ": " + msg.err.Error()
		} else if g := m.gits[msg.repo]; g != nil {
			g.fetched = time.Now()
		}
		m.noteNew(msg.repo, msg.newUp)
		if msg.err == nil {
			m.emit(plugins.Event{Name: "repo.fetched", Repo: msg.repo, New: msg.newUp, OK: true})
		}
		delete(m.ws, msg.repo)
		cmds := []tea.Cmd{m.requestStatus(msg.repo, true)}
		if m.mode == modeChanges && m.inChanges(msg.repo) {
			cmds = append(cmds, m.requestGitInfo(msg.repo))
		}
		return tea.Batch(cmds...), true
	}
	return nil, false
}

// maybeAutoFetch fetches repo quietly when auto_fetch is on and both its
// last fetch and hop's last attempt are older than that, so a long session
// keeps fetching every interval and a failing fetch waits an interval too.
func (m *model) maybeAutoFetch(repo string, last time.Time) tea.Cmd {
	every := m.env.AutoFetch
	if every <= 0 || repo == "" || time.Since(last) < every || time.Since(m.autoFetched[repo]) < every {
		return nil
	}
	if rs := m.states[repo]; rs != nil && rs.busy != "" {
		return nil
	}
	m.autoFetched[repo] = time.Now()
	sem := m.sem
	return func() tea.Msg {
		sem <- struct{}{}
		defer func() { <-sem }()
		n, err := git.FetchNew(context.Background(), repo)
		return autoFetchMsg{repo, n, err}
	}
}

// autoFetchOnScreen re-checks auto_fetch for the repos on screen whose last
// fetch time is known, so fetching keeps going while hop stays open.
func (m *model) autoFetchOnScreen() tea.Cmd {
	if m.env.AutoFetch <= 0 {
		return nil
	}
	var repos []string
	switch m.mode {
	case modeChanges, modeLog:
		repos = m.repos
	case modeFiles:
		if m.fs.isGit {
			repos = []string{m.fs.root}
		}
	case modeSearch:
		if m.sr.isGit {
			repos = []string{m.sr.root}
		}
	case modeList:
		var cmds []tea.Cmd
		if p, ok := m.selected(); ok {
			if pv := m.previews[p.Path]; pv != nil && !pv.loading && pv.err == nil {
				cmds = append(cmds, m.maybeAutoFetch(place.RepoOf(p), pv.fetched))
			}
		}
		// An opened folder keeps all of its repos fetched.
		if sc, ok := m.scope(); ok {
			if ws := m.ws[sc.Path]; ws != nil {
				for r, t := range ws.fetched {
					cmds = append(cmds, m.maybeAutoFetch(r, t))
				}
			}
		}
		return tea.Batch(cmds...)
	}
	var cmds []tea.Cmd
	for _, r := range repos {
		if g := m.gits[r]; g != nil && g.loaded {
			cmds = append(cmds, m.maybeAutoFetch(r, g.fetched))
		}
	}
	return tea.Batch(cmds...)
}
