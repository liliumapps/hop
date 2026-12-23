package tui

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

// ---- File Jump History (Alt+← / Alt+→) ----

const maxNavHistory = 50

type navLoc struct {
	root  string
	isGit bool
	rel   string
	line  int
}

func (m *model) currentNavLoc() (navLoc, bool) {
	if m.mode != modeFiles || m.fs.root == "" || m.pv.relPath == "" {
		return navLoc{}, false
	}
	ln := 1
	if m.pv.doc != nil {
		ln = m.pv.doc.LineAt(m.pv.cur)
	}
	return navLoc{
		root:  m.fs.root,
		isGit: m.fs.isGit,
		rel:   m.pv.relPath,
		line:  ln,
	}, true
}

// pushNav records the current file location before jumping to targetRel.
func (m *model) pushNav(targetRoot, targetRel string) {
	if m.navigating {
		return
	}
	cur, ok := m.currentNavLoc()
	if !ok {
		return
	}
	if cur.root == targetRoot && cur.rel == targetRel {
		return
	}
	// Truncate any forward history when branching off.
	if m.navIdx >= 0 && m.navIdx+1 < len(m.navHist) {
		m.navHist = m.navHist[:m.navIdx+1]
	}
	if n := len(m.navHist); n > 0 && m.navHist[n-1].root == cur.root && m.navHist[n-1].rel == cur.rel {
		m.navHist[n-1].line = cur.line
	} else {
		m.navHist = append(m.navHist, cur)
		if len(m.navHist) > maxNavHistory {
			m.navHist = m.navHist[len(m.navHist)-maxNavHistory:]
		}
	}
	m.navIdx = len(m.navHist) // cursor sits past the end until user steps back
}

func (m *model) navBack() tea.Cmd {
	if len(m.navHist) == 0 || m.navIdx <= 0 {
		m.flash = "no previous file in history"
		return nil
	}
	// Save current position at the end so Forward returns here.
	if m.navIdx == len(m.navHist) {
		if cur, ok := m.currentNavLoc(); ok {
			last := m.navHist[len(m.navHist)-1]
			if last.root != cur.root || last.rel != cur.rel {
				m.navHist = append(m.navHist, cur)
			}
		}
	}
	m.navIdx--
	return m.jumpNavLoc(m.navHist[m.navIdx])
}

func (m *model) navForward() tea.Cmd {
	if m.navIdx < 0 || m.navIdx+1 >= len(m.navHist) {
		m.flash = "no next file in history"
		return nil
	}
	m.navIdx++
	return m.jumpNavLoc(m.navHist[m.navIdx])
}

func (m *model) jumpNavLoc(loc navLoc) tea.Cmd {
	m.navigating = true
	defer func() { m.navigating = false }()
	keepPreviewFocus := m.mode == modeFiles && m.fs.focusPreview
	m.filesDiff = false
	if m.mode == modeFiles && m.fs.root == loc.root {
		return m.selectFileInTree(loc.rel, loc.line, keepPreviewFocus)
	}
	return m.openFiles(loc.root, loc.isGit, loc.rel, loc.line, keepPreviewFocus)
}

// ---- Resizable Sidebar (< / > and mouse drag on │ divider) ----

func (m *model) clampSideWidth(w int) int {
	maxW := min(64, max(20, m.width-24))
	return max(20, min(w, maxW))
}

func (m *model) resizeSidebar(delta int) tea.Cmd {
	if m.hideSide {
		m.flash = "sidebar hidden — press b to show"
		return nil
	}
	cur := m.sideWidth()
	next := m.clampSideWidth(cur + delta)
	if next == cur {
		return nil
	}
	m.sideW = next
	m.syncGlobalState()
	return m.refreshAfterSidebarResize()
}

func (m *model) refreshAfterSidebarResize() tea.Cmd {
	switch m.mode {
	case modeChanges, modeLog:
		m.relayout()
		if m.changesPreview && m.pv.absPath != "" {
			return m.requestPreview(m.pv.absPath, m.pv.relPath, true)
		}
		if m.env.Diff != "" {
			m.diffKey = ""
			return m.requestDiff()
		}
	case modeFiles:
		if m.filesDiff {
			m.relayout()
			if m.env.Diff != "" {
				m.diffKey = ""
				return m.requestFilesDiff()
			}
			return nil
		}
		if m.pv.absPath != "" {
			return m.requestPreview(m.pv.absPath, m.pv.relPath, true)
		}
	case modeSearch:
		if m.pv.absPath != "" {
			return m.requestPreview(m.pv.absPath, m.pv.relPath, true)
		}
	}
	return nil
}

func (m *model) handleDividerDrag(e tea.MouseMsg) (tea.Cmd, bool) {
	if m.hideSide {
		m.draggingSide = false
		return nil, false
	}
	sw := m.sideWidth()
	switch e.Action {
	case tea.MouseActionPress:
		if e.Button == tea.MouseButtonLeft && e.Y >= 2 && e.Y < m.height-2 && e.X >= sw && e.X < sw+m.betweenPanes() {
			m.draggingSide = true
			return nil, true
		}
	case tea.MouseActionMotion:
		if m.draggingSide {
			m.sideW = m.clampSideWidth(e.X - m.sp.gutter)
			if m.mode == modeChanges || m.mode == modeLog || (m.mode == modeFiles && m.filesDiff) {
				m.relayout()
			}
			return nil, true
		}
	case tea.MouseActionRelease:
		if m.draggingSide {
			m.draggingSide = false
			m.syncGlobalState()
			return m.refreshAfterSidebarResize(), true
		}
	}
	return nil, false
}

// ---- Quick Diff Peek inside Files (p toggle) ----

func (m *model) selectedGitFile() (git.File, bool, bool) {
	if !m.fs.isGit || m.fs.root == "" {
		return git.File{}, false, false
	}
	rel, ok := m.selectedFilePath()
	if !ok || rel == "" {
		return git.File{}, false, false
	}
	rs := m.states[m.fs.root]
	if rs == nil || !rs.loaded {
		return git.File{}, false, false
	}
	for _, f := range rs.st.Files {
		if f.Path == rel {
			staged := !f.Untrack && !f.Conflict && f.Y == '.' && f.X != '.'
			return f, staged, true
		}
	}
	return git.File{}, false, false
}

func (m *model) toggleFilesDiff() tea.Cmd {
	if !m.fs.isGit {
		m.flash = "not a git repository"
		return nil
	}
	if m.filesDiff {
		m.filesDiff = false
		m.dsel = -1
		m.flash = "preview view (p for diff)"
		return m.previewSelectedFile()
	}
	if _, _, ok := m.selectedGitFile(); !ok {
		m.flash = "no git changes for this file"
		return nil
	}
	m.filesDiff = true
	m.dscroll, m.dcur, m.dx = 0, 0, 0
	m.dsel = -1
	m.dsearch, m.dhits, m.dhitSet = "", nil, nil
	m.diff, m.diffKey, m.dv, m.dd, m.dfiles = nil, "", nil, nil, nil
	m.flash = "diff peek (p for preview)"
	return m.requestFilesDiff()
}

func (m *model) requestFilesDiff() tea.Cmd { return m.readFilesDiff(false) }
func (m *model) reloadFilesDiff() tea.Cmd  { return m.readFilesDiff(true) }

func (m *model) readFilesDiff(again bool) tea.Cmd {
	if !m.filesDiff {
		return nil
	}
	f, staged, ok := m.selectedGitFile()
	if !ok {
		m.filesDiff = false
		return m.previewSelectedFile()
	}
	width := m.diffWidth()
	filter := m.diffFilter(width)
	row := fmt.Sprintf("filesdiff\x00%s\x00%s", m.fs.root, f.Path)
	key := row + fmt.Sprintf("\x00%v\x00%v", staged, m.fullCtx)
	if filter != "" {
		key += fmt.Sprintf("\x00%d", width)
	}
	auto := key == m.diffKey
	if auto && (!again || m.diffBusy) {
		return nil
	}
	repo := m.fs.root
	opt := git.DiffOptions{Filter: filter, Width: width}
	if m.fullCtx {
		opt.Context = 1 << 20
	}
	return m.startDiff(key, row, auto, func() diffMsg {
		fp := git.Fingerprint(repo, f.Path)
		res, err := git.Diff(context.Background(), repo, f, staged, opt)
		return diffMsg{path: f.Path, res: res, err: err, print: fp}
	})
}

func (m *model) renderFilesDiffPane(w, h int) []string {
	rel, ok := m.selectedFilePath()
	if !ok {
		return []string{fit(" "+sDim.Render("select a file to preview"), w)}
	}
	focused := m.fs.focusPreview
	title := paneTitleStyle(focused)
	left := " " + title.Render(rel) + "  " + sDim.Render("diff")
	if lo, hi, ok := m.diffSelRange(); ok {
		left += "  " + sYellow.Render(fmt.Sprintf("[VISUAL %dL]", hi-lo+1))
	}
	if m.dsearch != "" {
		left += "  " + sYellow.Render(fmt.Sprintf("/%s (%d)", m.dsearch, len(m.dhits)))
	}
	if m.dx > 0 {
		left += sDimmer.Render(fmt.Sprintf("  →%d", m.dx))
	}
	var rightParts []string
	if focused {
		if _, n := m.cursorText(); n > 0 {
			rightParts = append(rightParts, sDim.Render(fmt.Sprintf("Ln %d", n)))
		}
	}
	switch {
	case m.dv != nil && m.dd != nil && m.dv.Mode() == diffview.File:
		if _, removed := m.dd.Whole(); removed {
			rightParts = append(rightParts, sRed.Render(fmt.Sprintf("deleted · %d lines", m.dd.Removed)))
		} else {
			rightParts = append(rightParts, sGreen.Render(fmt.Sprintf("new file · %d lines", m.dd.Added)))
		}
	case m.dd != nil && m.dv != nil:
		stat := sGreen.Render(fmt.Sprintf("+%d", m.dd.Added)) + " " + sRed.Render(fmt.Sprintf("−%d", m.dd.Removed))
		if n := len(m.dv.Hunks()); n > 0 {
			stat += sDim.Render(fmt.Sprintf(" · hunk %d/%d", m.dv.HunkAt(m.dcur)+1, n))
		}
		rightParts = append(rightParts, stat)
	}
	right := strings.Join(rightParts, sDimmer.Render(" · "))
	out := []string{joinEnds(left, right, w)}

	viewH := max(1, h-1)
	total := m.diffLen()
	hasBar := total > viewH && w > 12
	cw := w
	if hasBar {
		cw = w - 2
	}
	for i := 0; i < viewH; i++ {
		j := m.dscroll + i
		var rowStr string
		switch {
		case m.dv != nil:
			if j >= m.dv.Len() {
				return out
			}
			m.dv.Cursor = -1
			m.dv.SelStart, m.dv.SelEnd = -1, -1
			if focused {
				m.dv.Cursor = m.dcur
				if lo, hi, ok := m.diffSelRange(); ok {
					m.dv.SelStart, m.dv.SelEnd = lo, hi
				}
			}
			rowStr = m.dv.Render(j, cw, m.dx)
		case j < len(m.diff):
			if focused && j == m.dcur {
				rowStr = sAccent.Render("▌") + ansi.Cut(m.diff[j], m.dx+1, m.dx+cw) + "\x1b[0m"
			} else {
				rowStr = ansi.Cut(m.diff[j], m.dx, m.dx+cw) + "\x1b[0m"
			}
		default:
			return out
		}
		if hasBar {
			rowStr += " " + scrollThumbCell(i, viewH, m.dscroll, total)
		}
		out = append(out, rowStr)
	}
	return out
}

// ---- Basic File Operations in Files View (Palette-first) ----

func safeJoinUnder(root, rel string) (abs, cleanRel string, ok bool) {
	rel = strings.TrimSpace(rel)
	rel = strings.TrimPrefix(filepath.ToSlash(rel), "/")
	if rel == "" {
		return "", "", false
	}
	cleaned := path.Clean(rel)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", "", false
	}
	abs = filepath.Join(root, filepath.FromSlash(cleaned))
	if !place.Within(abs, root) || abs == root {
		return "", "", false
	}
	return abs, cleaned, true
}

func (m *model) currentFilesDirPrefix() string {
	if !m.isFlatFiles() && m.fs.cur >= 0 && m.fs.cur < len(m.fs.rows) {
		r := m.fs.rows[m.fs.cur]
		if r.Dir {
			return r.Path + "/"
		}
		if d := path.Dir(r.Path); d != "." && d != "" {
			return d + "/"
		}
		return ""
	}
	if rel, ok := m.selectedFilePath(); ok {
		if d := path.Dir(rel); d != "." && d != "" {
			return d + "/"
		}
	}
	return ""
}

func (m *model) newFilePrompt() tea.Cmd {
	if m.fs.root == "" {
		return nil
	}
	root, isGit := m.fs.root, m.fs.isGit
	prefix := m.currentFilesDirPrefix()
	m.ask("New file in "+filepath.Base(root), "relative path · enter create · esc cancel", prefix, func(m *model, v string) (tea.Model, tea.Cmd) {
		abs, rel, ok := safeJoinUnder(root, v)
		if !ok {
			m.flash = "invalid path"
			return m, nil
		}
		if _, err := os.Stat(abs); err == nil {
			m.flash = rel + " already exists"
			return m, nil
		}
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			m.flash = err.Error()
			return m, nil
		}
		if err := os.WriteFile(abs, nil, 0o644); err != nil {
			m.flash = err.Error()
			return m, nil
		}
		m.fs.pendingSelect = rel
		m.fs.pendingFocus = m.hideSide
		m.flash = "created " + rel
		cmds := []tea.Cmd{m.loadFileTree(root, isGit)}
		if isGit {
			cmds = append(cmds, m.requestStatus(root, true))
		}
		return m, tea.Batch(cmds...)
	})
	return nil
}

func (m *model) renameFilePrompt() tea.Cmd {
	rel, ok := m.selectedFilePath()
	if !ok || m.fs.root == "" {
		m.flash = "select a file to rename"
		return nil
	}
	root, isGit := m.fs.root, m.fs.isGit
	srcAbs := filepath.Join(root, filepath.FromSlash(rel))
	m.ask("Rename / move "+rel, "new relative path · enter rename · esc cancel", rel, func(m *model, v string) (tea.Model, tea.Cmd) {
		dstAbs, dstRel, ok := safeJoinUnder(root, v)
		if !ok {
			m.flash = "invalid destination path"
			return m, nil
		}
		if dstRel == rel {
			return m, nil
		}
		if _, err := os.Stat(dstAbs); err == nil {
			m.flash = dstRel + " already exists"
			return m, nil
		}
		if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
			m.flash = err.Error()
			return m, nil
		}
		if err := os.Rename(srcAbs, dstAbs); err != nil {
			m.flash = err.Error()
			return m, nil
		}
		m.fs.pendingSelect = dstRel
		m.fs.pendingFocus = m.hideSide
		m.flash = fmt.Sprintf("moved %s → %s", path.Base(rel), dstRel)
		cmds := []tea.Cmd{m.loadFileTree(root, isGit)}
		if isGit {
			cmds = append(cmds, m.requestStatus(root, true))
		}
		return m, tea.Batch(cmds...)
	})
	return nil
}

func (m *model) duplicateFilePrompt() tea.Cmd {
	rel, ok := m.selectedFilePath()
	if !ok || m.fs.root == "" {
		m.flash = "select a file to duplicate"
		return nil
	}
	root, isGit := m.fs.root, m.fs.isGit
	srcAbs := filepath.Join(root, filepath.FromSlash(rel))
	ext := path.Ext(rel)
	initial := strings.TrimSuffix(rel, ext) + "_copy" + ext
	m.ask("Duplicate "+rel, "destination path · enter copy · esc cancel", initial, func(m *model, v string) (tea.Model, tea.Cmd) {
		dstAbs, dstRel, ok := safeJoinUnder(root, v)
		if !ok {
			m.flash = "invalid destination path"
			return m, nil
		}
		if _, err := os.Stat(dstAbs); err == nil {
			m.flash = dstRel + " already exists"
			return m, nil
		}
		fi, err := os.Stat(srcAbs)
		if err != nil {
			m.flash = err.Error()
			return m, nil
		}
		data, err := os.ReadFile(srcAbs)
		if err != nil {
			m.flash = err.Error()
			return m, nil
		}
		if err := os.MkdirAll(filepath.Dir(dstAbs), 0o755); err != nil {
			m.flash = err.Error()
			return m, nil
		}
		if err := os.WriteFile(dstAbs, data, fi.Mode().Perm()); err != nil {
			m.flash = err.Error()
			return m, nil
		}
		m.fs.pendingSelect = dstRel
		m.fs.pendingFocus = m.hideSide
		m.flash = "duplicated to " + dstRel
		cmds := []tea.Cmd{m.loadFileTree(root, isGit)}
		if isGit {
			cmds = append(cmds, m.requestStatus(root, true))
		}
		return m, tea.Batch(cmds...)
	})
	return nil
}

func (m *model) deleteFileConfirm() tea.Cmd {
	rel, ok := m.selectedFilePath()
	if !ok || m.fs.root == "" {
		m.flash = "select a file to delete"
		return nil
	}
	root, isGit := m.fs.root, m.fs.isGit
	abs := filepath.Join(root, filepath.FromSlash(rel))
	m.confirm(fmt.Sprintf("Delete %s? This cannot be undone.", rel), func(m *model) (tea.Model, tea.Cmd) {
		if err := os.Remove(abs); err != nil {
			m.flash = err.Error()
			return m, nil
		}
		m.filesDiff = false
		if m.pv.absPath == abs {
			m.pv.clear()
		}
		m.fs.selected = ""
		m.flash = "deleted " + rel
		cmds := []tea.Cmd{m.loadFileTree(root, isGit)}
		if isGit {
			cmds = append(cmds, m.requestStatus(root, true))
		}
		return m, tea.Batch(cmds...)
	})
	return nil
}

// ---- Git Worktrees (Switch / New / Remove) ----

type worktreeAddedMsg struct {
	job    int
	dest   string
	branch string
	err    error
}

func (m *model) worktreePicker(repo string) tea.Cmd {
	wts := git.Worktrees(context.Background(), repo)
	if len(wts) == 0 {
		m.flash = "no git worktrees found"
		return nil
	}
	resolvedRepo := repo
	if r, err := filepath.EvalSymlinks(repo); err == nil {
		resolvedRepo = r
	}
	var cs []command
	activeIdx := 0
	for _, wt := range wts {
		if wt.Bare {
			continue
		}
		wt := wt
		br := wt.Branch
		if br == "" {
			br = "@" + wt.Head
		}
		label := fmt.Sprintf("%s  (%s)  %s", filepath.Base(wt.Path), br, tildify(wt.Path))
		if wt.Path == resolvedRepo {
			label += "  •"
			activeIdx = len(cs)
		}
		cat := "Worktree"
		if wt.Main {
			cat = "Main"
		}
		cs = append(cs, command{
			cat:  cat,
			name: label,
			run: func(m *model) (tea.Model, tea.Cmd) {
				m.indexWorktree(wt.Path)
				viewID := m.activeView.ID
				if m.mode == modeList {
					viewID = ""
				}
				return m, m.openView(wt.Path, true, viewID)
			},
		})
	}
	if len(cs) == 0 {
		m.flash = "no linked worktrees"
		return nil
	}
	m.openPickerAt("Worktrees · "+filepath.Base(repo), cs, activeIdx)
	return nil
}

func (m *model) newWorktreePrompt(repo string) tea.Cmd {
	m.ask("New worktree branch for "+filepath.Base(repo), "branch name · enter create · esc cancel", "", func(m *model, branch string) (tea.Model, tea.Cmd) {
		safe := strings.NewReplacer("/", "-", " ", "-", "\\", "-").Replace(strings.TrimSpace(branch))
		if safe == "" {
			m.flash = "invalid branch name"
			return m, nil
		}
		dest := filepath.Join(filepath.Dir(repo), filepath.Base(repo)+"-"+safe)
		if _, err := os.Stat(dest); err == nil {
			m.flash = filepath.Base(dest) + " already exists"
			return m, nil
		}
		j, spin := m.startJob("Creating worktree "+safe, 1)
		id := j.id
		return m, tea.Batch(spin, func() tea.Msg {
			err := git.WorktreeAdd(context.Background(), repo, dest, branch)
			return worktreeAddedMsg{job: id, dest: dest, branch: branch, err: err}
		})
	})
	return nil
}

func (m *model) finishWorktreeAdd(msg worktreeAddedMsg) tea.Cmd {
	if msg.err != nil {
		return m.endJob(msg.job, "worktree failed: "+msg.err.Error(), true)
	}
	end := m.endJob(msg.job, "worktree "+filepath.Base(msg.dest)+" ("+msg.branch+")", false)
	m.indexWorktree(msg.dest)
	if m.trees.open {
		m.trees.keep, m.trees.cur = msg.dest, -1
		return tea.Batch(end, m.loadTrees())
	}
	viewID := m.activeView.ID
	if m.mode == modeList {
		viewID = ""
	}
	return tea.Batch(end, m.openView(msg.dest, true, viewID))
}

func (m *model) removeWorktreePicker(repo string) tea.Cmd {
	wts := git.Worktrees(context.Background(), repo)
	resolvedRepo := repo
	if r, err := filepath.EvalSymlinks(repo); err == nil {
		resolvedRepo = r
	}
	var cs []command
	for _, wt := range wts {
		if wt.Main || wt.Bare || wt.Path == resolvedRepo {
			continue
		}
		wt := wt
		br := wt.Branch
		if br == "" {
			br = "@" + wt.Head
		}
		cs = append(cs, command{
			cat:  "Worktree",
			name: fmt.Sprintf("%s  (%s)  %s", filepath.Base(wt.Path), br, tildify(wt.Path)),
			warn: true,
			run: func(m *model) (tea.Model, tea.Cmd) {
				m.confirmRemoveTree(repo, wt)
				return m, nil
			},
		})
	}
	if len(cs) == 0 {
		m.flash = "no removable linked worktrees (cannot remove main or active worktree)"
		return nil
	}
	m.openPicker("Remove worktree · "+filepath.Base(repo), cs)
	return nil
}

func (m *model) indexWorktree(dest string) {
	if r, err := filepath.EvalSymlinks(dest); err == nil {
		dest = r
	}
	if _, ok := m.ix.Get(dest); ok {
		return
	}
	p := place.Place{Path: dest, Name: filepath.Base(dest), Kind: place.Repo, Learned: true}
	if g, ok := m.ix.GroupAbove(dest); ok {
		p.Parent = g.Path
	}
	m.ix.Upsert(p)
	for _, u := range discover.Units(dest) {
		u.Learned = true
		m.ix.Upsert(u)
	}
	m.ix.Arrange()
	if m.env.SaveIndex != nil {
		m.env.SaveIndex(m.ix)
	}
}
