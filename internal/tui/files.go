package tui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/filetree"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/views"
)

type fileViewKind uint8

const (
	fvTree fileViewKind = iota
	fvRecent
	fvDocs
)

var fileViewNames = [...]string{"Tree", "Recent", "Docs"}

type filesState struct {
	root          string
	isGit         bool
	view          views.View
	loading       bool
	entries       []filetree.Entry // full scanned entries for root + scanIgnored
	scanIgnored   bool
	tree          *filetree.Tree // tree built from active view's filtered entries
	rows          []filetree.Row
	flat          []filetree.Entry
	kind          fileViewKind
	showIgnored   bool
	filtering     bool
	filter        textinput.Model
	cur           int
	off           int
	selected      string
	pendingSelect string
	pendingLine   int
	pendingFocus  bool
	focusPreview  bool
}

type filesMsg struct {
	root        string
	showIgnored bool
	entries     []filetree.Entry
	err         error
}

func newFilesState(showIgnored bool) filesState {
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.PromptStyle = sAccent
	ti.Placeholder = "filter files"
	return filesState{
		showIgnored: showIgnored,
		filter:      ti,
	}
}

func (m *model) openFiles(dir string, isGit bool, selectRel string, line int, focusPreview bool) tea.Cmd {
	if dir == "" {
		return nil
	}
	m.resolveProjectViews(dir, isGit)
	v, ok := m.findView("files")
	if !ok {
		v = views.View{ID: "files", Name: "Files", Kind: views.KindFiles, BuiltIn: true, Layout: "tree", Sort: "tree"}
	}
	return m.openFilesWithView(dir, isGit, v, selectRel, line, focusPreview)
}

func (m *model) openFilesWithView(dir string, isGit bool, v views.View, selectRel string, line int, focusPreview bool) tea.Cmd {
	if dir == "" {
		return nil
	}
	m.saveProjectState()
	m.resolveProjectViews(dir, isGit)

	// Determine effective showIgnored for this view: custom views with show_ignored=true
	// force showing ignored files without overwriting the main Files view preference.
	wantIgnored := m.env.ShowIgnored
	if v.ID == "files" {
		if p := m.st.Project(dir); p != nil && p.ShowIgnored != nil {
			wantIgnored = *p.ShowIgnored
		}
	} else if v.ShowIgnored {
		wantIgnored = true
	}

	needScan := dir != m.fs.root || len(m.fs.entries) == 0 || wantIgnored != m.fs.scanIgnored
	sameView := dir == m.fs.root && m.fs.view.ID == v.ID

	m.mode = modeFiles
	m.activeView = v
	m.fs.view = v
	m.fs.showIgnored = wantIgnored
	m.changesPreview = false
	m.filesDiff = false
	if isGit {
		if m.repo != dir {
			m.repo = dir
			m.markSeen(dir)
			m.repos = []string{dir}
			m.multiRoot = ""
		}
	} else {
		m.repo = ""
		m.repos = nil
	}
	if m.hideSide {
		focusPreview = true
	}
	m.fs.root = dir
	m.fs.isGit = isGit
	m.fs.filtering = false
	m.fs.filter.Blur()
	m.fs.filter.SetValue("")

	// Set sidebar view mode based on view spec (built-in "files" restores saved mode).
	switch {
	case v.ID == "files":
		m.fs.kind = fvTree
		if p := m.st.Project(dir); p != nil && p.FilesView != "" {
			m.fs.kind = parseFileView(p.FilesView)
		}
	case v.Sort == "recent":
		m.fs.kind = fvRecent
	case v.ID == "docs":
		m.fs.kind = fvDocs
	default:
		m.fs.kind = fvTree
	}

	var cmds []tea.Cmd
	if isGit {
		cmds = append(cmds, m.requestStatus(dir, false), m.requestGitInfo(dir))
	}
	if selectRel == "" && v.ID == "files" {
		if p := m.st.Project(dir); p != nil {
			selectRel = p.SelectedFile
		}
	}

	if needScan {
		m.fs.entries = nil
		m.fs.tree = nil
		m.fs.rows = nil
		m.fs.flat = nil
		m.fs.cur, m.fs.off = 0, 0
		m.fs.selected = ""
		m.fs.pendingSelect = selectRel
		m.fs.pendingLine = line
		m.fs.pendingFocus = focusPreview
		m.fs.focusPreview = focusPreview
		m.pv.clear()
		if selectRel != "" {
			m.pv.pendingL = line
			cmds = append(cmds, m.requestPreview(filepath.Join(dir, filepath.FromSlash(selectRel)), selectRel, false))
		}
		cmds = append(cmds, m.loadFileTree(dir, isGit))
		return tea.Batch(cmds...)
	}

	// Entries already loaded for this root; rebuild tree/flat for the selected view.
	m.rebuildViewTree()
	if !sameView {
		m.fs.cur, m.fs.off = 0, 0
		if selectRel == "" {
			m.fs.selected = ""
		}
	}
	filtered := m.viewFilteredEntries()
	if selectRel != "" {
		exists := false
		for _, e := range filtered {
			if e.Path == selectRel {
				exists = true
				break
			}
		}
		if !exists {
			selectRel = ""
		}
	}
	if selectRel != "" {
		cmds = append(cmds, m.selectFileInView(selectRel, line, focusPreview))
	} else {
		m.fs.focusPreview = focusPreview || m.hideSide
		if !sameView && !m.isFlatFiles() && m.fs.selected == "" {
			if def := defaultFile(filtered); def != "" {
				m.fs.tree.Reveal(def)
				m.fs.selected = def
			}
		}
		m.rebuildFilesSidebar()
		if cmd := m.previewSelectedFile(); cmd != nil {
			cmds = append(cmds, cmd)
		} else if !sameView {
			m.pv.clear()
		}
	}
	return tea.Batch(cmds...)
}

func (m *model) viewFilteredEntries() []filetree.Entry {
	return views.FilterEntries(m.fs.view, m.fs.entries)
}

func (m *model) rebuildViewTree() {
	var prevExpanded map[string]bool
	hasPrev := false
	if m.fs.view.ID == "files" {
		if m.fs.tree != nil {
			prevExpanded = m.fs.tree.Expanded()
			hasPrev = true
		} else if p := m.st.Project(m.fs.root); p != nil && p.HasExpanded {
			prevExpanded = p.ExpandedMap()
			hasPrev = true
		}
	}
	filtered := m.viewFilteredEntries()
	m.fs.tree = filetree.NewTree(filtered)
	if hasPrev {
		m.fs.tree.RestoreExpanded(prevExpanded)
	}
}

func (m *model) loadFileTree(root string, isGit bool) tea.Cmd {
	if root == "" {
		return nil
	}
	m.fs.loading = true
	opts := filetree.Options{
		IsGit:       isGit,
		ShowIgnored: m.fs.showIgnored,
		ExtraIgnore: m.env.FileIgnore,
	}
	return func() tea.Msg {
		entries, err := filetree.Scan(context.Background(), root, opts)
		return filesMsg{root: root, showIgnored: opts.ShowIgnored, entries: entries, err: err}
	}
}

func (m *model) applyFilesMsg(msg filesMsg) tea.Cmd {
	if msg.root != m.fs.root || msg.showIgnored != m.fs.showIgnored {
		return nil
	}
	m.fs.loading = false
	if msg.err != nil {
		m.flash = "files: " + msg.err.Error()
		return nil
	}
	m.fs.entries = msg.entries
	m.fs.scanIgnored = msg.showIgnored
	m.resolveProjectViews(m.fs.root, m.fs.isGit)
	m.rebuildViewTree()

	target := m.fs.pendingSelect
	line := m.fs.pendingLine
	focus := m.fs.pendingFocus
	m.fs.pendingSelect = ""
	m.fs.pendingLine = 0
	m.fs.pendingFocus = false

	filtered := m.viewFilteredEntries()
	if target != "" {
		exists := false
		for _, e := range filtered {
			if e.Path == target {
				exists = true
				break
			}
		}
		if exists {
			return m.selectFileInTree(target, line, focus)
		}
	}
	if m.fs.selected == "" {
		if def := defaultFile(filtered); def != "" {
			m.fs.tree.Reveal(def)
			m.fs.selected = def
		}
	}
	m.rebuildFilesSidebar()
	return m.previewSelectedFile()
}

func defaultFile(entries []filetree.Entry) string {
	for _, want := range []string{"README.md", "readme.md", "CLAUDE.md", "AGENTS.md", "README"} {
		for _, e := range entries {
			if e.Path == want {
				return e.Path
			}
		}
	}
	for _, e := range entries {
		if !strings.Contains(e.Path, "/") {
			return e.Path
		}
	}
	if len(entries) > 0 {
		return entries[0].Path
	}
	return ""
}

func (m *model) isFlatFiles() bool {
	if m.fs.filtering || strings.TrimSpace(m.fs.filter.Value()) != "" {
		return true
	}
	if m.fs.view.ID != "" && m.fs.view.ID != "files" {
		return m.fs.view.Layout != "tree"
	}
	return m.fs.kind != fvTree
}

func (m *model) filesSidebarLen() int {
	if m.isFlatFiles() {
		return len(m.fs.flat)
	}
	return len(m.fs.rows)
}

func (m *model) filesSidebarRows() int {
	h := m.bodyHeight() - 1 // header line
	if m.fs.filtering {
		h -= 2 // filter input + hairline separator
	}
	return max(1, h)
}

func (m *model) rebuildFilesSidebar() {
	keep := m.fs.selected
	q := strings.TrimSpace(m.fs.filter.Value())
	base := m.viewFilteredEntries()
	if q != "" {
		if m.fs.view.ID == "files" {
			switch m.fs.kind {
			case fvDocs:
				base = filetree.Docs(base)
			case fvRecent:
				base, _ = m.recentFilesFor(m.fs.root, base, 0)
			}
		}
		m.fs.flat = filetree.Filter(base, q, 500)
	} else if m.fs.filtering {
		// Empty filter input shows recent files (MRU first, then dirty/newest).
		m.fs.flat, _ = m.recentFilesFor(m.fs.root, base, 200)
	} else if m.isFlatFiles() {
		switch {
		case m.fs.view.Sort == "recent" || (m.fs.view.ID == "files" && m.fs.kind == fvRecent):
			m.fs.flat, _ = m.recentFilesFor(m.fs.root, base, 0)
		case m.fs.view.ID == "docs" || (m.fs.view.ID == "files" && m.fs.kind == fvDocs):
			m.fs.flat = filetree.Docs(base)
		default:
			m.fs.flat = base
		}
	} else {
		if m.fs.tree != nil {
			m.fs.rows = m.fs.tree.Rows()
		} else {
			m.fs.rows = nil
		}
		m.fs.flat = nil
	}

	n := m.filesSidebarLen()
	if n == 0 {
		m.fs.cur, m.fs.off = 0, 0
		return
	}
	idx := -1
	if keep != "" {
		if m.isFlatFiles() {
			for i, e := range m.fs.flat {
				if e.Path == keep {
					idx = i
					break
				}
			}
		} else {
			for i, r := range m.fs.rows {
				if r.Path == keep {
					idx = i
					break
				}
			}
		}
	}
	if idx >= 0 {
		m.fs.cur = idx
	} else {
		m.fs.cur = max(0, min(m.fs.cur, n-1))
	}
	m.keepFilesInView()
	m.syncSelectedPath()
}

func (m *model) keepFilesInView() {
	h := m.filesSidebarRows()
	n := m.filesSidebarLen()
	if m.fs.cur < m.fs.off {
		m.fs.off = m.fs.cur
	}
	if m.fs.cur >= m.fs.off+h {
		m.fs.off = m.fs.cur - h + 1
	}
	m.fs.off = max(0, min(m.fs.off, max(0, n-h)))
}

func (m *model) syncSelectedPath() {
	if m.isFlatFiles() {
		if m.fs.cur >= 0 && m.fs.cur < len(m.fs.flat) {
			m.fs.selected = m.fs.flat[m.fs.cur].Path
		}
		return
	}
	if m.fs.cur >= 0 && m.fs.cur < len(m.fs.rows) {
		m.fs.selected = m.fs.rows[m.fs.cur].Path
	}
}

func (m *model) selectedFilePath() (string, bool) {
	if m.isFlatFiles() {
		if m.fs.cur >= 0 && m.fs.cur < len(m.fs.flat) {
			return m.fs.flat[m.fs.cur].Path, true
		}
		return "", false
	}
	if m.fs.cur >= 0 && m.fs.cur < len(m.fs.rows) && !m.fs.rows[m.fs.cur].Dir {
		return m.fs.rows[m.fs.cur].Path, true
	}
	return "", false
}

// selectFileInView selects rel in the current file view without clobbering
// flat sub-modes (Recent/Docs) when the file is already visible there.
func (m *model) selectFileInView(rel string, line int, focusPreview bool) tea.Cmd {
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	m.fs.filtering = false
	m.fs.filter.Blur()
	m.fs.filter.SetValue("")
	if m.fs.view.ID == "files" && m.fs.kind != fvTree {
		m.fs.selected = rel
		m.rebuildFilesSidebar()
		if cur, ok := m.selectedFilePath(); ok && cur == rel {
			m.fs.focusPreview = focusPreview || m.hideSide
			return m.openPreviewAt(rel, line)
		}
	}
	return m.selectFileInTree(rel, line, focusPreview)
}

func (m *model) openPreviewAt(rel string, line int) tea.Cmd {
	m.pushNav(m.fs.root, rel)
	if m.filesDiff {
		if _, _, ok := m.selectedGitFile(); ok {
			return m.requestFilesDiff()
		}
		m.filesDiff = false
	}
	if line > 0 {
		m.pv.pendingL = line
	}
	abs := filepath.Join(m.fs.root, filepath.FromSlash(rel))
	if abs == m.pv.absPath && line > 0 && m.pv.doc != nil {
		row := m.pv.doc.RowForLine(line)
		h := m.diffRows()
		m.pv.pendingL = 0
		m.pv.scrollTo(max(0, row-h/3), h)
		m.pv.moveCursor(row, h)
		return nil
	}
	return m.requestPreview(abs, rel, false)
}

func (m *model) selectFileInTree(rel string, line int, focusPreview bool) tea.Cmd {
	rel = filepath.ToSlash(strings.TrimPrefix(rel, "./"))
	m.fs.filtering = false
	m.fs.filter.Blur()
	m.fs.filter.SetValue("")
	if m.fs.view.ID == "files" {
		m.fs.kind = fvTree
	}
	if m.fs.tree != nil {
		m.fs.tree.Reveal(rel)
	}
	m.fs.selected = rel
	m.rebuildFilesSidebar()
	m.fs.focusPreview = focusPreview || m.hideSide
	return m.openPreviewAt(rel, line)
}

func (m *model) previewSelectedFile() tea.Cmd {
	rel, ok := m.selectedFilePath()
	if !ok {
		return nil
	}
	m.pushNav(m.fs.root, rel)
	abs := filepath.Join(m.fs.root, filepath.FromSlash(rel))
	if m.filesDiff {
		if _, _, dirty := m.selectedGitFile(); dirty {
			m.pv.absPath = abs
			m.pv.relPath = rel
			return m.requestFilesDiff()
		}
		m.filesDiff = false
	}
	cmd := m.requestPreview(abs, rel, false)
	if m.fs.view.Follow {
		m.pv.follow = true
	}
	return cmd
}

func (m *model) stepFileInFiles(delta int) tea.Cmd {
	n := m.filesSidebarLen()
	if n == 0 {
		return nil
	}
	for i := m.fs.cur + delta; i >= 0 && i < n; i += delta {
		if m.isFlatFiles() || !m.fs.rows[i].Dir {
			m.fs.cur = i
			m.keepFilesInView()
			m.syncSelectedPath()
			return m.previewSelectedFile()
		}
	}
	return nil
}

func (m *model) fileStatusMap() map[string]byte {
	out := map[string]byte{}
	if !m.fs.isGit || m.fs.root == "" {
		return out
	}
	rs := m.states[m.fs.root]
	if rs == nil || !rs.loaded {
		return out
	}
	for _, f := range rs.st.Files {
		out[f.Path] = gitFileCode(f)
	}
	return out
}

func gitFileCode(f git.File) byte {
	switch {
	case f.Conflict:
		return 'U'
	case f.Untrack:
		return '?'
	case f.Y != '.':
		return f.Y
	default:
		return f.X
	}
}

func (m *model) leaveRepoView() (tea.Model, tea.Cmd) {
	m.saveProjectState()
	if m.env.DirectFile && len(m.ix.Places) == 0 {
		return m.quit()
	}
	m.mode = modeList
	m.viewRoot = ""
	m.repo, m.repos, m.focusDiff, m.changesPreview, m.filesDiff = "", nil, false, false, false
	m.logFiltering = false
	m.logFilter.Blur()
	m.logFilter.SetValue("")
	m.fs.focusPreview = false
	m.fs.filtering = false
	m.fs.filter.Blur()
	m.sr.focusRight = false
	m.setSearchEditing(false)
	m.pv.selStart = -1
	m.dsel = -1
	m.dsearch = ""
	m.dhits = nil
	m.dhitSet = nil
	m.rebuild()
	return m, tea.Batch(m.badgeCmds(), m.previewCmd())
}

// openPlaceSmart opens a repo in its saved view, else Changes if dirty or Files if clean.
func (m *model) openPlaceSmart(repo string) tea.Cmd {
	return m.openView(repo, true, "")
}

func (m *model) openPlaceFiles(p string) tea.Cmd {
	return m.openFiles(p, discover.IsRepo(p), "", 0, false)
}

func (m *model) updateFiles(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	// Inline sidebar filter captures typing cleanly.
	if m.fs.filtering {
		switch key {
		case "esc":
			m.fs.filtering = false
			m.fs.filter.Blur()
			m.fs.filter.SetValue("")
			m.rebuildFilesSidebar()
			return m, m.previewSelectedFile()
		case "enter":
			// Reveal & preview the chosen file while keeping focus on it in the file tree.
			rel, ok := m.selectedFilePath()
			m.fs.filtering = false
			m.fs.filter.Blur()
			if ok {
				return m, m.selectFileInTree(rel, 0, false)
			}
			m.fs.filter.SetValue("")
			m.rebuildFilesSidebar()
			return m, nil
		case "ctrl+v":
			m.fs.filtering = false
			m.fs.filter.Blur()
			m.fs.filter.SetValue("")
			m.rebuildFilesSidebar()
			m.openViewSwitcher()
			return m, nil
		case "ctrl+k":
			m.fs.filtering = false
			m.fs.filter.Blur()
			m.fs.filter.SetValue("")
			m.rebuildFilesSidebar()
			m.openPalette()
			return m, nil
		case "up", "ctrl+p", "shift+tab":
			m.fs.cur = max(0, m.fs.cur-1)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		case "down", "ctrl+n", "ctrl+j", "tab":
			m.fs.cur = min(max(0, m.filesSidebarLen()-1), m.fs.cur+1)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
		before := m.fs.filter.Value()
		var cmd tea.Cmd
		m.fs.filter, cmd = m.fs.filter.Update(k)
		if m.fs.filter.Value() != before {
			m.fs.cur = 0
			m.rebuildFilesSidebar()
			cmd = tea.Batch(cmd, m.previewSelectedFile())
		}
		return m, cmd
	}

	switch key {
	case "q":
		if m.env.KeepOpen {
			return m.leaveRepoView()
		}
		return m.quit()
	case "tab":
		if m.hideSide {
			m.flash = "sidebar hidden — press b to show"
			return m, nil
		}
		m.fs.focusPreview = !m.fs.focusPreview
		if !m.fs.focusPreview {
			m.pv.selStart = -1
			m.dsel = -1
		}
		return m, nil
	case "esc":
		if m.filesDiff {
			if m.dsel >= 0 {
				m.dsel = -1
				return m, nil
			}
			if m.dsearch != "" {
				m.setDiffSearch("")
				return m, nil
			}
		}
		if m.pv.selStart >= 0 {
			m.pv.selStart = -1
			return m, nil
		}
		if m.pv.search != "" {
			m.pv.setSearch("", m.diffRows())
			return m, nil
		}
		if m.fs.focusPreview && !m.hideSide {
			m.fs.focusPreview = false
			return m, nil
		}
		if m.filesDiff {
			m.filesDiff = false
			return m, m.previewSelectedFile()
		}
		if (m.fs.view.ID == "" || m.fs.view.ID == "files") && m.fs.kind != fvTree {
			m.fs.kind = fvTree
			m.rebuildFilesSidebar()
			return m, nil
		}
		if m.env.DirectFile {
			return m.quit()
		}
		return m.leaveRepoView()
	case "backspace":
		if m.env.DirectFile {
			return m.quit()
		}
		return m.leaveRepoView()
	}

	// Preview / Diff-peek focused keys.
	if m.fs.focusPreview {
		if m.filesDiff {
			half := max(1, m.diffRows()/2)
			switch key {
			case "up", "k":
				m.moveCursor(m.dcur - 1)
			case "down", "j":
				m.moveCursor(m.dcur + 1)
			case "J", "ctrl+d", "pgdown":
				m.scrollTo(m.dscroll + half)
				m.moveCursor(m.dcur + half)
			case "K", "ctrl+u", "pgup":
				m.scrollTo(m.dscroll - half)
				m.moveCursor(m.dcur - half)
			case "home":
				m.moveCursor(0)
			case "end", "G":
				m.moveCursor(m.diffLen())
			case "left", "h":
				m.dx = max(0, m.dx-8)
			case "right", "l":
				m.dx += 8
			case "V":
				if m.dsel >= 0 {
					m.dsel = -1
				} else {
					m.dsel = m.dcur
					m.flash = "visual select: j/k extend · A tray · y copy · Y ref · C snippet · esc clear"
				}
			case "/":
				m.openDiffSearch()
			case "n":
				return m, m.nextMatchOrHunk(1)
			case "N":
				return m, m.nextMatchOrHunk(-1)
			}
			return m, m.blameLater()
		}
		if handled, cmd := m.updatePreviewKeys(k); handled {
			return m, cmd
		}
		return m, nil
	}

	// Sidebar-focused keys.
	n := m.filesSidebarLen()
	switch key {
	case "up", "k":
		if n > 0 {
			m.fs.cur = max(0, m.fs.cur-1)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
	case "down", "j":
		if n > 0 {
			m.fs.cur = min(n-1, m.fs.cur+1)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
	case "pgup", "ctrl+u":
		if n > 0 {
			step := max(1, m.filesSidebarRows()/2)
			m.fs.cur = max(0, m.fs.cur-step)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
	case "pgdown", "ctrl+d":
		if n > 0 {
			step := max(1, m.filesSidebarRows()/2)
			m.fs.cur = min(n-1, m.fs.cur+step)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
	case "K":
		h := m.diffRows()
		m.pv.scrollTo(m.pv.scroll-max(1, h/2), h)
		m.pv.keepCursorInView(h)
	case "J":
		h := m.diffRows()
		m.pv.scrollTo(m.pv.scroll+max(1, h/2), h)
		m.pv.keepCursorInView(h)
	case "home":
		m.fs.cur = 0
		m.keepFilesInView()
		m.syncSelectedPath()
		return m, m.previewSelectedFile()
	case "end", "G":
		if n > 0 {
			m.fs.cur = n - 1
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
	case "enter", "right", "l":
		if !m.isFlatFiles() && m.fs.cur >= 0 && m.fs.cur < len(m.fs.rows) && m.fs.rows[m.fs.cur].Dir {
			r := m.fs.rows[m.fs.cur]
			if key == "enter" {
				m.fs.tree.Toggle(r.Path)
			} else {
				m.fs.tree.Expand(r.Path)
			}
			m.rebuildFilesSidebar()
			return m, nil
		}
		if _, ok := m.selectedFilePath(); ok {
			m.fs.focusPreview = true
			return m, m.previewSelectedFile()
		}
	case "left", "h":
		if !m.isFlatFiles() && m.fs.cur >= 0 && m.fs.cur < len(m.fs.rows) {
			r := m.fs.rows[m.fs.cur]
			if r.Dir && r.Expanded {
				m.fs.tree.Collapse(r.Path)
				m.rebuildFilesSidebar()
				return m, nil
			}
			if parent := path.Dir(r.Path); parent != "." && parent != "" {
				m.fs.selected = parent
				m.rebuildFilesSidebar()
				return m, nil
			}
		}
		if m.env.DirectFile {
			return m.quit()
		}
		return m.leaveRepoView()
	case "/":
		m.fs.filtering = true
		m.fs.filter.Focus()
		m.fs.cur, m.fs.off = 0, 0
		m.rebuildFilesSidebar()
		return m, m.previewSelectedFile()
	case "O":
		m.openOutlinePicker()
	}
	return m, nil
}

func (m *model) filesMouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	inSide := !m.hideSide && e.X < m.sideWidth()
	h := m.diffRows()
	switch e.Button {
	case tea.MouseButtonWheelUp:
		if inSide {
			m.fs.cur = max(0, m.fs.cur-1)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
		if m.filesDiff {
			m.scrollTo(m.dscroll - 3)
			m.keepCursorInView()
			return m, nil
		}
		m.pv.follow = false
		m.pv.scrollTo(m.pv.scroll-3, h)
		m.pv.keepCursorInView(h)
	case tea.MouseButtonWheelDown:
		if inSide {
			m.fs.cur = min(max(0, m.filesSidebarLen()-1), m.fs.cur+1)
			m.keepFilesInView()
			m.syncSelectedPath()
			return m, m.previewSelectedFile()
		}
		if m.filesDiff {
			m.scrollTo(m.dscroll + 3)
			m.keepCursorInView()
			return m, nil
		}
		m.pv.scrollTo(m.pv.scroll+3, h)
		m.pv.keepCursorInView(h)
	case tea.MouseButtonLeft:
		if e.Action != tea.MouseActionPress || e.Y < 2 || e.Y >= 2+m.bodyHeight() {
			return m, nil
		}
		if !inSide {
			if m.fs.filtering {
				m.fs.filtering = false
				m.fs.filter.Blur()
				m.fs.filter.SetValue("")
				m.rebuildFilesSidebar()
			}
			m.fs.focusPreview = true
			if row := e.Y - 3; row >= 0 { // topBar + topRule + preview header
				if m.filesDiff {
					m.moveCursor(m.dscroll + row)
				} else {
					m.pv.moveCursor(m.pv.scroll+row, h)
				}
			}
			return m, m.blameLater()
		}
		m.fs.focusPreview = false
		m.pv.selStart = -1
		m.dsel = -1
		headerLines := 3 // topBar + topRule + sidebar header
		if m.fs.filtering {
			headerLines += 2 // filter input + hairline separator
		}
		idx := m.fs.off + e.Y - headerLines
		if idx >= 0 && idx < m.filesSidebarLen() {
			m.fs.cur = idx
			m.syncSelectedPath()
			if m.fs.filtering {
				if rel, ok := m.selectedFilePath(); ok {
					return m, m.selectFileInTree(rel, 0, false)
				}
				return m, nil
			}
			if !m.isFlatFiles() && m.fs.rows[idx].Dir {
				m.fs.tree.Toggle(m.fs.rows[idx].Path)
				m.rebuildFilesSidebar()
				return m, nil
			}
			return m, m.previewSelectedFile()
		}
	}
	return m, nil
}

func (m *model) viewFilesFrame() string {
	h := m.bodyHeight()
	body := m.viewFilesBody(h)
	for len(body) < h {
		body = append(body, "")
	}
	splitAt := -1
	if sw := m.sideWidth(); sw > 0 {
		splitAt = sw + 1
	}
	bottom := [2]string{hRule(m.width, splitAt, "┴"), m.footer()}
	if m.prompt.active {
		bottom = m.promptLines()
	}
	lines := make([]string, 0, h+4)
	lines = append(lines, m.topBar(), hRule(m.width, splitAt, "┬"))
	lines = append(lines, body[:h]...)
	lines = append(lines, bottom[0], bottom[1])
	return strings.Join(lines, "\n")
}

func (m *model) viewFilesBody(h int) []string {
	sw, dw := m.sideWidth(), m.diffWidth()
	left := m.filesSidebar(sw, h)
	var right []string
	if m.filesDiff {
		right = m.renderFilesDiffPane(dw, h)
	} else {
		right = m.renderPreviewPane(dw, h, m.fs.focusPreview, false)
	}
	out := make([]string, h)
	div := sDivider.Render(" │ ")
	for i := 0; i < h; i++ {
		r := ""
		if i < len(right) {
			r = right[i]
		}
		if sw == 0 {
			out[i] = r
			continue
		}
		l := strings.Repeat(" ", sw)
		if i < len(left) {
			l = left[i]
		}
		out[i] = l + div + r
	}
	return out
}

func (m *model) filesSidebar(w, h int) []string {
	if w == 0 {
		return nil
	}
	out := make([]string, 0, h)
	// Header: mode/view label + count + ignored indicator.
	hdrTitle := strings.ToUpper(m.fs.view.Name)
	if m.fs.view.ID == "" || m.fs.view.ID == "files" {
		hdrTitle = strings.ToUpper(fileViewNames[m.fs.kind])
	}
	if m.fs.filtering && strings.TrimSpace(m.fs.filter.Value()) == "" {
		hdrTitle = "RECENT"
	} else if m.fs.filtering {
		hdrTitle = "MATCHES"
	}
	sideFocused := !m.fs.focusPreview
	hdr := "  " + sideHeaderStyle(sideFocused).Render(hdrTitle)
	hdr += sDim.Render(fmt.Sprintf("  %d", m.filesSidebarLen()))
	if m.fs.showIgnored {
		hdr += sOrange.Render("  +ignored")
	}
	out = append(out, fit(hdr, w))

	if m.fs.filtering {
		out = append(out, fit("  "+m.fs.filter.View(), w))
		out = append(out, fit("  "+sDivider.Render(strings.Repeat("─", max(0, w-3))), w))
	}

	if m.fs.loading && len(m.fs.entries) == 0 {
		return append(out, fit("  "+sDim.Render("scanning files…"), w))
	}
	if m.filesSidebarLen() == 0 {
		if m.fs.filtering {
			return append(out, fit("  "+sDim.Render("no matching files"), w))
		}
		return append(out, fit("  "+sDim.Render("(no files)"), w))
	}

	status := m.fileStatusMap()
	listH := m.filesSidebarRows()
	total := m.filesSidebarLen()
	hasBar := total > listH && w > 12
	cw := w
	if hasBar {
		cw = w - 2
	}

	if m.isFlatFiles() {
		for i := m.fs.off; i < len(m.fs.flat) && len(out) < h; i++ {
			e := m.fs.flat[i]
			sel := i == m.fs.cur
			cursor := rowCursor(sel, sideFocused)
			name := path.Base(e.Path)
			dir := path.Dir(e.Path)
			if dir == "." {
				dir = ""
			}
			nameStyle := plain
			if e.Ignored {
				nameStyle = sDimmer
			}
			segs := []seg{cursor}
			if code, ok := status[e.Path]; ok {
				segs = append(segs, seg{string(code) + " ", statusStyle(code)})
			} else {
				segs = append(segs, seg{"  ", plain})
			}
			segs = append(segs, seg{name, nameStyle})
			if dir != "" {
				used := 4 + lipgloss.Width(name) + 1
				if room := cw - used; room > 3 {
					segs = append(segs, seg{" " + tail(dir, room), sDimmer})
				}
			}
			rowStr := styledLine(cw, rowHL(sel, sideFocused), segs...)
			if hasBar {
				rowStr += " " + scrollThumbCell(i-m.fs.off, listH, m.fs.off, total)
			}
			out = append(out, rowStr)
		}
		return out
	}

	for i := m.fs.off; i < len(m.fs.rows) && len(out) < h; i++ {
		r := m.fs.rows[i]
		sel := i == m.fs.cur
		cursor := rowCursor(sel, sideFocused)
		indent := strings.Repeat("  ", min(r.Depth, 8))
		var segs []seg
		if r.Dir {
			glyph := "▸ "
			if r.Expanded {
				glyph = "▾ "
			}
			dirStyle := sOrange
			if r.Ignored {
				dirStyle = sDimmer
			}
			segs = []seg{cursor, {indent, plain}, {glyph, sDim}, {r.Name, dirStyle}}
		} else {
			nameStyle := plain
			if r.Ignored {
				nameStyle = sDimmer
			}
			segs = []seg{cursor, {indent, plain}}
			if code, ok := status[r.Path]; ok {
				segs = append(segs, seg{string(code) + " ", statusStyle(code)})
			} else {
				segs = append(segs, seg{"  ", plain})
			}
			segs = append(segs, seg{r.Name, nameStyle})
		}
		rowStr := styledLine(cw, rowHL(sel, sideFocused), segs...)
		if hasBar {
			rowStr += " " + scrollThumbCell(i-m.fs.off, listH, m.fs.off, total)
		}
		out = append(out, rowStr)
	}
	return out
}
