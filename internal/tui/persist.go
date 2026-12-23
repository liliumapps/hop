package tui

import (
	"os"
	"path/filepath"
	"slices"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/filetree"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/state"
)

// Persistence helpers bridging runtime TUI state with internal/state.Store.

func layoutToString(l layout) string {
	switch l {
	case layoutInline:
		return "inline"
	case layoutSplit:
		return "split"
	default:
		return "auto"
	}
}

func parseLayout(s string) layout {
	switch s {
	case "inline":
		return layoutInline
	case "split":
		return layoutSplit
	default:
		return layoutAuto
	}
}

func fileViewToString(k fileViewKind) string {
	switch k {
	case fvRecent:
		return "recent"
	case fvDocs:
		return "docs"
	default:
		return "tree"
	}
}

func parseFileView(s string) fileViewKind {
	switch s {
	case "recent":
		return fvRecent
	case "docs":
		return fvDocs
	default:
		return fvTree
	}
}

// applyGlobalState applies saved global preferences over config defaults.
func (m *model) applyGlobalState() {
	if m.st == nil {
		return
	}
	g := m.st.Global
	if g.DiffLayout != "" {
		m.layout = parseLayout(g.DiffLayout)
	}
	m.fullCtx = g.FullContext
	if g.PreviewWrap != nil {
		m.pv.wrap = *g.PreviewWrap
	}
	m.hideSide = g.HideSidebar
	m.sideW = g.SidebarWidth
}

func (m *model) syncGlobalState() {
	if m.st == nil {
		return
	}
	m.st.Global.DiffLayout = layoutToString(m.layout)
	m.st.Global.FullContext = m.fullCtx
	m.st.Global.HideSidebar = m.hideSide
	m.st.Global.SidebarWidth = m.sideW
}

// activeProjectRoot returns the canonical repo/folder currently being viewed, or "".
func (m *model) activeProjectRoot() string {
	switch m.mode {
	case modeFiles:
		return m.fs.root
	case modeSearch:
		return m.sr.root
	case modeChanges, modeLog:
		if len(m.repos) <= 1 {
			return m.repo
		}
	}
	return ""
}

// previewProjectRoot returns the project directory that owns the active preview file.
func (m *model) previewProjectRoot() string {
	switch m.mode {
	case modeFiles:
		return m.fs.root
	case modeSearch:
		return m.sr.root
	case modeChanges:
		if m.changesPreview {
			return m.rowRepo()
		}
	}
	return ""
}

// saveCurrentFilePos stores the current preview file's cursor/scroll/raw state.
func (m *model) saveCurrentFilePos() {
	if m.st == nil || m.pv.doc == nil || m.pv.relPath == "" {
		return
	}
	root := m.previewProjectRoot()
	if root == "" {
		return
	}
	p := m.st.EnsureProject(root)
	p.SavePos(m.pv.relPath, m.pv.cur, m.pv.scroll, m.pv.raw)
	p.TouchRecent(m.pv.relPath)
}

// saveProjectState snapshots the active project's UI state into m.st.
func (m *model) saveProjectState() {
	if m.st == nil {
		return
	}
	m.saveCurrentFilePos()
	root := m.activeProjectRoot()
	if root == "" {
		return
	}
	p := m.st.EnsureProject(root)
	if m.activeView.ID != "" {
		p.ActiveView = m.activeView.ID
	}
	if m.fs.root == root && (m.fs.view.ID == "" || m.fs.view.ID == "files") {
		p.FilesView = fileViewToString(m.fs.kind)
		if m.fs.tree != nil {
			p.SetExpanded(m.fs.tree.Expanded())
		}
		if m.fs.selected != "" {
			p.SelectedFile = m.fs.selected
		}
	}
	if m.repo == root && m.mode == modeChanges && len(m.repos) <= 1 {
		p.ChangesPreview = m.changesPreview
		if m.selKey != "" {
			p.ChangesSel = m.selKey
		}
	}
}

// CaptureState syncs live UI state into the Store before exit (or in tests).
func (m *model) CaptureState(startKey string, saveStart bool) *state.Store {
	if m.st == nil {
		m.st = state.New()
	}
	m.syncGlobalState()
	m.saveProjectState()
	if saveStart && startKey != "" {
		var st state.Start
		for _, s := range m.scopes[min(m.baseScopes, len(m.scopes)):] {
			st.Scopes = append(st.Scopes, s.place.Path)
		}
		if p, ok := m.selected(); ok {
			st.Selected = p.Path
		}
		if root := m.activeProjectRoot(); root != "" {
			st.Repo = root
			st.View = m.activeView.ID
		}
		m.st.SetStart(startKey, st)
	}
	return m.st
}

// restoreStart reopens the folders, selection, and project saved for startKey.
func (m *model) restoreStart(st *state.Start) tea.Cmd {
	if st == nil || m.input.Value() != "" {
		return nil
	}
	for _, pth := range st.Scopes {
		p, ok := m.ix.Get(pth)
		if !ok {
			break
		}
		if sc, ok := m.scope(); ok && sc.Dir == "" && !place.Within(pth, sc.Path) {
			break
		}
		m.scopes = append(m.scopes, scope{place: p, sel: p.Path})
	}
	m.rebuild()
	for i, p := range m.items {
		if p.Path == st.Selected {
			m.cur = i
		}
	}
	m.keepListInView()
	outside := m.baseScopes > 0 && !slices.Contains(m.wsRepos(m.scopes[0].place.Path), st.Repo) && !place.Within(st.Repo, m.scopes[0].place.Path)
	if st.Repo != "" && !outside {
		if fi, err := os.Stat(st.Repo); err == nil && fi.IsDir() {
			isGit := discover.IsRepo(st.Repo)
			return m.openView(st.Repo, isGit, st.View)
		}
	}
	return nil
}

// recentFilesFor returns entries ordered with project MRU files first, followed
// by git-dirty and most recently modified files on disk.
func (m *model) recentFilesFor(root string, entries []filetree.Entry, limit int) (ordered []filetree.Entry, dirty map[string]bool) {
	byPath := make(map[string]filetree.Entry, len(entries))
	for _, e := range entries {
		byPath[e.Path] = e
	}

	var out []filetree.Entry
	seen := make(map[string]bool, len(entries))
	mruSet := map[string]bool{}

	if p := m.st.Project(root); p != nil {
		for _, rel := range p.RecentFiles {
			if e, ok := byPath[rel]; ok && !seen[rel] {
				seen[rel] = true
				mruSet[rel] = true
				out = append(out, e)
				if limit > 0 && len(out) >= limit {
					return out, mruSet
				}
			}
		}
	}

	dirty = map[string]bool{}
	if rs := m.states[root]; rs != nil && rs.loaded {
		for _, f := range rs.st.Files {
			dirty[f.Path] = true
		}
	}
	var rest []filetree.Entry
	for _, e := range entries {
		if !seen[e.Path] {
			rest = append(rest, e)
		}
	}
	for _, e := range filetree.Recent(root, rest, dirty) {
		out = append(out, e)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, mruSet
}

// resetProjectState clears persisted state for the current repo/folder.
func (m *model) resetProjectState() tea.Cmd {
	root := m.activeProjectRoot()
	if root == "" {
		m.flash = "no active project to reset"
		return nil
	}
	m.st.DeleteProject(root)
	m.changesPreview = false
	m.selKey = ""
	m.fs.kind = fvTree
	m.fs.showIgnored = m.env.ShowIgnored
	m.pv.raw = false
	m.resolveProjectViews(root, m.viewIsGit)
	m.flash = "reset saved view state for " + filepath.Base(root)
	if m.mode == modeFiles {
		m.fs.tree = nil
		return m.loadFileTree(m.fs.root, m.fs.isGit)
	}
	return m.requestDiff()
}

// resetAllState clears all global, per-project, and navigation persisted state.
func (m *model) resetAllState() tea.Cmd {
	m.st.Reset()
	m.layout = layoutAuto
	m.fullCtx = false
	m.hideSide = false
	m.sideW = 0
	m.focusDiff = false
	m.fs.focusPreview = false
	m.sr.focusRight = false
	m.pv.wrap = m.env.PreviewWrap
	m.pv.raw = false
	m.changesPreview = false
	m.fs.kind = fvTree
	m.fs.showIgnored = m.env.ShowIgnored
	if m.viewRoot != "" {
		m.resolveProjectViews(m.viewRoot, m.viewIsGit)
	}
	m.relayout()
	m.flash = "reset all saved view state"
	switch m.mode {
	case modeFiles:
		m.fs.tree = nil
		return m.loadFileTree(m.fs.root, m.fs.isGit)
	case modeChanges, modeLog:
		m.diffKey = ""
		return m.requestDiff()
	}
	return nil
}
