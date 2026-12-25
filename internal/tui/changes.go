package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/git"
)

// layout is the diff layout choice; auto picks split when the pane is wide.
type layout int

const (
	layoutAuto layout = iota
	layoutInline
	layoutSplit
)

var layoutNames = [...]string{"auto", "inline", "side by side"}

// layoutIDs end the layouts' action IDs.
var layoutIDs = [...]string{"auto", "inline", "split"}

// sideWidth is the sidebar's width (0 when hidden).
func (m *model) sideWidth() int {
	if m.hideSide {
		return 0
	}
	if m.sideW > 0 {
		return m.clampSideWidth(m.sideW)
	}
	return max(26, min(42, m.width*24/100))
}

// diffWidth is the width of the diff pane.
func (m *model) diffWidth() int {
	if sw := m.sideWidth(); sw > 0 {
		return max(10, m.width-sw-m.betweenPanes())
	}
	return max(10, m.width)
}

// diffRows is how many diff rows fit under the diff pane's header line.
func (m *model) diffRows() int { return max(1, m.bodyHeight()-1-m.sp.gap) }

func (m *model) diffMode() diffview.Mode {
	switch m.layout {
	case layoutInline:
		return diffview.Inline
	case layoutSplit:
		return diffview.Split
	}
	if m.diffWidth() >= max(1, m.env.WideAt) {
		return diffview.Split
	}
	return diffview.Inline
}

// relayout lays the parsed diff out for the current mode and width.
func (m *model) relayout() {
	switch {
	case m.dfiles != nil:
		m.dv = diffview.LayoutFiles(m.dfiles, m.diffMode(), m.dheader)
	case m.dd != nil:
		m.dv = m.dd.Layout(m.diffMode())
		m.syncDone()
	}
	m.scrollTo(m.dscroll)
}

func (m *model) diffLen() int {
	if m.dv != nil {
		return m.dv.Len()
	}
	return len(m.diff)
}

func (m *model) scrollTo(n int) {
	m.dscroll = max(0, min(n, m.diffCards().maxScroll(m.diffLen(), m.diffRows())))
}

// moveCursor puts the diff cursor on row n and scrolls it into view, with the
// comments under it.
func (m *model) moveCursor(n int) {
	m.dcur = max(0, min(n, m.diffLen()-1))
	m.dscroll = m.diffCards().reveal(m.dcur, m.dscroll, m.diffLen(), m.diffRows())
}

// keepCursorInView moves the cursor after the view scrolled under it.
func (m *model) keepCursorInView() {
	last := m.diffCards().lastVisible(m.dscroll, m.diffLen(), m.diffRows())
	m.dcur = max(m.dscroll, min(m.dcur, last))
}

// drawDiff adds the diff's rows and comments to a pane with a header line.
func (m *model) drawDiff(out []string, w, h int, focused bool) []string {
	if m.dv != nil {
		m.dv.Cursor, m.dv.SelStart, m.dv.SelEnd = -1, -1, -1
		if focused {
			m.dv.Cursor = m.dcur
			if lo, hi, ok := m.diffSelRange(); ok {
				m.dv.SelStart, m.dv.SelEnd = lo, hi
			}
		}
	}
	return m.drawRows(out, w, max(1, h-1), m.dscroll, m.diffLen(), m.diffCards(), func(i, cw int) string {
		switch {
		case m.dv != nil:
			return m.dv.Render(i, cw, m.dx)
		case focused && i == m.dcur:
			return sAccent.Render("▌") + ansi.Cut(m.diff[i], m.dx+1, m.dx+cw) + "\x1b[0m"
		}
		return ansi.Cut(m.diff[i], m.dx, m.dx+cw) + "\x1b[0m"
	})
}

// jumpHunk moves the cursor to the next or previous hunk and shows it on top.
func (m *model) jumpHunk(dir int) {
	if m.dv == nil {
		return
	}
	hs := m.dv.Hunks()
	target := -1
	if dir > 0 {
		for _, h := range hs {
			if h > m.dcur {
				target = h
				break
			}
		}
	} else {
		for i := len(hs) - 1; i >= 0; i-- {
			if hs[i] < m.dcur {
				target = hs[i]
				break
			}
		}
	}
	if target >= 0 {
		m.scrollTo(target)
		m.moveCursor(target + 1)
	}
}

// cursorPath is the file under the diff cursor, relative to its repo.
func (m *model) cursorPath() string {
	if m.mode == modeFiles && m.filesDiff {
		if rel, ok := m.selectedFilePath(); ok {
			return rel
		}
		return m.pv.relPath
	}
	if m.treeFocused() && m.ft.rows[m.ft.cur].dir() {
		return ""
	}
	if m.dv != nil {
		if p := m.dv.FileAt(m.dcur); p != "" {
			return p
		}
	}
	if r, ok := m.currentRow(); ok && r.isFile() {
		return r.file.Path
	}
	return ""
}

// editLine is the line the editor should open at: the cursor's line, or the
// first change while the cursor is still at the top.
func (m *model) editLine() int {
	if m.dv != nil && (m.dcur > 0 || m.dfiles != nil) {
		return m.dv.LineAt(m.dcur)
	}
	return m.diffLine
}

// cursorText returns the text and line number under the diff cursor.
func (m *model) cursorText() (text string, line int) {
	if m.dv != nil {
		return m.dv.TextAt(m.dcur)
	}
	if m.dcur < len(m.diff) {
		return ansi.Strip(m.diff[m.dcur]), 0
	}
	return "", 0
}

func (m *model) diffSelRange() (lo, hi int, active bool) {
	if m.dsel < 0 || m.diffLen() == 0 {
		return m.dcur, m.dcur, false
	}
	lo, hi = m.dsel, m.dcur
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi, true
}

func (m *model) copyLine(withRef bool) tea.Cmd {
	lo, hi, _ := m.diffSelRange()
	m.dsel = -1
	if !withRef {
		var out []string
		for i := lo; i <= hi; i++ {
			if m.dv != nil {
				if t, ok := m.dv.CodeAt(i); ok {
					out = append(out, t)
				}
			} else if i < len(m.diff) {
				out = append(out, ansi.Strip(m.diff[i]))
			}
		}
		if len(out) == 0 {
			m.flash = "no code on this line to copy"
			return nil
		}
		return m.copy(strings.Join(out, "\n"))
	}
	ref := m.cursorPath()
	if ref == "" {
		return nil
	}
	startLine, endLine := 0, 0
	for i := lo; i <= hi; i++ {
		if m.dv != nil {
			if _, n := m.dv.TextAt(i); n > 0 {
				if startLine == 0 {
					startLine = n
				}
				endLine = n
			}
		}
	}
	switch {
	case startLine > 0 && endLine > startLine:
		ref = fmt.Sprintf("%s:%d-%d", ref, startLine, endLine)
	case startLine > 0:
		ref = fmt.Sprintf("%s:%d", ref, startLine)
	}
	return m.copy(ref)
}

func (m *model) copyDiffSnippet() tea.Cmd {
	ref := m.cursorPath()
	if ref == "" {
		return nil
	}
	lo, hi, _ := m.diffSelRange()
	m.dsel = -1
	loc, lang, text := m.diffSnippet(ref, lo, hi)
	if text == "" {
		m.flash = "no code on this line to copy"
		return nil
	}
	fence := "```"
	if strings.Contains(text, "```") {
		fence = "~~~~"
	}
	return m.copy(fmt.Sprintf("`%s`\n%s%s\n%s\n%s", loc, fence, lang, text, fence))
}

func (m *model) toggleChangesPreview() tea.Cmd {
	r, ok := m.currentRow()
	if !ok || !r.isFile() {
		m.flash = "select a file to preview"
		return nil
	}
	m.changesPreview = !m.changesPreview
	m.dsel = -1
	m.saveProjectState()
	if !m.changesPreview {
		m.flash = "diff view"
		return m.requestDiff()
	}
	m.flash = "preview view (p for diff · m raw)"
	return m.requestPreview(filepath.Join(r.repo, filepath.FromSlash(r.file.Path)), r.file.Path, false)
}

func (m *model) openDiffSearch() {
	m.ask("Search in diff", "enter search · esc cancel", m.dsearch, func(m *model, q string) (tea.Model, tea.Cmd) {
		n := m.setDiffSearch(q)
		if n == 0 {
			m.flash = fmt.Sprintf("no matches for %q", q)
		} else {
			m.focusDiff = true
			m.flash = fmt.Sprintf("%d match%s (n/N next/prev)", n, pluralES(n))
		}
		return m, nil
	})
}

func (m *model) setDiffSearch(q string) int {
	m.dsearch = q
	m.dhits = nil
	m.dhitSet = nil
	if q == "" {
		return 0
	}
	lower := q == strings.ToLower(q)
	needle := q
	if lower {
		needle = strings.ToLower(q)
	}
	total := m.diffLen()
	for i := 0; i < total; i++ {
		var txt string
		if m.dv != nil {
			txt, _ = m.dv.TextAt(i)
		} else if i < len(m.diff) {
			txt = ansi.Strip(m.diff[i])
		}
		hay := txt
		if lower {
			hay = strings.ToLower(txt)
		}
		if strings.Contains(hay, needle) {
			m.dhits = append(m.dhits, i)
		}
	}
	if len(m.dhits) > 0 {
		m.dhitSet = make(map[int]bool, len(m.dhits))
		for _, r := range m.dhits {
			m.dhitSet[r] = true
		}
		target := m.dhits[0]
		for _, r := range m.dhits {
			if r >= m.dcur {
				target = r
				break
			}
		}
		m.moveCursor(target)
	}
	return len(m.dhits)
}

func (m *model) nextMatchOrHunk(dir int) tea.Cmd {
	if m.changesPreview {
		if m.pv.search != "" {
			if idx, tot, ok := m.pv.nextHit(dir, m.diffRows()); ok {
				m.flash = fmt.Sprintf("match %d/%d", idx, tot)
			} else {
				m.flash = "no matches"
			}
		}
		return nil
	}
	if m.dsearch != "" {
		if len(m.dhits) == 0 {
			m.flash = "no matches"
			return nil
		}
		if dir > 0 {
			for i, r := range m.dhits {
				if r > m.dcur {
					m.moveCursor(r)
					m.flash = fmt.Sprintf("match %d/%d", i+1, len(m.dhits))
					return m.blameLater()
				}
			}
			m.moveCursor(m.dhits[0])
			m.flash = fmt.Sprintf("match 1/%d", len(m.dhits))
			return m.blameLater()
		}
		for i := len(m.dhits) - 1; i >= 0; i-- {
			if m.dhits[i] < m.dcur {
				m.moveCursor(m.dhits[i])
				m.flash = fmt.Sprintf("match %d/%d", i+1, len(m.dhits))
				return m.blameLater()
			}
		}
		last := len(m.dhits) - 1
		m.moveCursor(m.dhits[last])
		m.flash = fmt.Sprintf("match %d/%d", len(m.dhits), len(m.dhits))
		return m.blameLater()
	}
	if r, ok := m.currentRow(); ok && r.sec == secConflict && m.dv != nil {
		return m.jumpConflict(dir)
	}
	m.jumpHunk(dir)
	return m.blameLater()
}

func (m *model) setDiff(r diffMsg) {
	defer func() {
		if l := m.land; l.do != nil && r.row == l.row {
			m.land = landing{}
			l.do(m)
		}
	}()
	sameRow := r.row == m.shownRow
	if sameRow && r.auto && r.err == nil && r.res.Raw == m.raw && r.res.Text == m.shownText {
		m.shownFP = r.print // nothing moved
		return
	}
	at := m.anchorDiff()
	if r.auto {
		m.dsel = -1
		if r.path != "" {
			m.flash = filepath.Base(r.path) + " changed on disk, diff updated"
		}
	}
	m.forgetBlame()
	m.shownRow, m.shownText, m.shownFP = r.row, r.res.Text, r.print
	m.hunkKeys = nil
	m.diffLine = r.res.Line
	m.raw = r.res.Raw
	m.dd, m.dv, m.diff, m.dfiles, m.dheader = nil, nil, nil, nil, nil
	if r.res.Warn != "" {
		m.flash = r.res.Warn
	}
	switch {
	case r.err != nil:
		m.diff = []string{sErr.Render(r.err.Error())}
	case r.multi:
		m.dfiles = diffview.ParseFiles(r.res.Raw)
		for _, f := range m.dfiles {
			f.Diff.Highlight(f.Path)
		}
		m.dheader = r.header
		if m.dfiles == nil {
			m.dfiles = []diffview.FileDiff{}
		}
	case r.res.Text != "": // rendered by the configured filter
		m.diff = strings.Split(strings.ReplaceAll(strings.TrimRight(r.res.Text, "\n"), "\t", "    "), "\n")
	case strings.TrimSpace(r.res.Raw) == "":
		m.diff = []string{sDim.Render("(no textual diff)")}
	default:
		m.dd = diffview.Parse(r.res.Raw)
		m.dd.Highlight(r.path)
		if len(m.dd.Hunks) == 0 && len(m.dd.Meta) == 0 {
			m.diff = []string{sDim.Render("(no textual diff)")}
			m.dd = nil
		}
	}
	if m.dd != nil {
		for _, h := range m.dd.Hunks {
			m.hunkKeys = append(m.hunkKeys, h.Key())
		}
	}
	m.relayout()
	m.readFileTree()
	if sameRow {
		m.restoreDiff(at)
	} else {
		m.moveCursor(m.dcur)
	}
	if m.dsearch != "" {
		cur, top := m.dcur, m.dscroll
		m.setDiffSearch(m.dsearch)
		m.scrollTo(top)
		m.moveCursor(cur)
	}
}

// refreshRepo reloads status and history after a change to repo.
func (m *model) refreshRepo(repo string) tea.Cmd {
	m.diffKey = ""
	cmds := []tea.Cmd{m.requestStatus(repo, true), m.requestGitInfo(repo)}
	if m.changesPreview && m.pv.absPath != "" {
		m.pv.key = ""
		cmds = append(cmds, m.requestPreview(m.pv.absPath, m.pv.relPath, true))
	}
	return tea.Batch(cmds...)
}

func (m *model) updateChanges(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	half := max(1, m.diffRows()/2)
	key := k.String()
	blame := m.blameLater()
	switch key {
	case "q":
		return m.quitKey()
	case "esc":
		if m.changesPreview {
			if m.pv.selStart >= 0 {
				m.pv.selStart = -1
				return m, nil
			}
			if m.pv.search != "" {
				m.pv.setSearch("", m.diffRows())
				return m, nil
			}
		}
		if m.dsel >= 0 {
			m.dsel = -1
			return m, nil
		}
		if m.dsearch != "" {
			m.setDiffSearch("")
			return m, nil
		}
		if m.focusDiff && !m.hideSide {
			m.focusDiff = false
			return m, nil
		}
		if m.treeFocused() {
			m.ft.focused = false
			return m, nil
		}
		if len(m.marked()) > 0 {
			m.marks = nil
			return m, nil
		}
		if m.mode == modeLog {
			if strings.TrimSpace(m.logFilter.Value()) != "" {
				m.logFilter.SetValue("")
				m.logFiltering = false
				m.logFilter.Blur()
				m.buildRows()
				return m, m.requestDiff()
			}
			if m.cmp[m.rowRepo()] != nil {
				return m, m.closeComparison(m.rowRepo())
			}
			if g := m.gits[m.rowRepo()]; g != nil && g.path != "" {
				g.path, g.n = "", historyPage
				m.selKey = ""
				return m, m.requestGitInfo(m.rowRepo())
			}
		}
		return m.stepOut()
	case "backspace":
		return m.stepLeft()
	case "tab":
		if m.hideSide {
			m.flash = "sidebar hidden — press b to show"
			return m, nil
		}
		if m.listFocused() && m.hasFileTree() {
			m.focusTree()
			return m, nil
		}
		m.focusDiff = !m.focusDiff
		if !m.focusDiff {
			m.ft.focused = false
			m.dsel = -1
			m.pv.selStart = -1
		}
		return m, nil
	case "/":
		if m.mode == modeLog && !m.focusDiff {
			m.logFiltering = true
			m.logFilter.Focus()
			m.logFilter.CursorEnd()
			return m, nil
		}
		if m.changesPreview {
			m.openPreviewSearch()
		} else {
			m.openDiffSearch()
		}
		return m, nil
	}

	if m.changesPreview && m.focusDiff {
		if handled, cmd := m.updatePreviewKeys(k); handled {
			return m, cmd
		}
		return m, nil
	}

	if m.treeFocused() {
		if cmd, handled := m.updateFileTree(key); handled {
			return m, cmd
		}
	}

	switch key {
	case "left", "h":
		if m.focusDiff {
			m.dx = max(0, m.dx-8)
			return m, nil
		}
		return m.stepLeft()
	case "right", "l":
		if m.focusDiff {
			m.dx += 8
		} else if _, ok := m.currentRow(); ok {
			m.focusDiff = true
		}
	case "enter":
		if !m.focusDiff {
			if _, ok := m.currentRow(); ok {
				m.focusDiff = true
				return m, blame
			}
			return m, nil
		}
		if m.currentFile() != "" {
			return m, m.showInFiles()
		}
		return m, nil
	case "up", "k":
		if m.focusDiff {
			m.moveCursor(m.dcur - 1)
			return m, blame
		}
		return m, m.selectFile(-1)
	case "down", "j":
		if m.focusDiff {
			m.moveCursor(m.dcur + 1)
			return m, blame
		}
		return m, m.selectFile(1)
	case "ctrl+d", "pgdown":
		if !m.focusDiff {
			return m, m.selectFile(max(1, m.bodyHeight()/2))
		}
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll+half, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll + half)
		m.moveCursor(m.dcur + half)
	case "ctrl+u", "pgup":
		if !m.focusDiff {
			return m, m.selectFile(-max(1, m.bodyHeight()/2))
		}
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll-half, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll - half)
		m.moveCursor(m.dcur - half)
	case "J":
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll+half, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll + half)
		m.moveCursor(m.dcur + half)
	case "K":
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll-half, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll - half)
		m.moveCursor(m.dcur - half)
	case "home":
		if !m.focusDiff {
			m.ccur = 0
			m.fixFileCursor(1)
			return m, m.selectionChanged()
		}
		m.moveCursor(0)
	case "end", "G":
		if !m.focusDiff {
			m.ccur = max(0, len(m.rows)-1)
			m.fixFileCursor(-1)
			return m, m.selectionChanged()
		}
		m.moveCursor(m.diffLen())
	case "V":
		if m.focusDiff {
			if m.dsel >= 0 {
				m.dsel = -1
			} else {
				m.dsel = m.dcur
				m.flash = "visual select: j/k extend · y copy · Y ref · C snippet · esc clear"
			}
			return m, nil
		}
		return m, m.markRow() // V always selects, so it is not a key to rebind
	}
	return m, blame
}

func (m *model) cycleLayout() {
	m.layout = (m.layout + 1) % 3
	m.relayout()
	m.syncGlobalState()
	m.flash = "layout: " + layoutNames[m.layout]
}

// toggleStage stages or unstages the selected file.
func (m *model) toggleStage(stage bool) tea.Cmd {
	r, ok := m.currentRow()
	if !ok || !r.isFile() || stage == (r.sec == secStaged) {
		return nil
	}
	if stage {
		return m.stageRows([]fileRow{r})
	}
	return m.unstageRows([]fileRow{r})
}

// editHere opens the editor at the cursor's file and line, or the repo.
func (m *model) editHere() tea.Cmd {
	if p := m.cursorPath(); p != "" {
		ln := m.editLine()
		if m.changesPreview && m.pv.doc != nil {
			ln = m.pv.doc.LineAt(m.pv.cur)
		}
		return m.edit(m.rowRepo(), p, ln)
	}
	return m.edit(m.rowRepo(), "", 0)
}

func (m *model) toggleWholeFile() tea.Cmd {
	m.fullCtx = !m.fullCtx
	m.syncGlobalState()
	m.diffKey = ""
	if m.fullCtx {
		m.flash = "showing the whole file"
	} else {
		m.flash = "showing changes only"
	}
	return m.requestDiff()
}

func (m *model) toggleSidebar() tea.Cmd {
	m.hideSide = !m.hideSide
	m.syncGlobalState()
	m.focusDiff = m.hideSide
	if !m.focusDiff {
		m.dsel = -1
		m.pv.selStart = -1
	}
	m.relayout()
	if m.changesPreview && m.pv.absPath != "" {
		return m.requestPreview(m.pv.absPath, m.pv.relPath, true)
	}
	if m.env.Diff != "" {
		m.diffKey = ""
		return m.requestDiff() // filters render for a width
	}
	return nil
}

// mouse scrolls the pane under the pointer and selects clicked rows.
func (m *model) mouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.mode != modeChanges && m.mode != modeLog {
		return m, nil
	}
	inSide := e.X < m.sideWidth()
	inTree := inSide && m.fileTreeHeight() > 0 && e.Y-2 >= m.fileTreeTop()
	switch e.Button {
	case tea.MouseButtonWheelUp:
		if inTree {
			return m, m.wheelFileTree(-1)
		}
		if inSide {
			return m, m.selectFile(-1)
		}
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll-3, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll - 3)
		m.keepCursorInView()
	case tea.MouseButtonWheelDown:
		if inTree {
			return m, m.wheelFileTree(1)
		}
		if inSide {
			return m, m.selectFile(1)
		}
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll+3, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll + 3)
		m.keepCursorInView()
	case tea.MouseButtonLeft:
		if e.Action != tea.MouseActionPress || e.Y < 2 || e.Y >= 2+m.bodyHeight() {
			return m, nil
		}
		if !inSide {
			m.focusDiff = true
			if row := e.Y - 3; row >= 0 { // top bar, top rule, diff header
				if m.changesPreview {
					m.pv.moveCursor(m.previewCards().rowAt(m.pv.scroll, row, m.pv.len()), m.diffRows())
				} else {
					m.moveCursor(m.diffCards().rowAt(m.dscroll, row, m.diffLen()))
				}
			}
			return m, m.blameLater()
		}
		if inTree {
			return m, m.clickFileTree(e.Y - 2 - m.fileTreeTop())
		}
		m.focusDiff, m.ft.focused = false, false
		m.dsel = -1
		m.pv.selStart = -1
		sideOff := 2 // top bar + top rule
		if m.logSidebarHasFilter() {
			if e.Y == 3 { // filter input row
				m.logFiltering = true
				m.logFilter.Focus()
				return m, nil
			}
			m.logFiltering = false
			m.logFilter.Blur()
			if e.Y < 5 {
				return m, nil
			}
			sideOff = 4 // extra input + hairline rows inserted after header row 0
		}
		if i := m.coff + e.Y - sideOff; i >= 0 && i < len(m.rows) && m.rows[i].selectable() && i != m.ccur {
			m.ccur = i
			return m, m.selectionChanged()
		}
	}
	return m, nil
}

// ---- blame for the status line ----

type blameTick struct{ seq int }

type blameMsg struct {
	key  string
	text string
}

// blameKey identifies the file line under the cursor, or "" when blame does not apply.
func (m *model) blameKey() (key, repo, path string, line int, rev string) {
	switch m.mode {
	case modeFiles:
		if !m.fs.isGit || !m.fs.focusPreview {
			return
		}
		if m.filesDiff {
			if m.dv == nil || m.pv.relPath == "" {
				return
			}
			_, n := m.dv.TextAt(m.dcur)
			if n <= 0 {
				return
			}
			if m.dv.KindAt(m.dcur) == diffview.Del {
				rev = "HEAD"
			}
			return fmt.Sprintf("%s\x00%s\x00%d\x00%s", m.fs.root, m.pv.relPath, n, rev), m.fs.root, m.pv.relPath, n, rev
		}
		if m.pv.doc == nil || m.pv.doc.NumWidth == 0 || m.pv.relPath == "" {
			return
		}
		n := m.pv.doc.LineAt(m.pv.cur)
		if n <= 0 {
			return
		}
		return fmt.Sprintf("%s\x00%s\x00%d\x00", m.fs.root, m.pv.relPath, n), m.fs.root, m.pv.relPath, n, ""
	case modeSearch:
		if !m.sr.isGit || !m.sr.focusRight || m.pv.doc == nil || m.pv.doc.NumWidth == 0 || m.pv.relPath == "" {
			return
		}
		n := m.pv.doc.LineAt(m.pv.cur)
		if n <= 0 {
			return
		}
		return fmt.Sprintf("%s\x00%s\x00%d\x00", m.sr.root, m.pv.relPath, n), m.sr.root, m.pv.relPath, n, ""
	}
	r, ok := m.currentRow()
	if !ok || !r.isFile() || r.file.Untrack || !m.focusDiff {
		return
	}
	if m.changesPreview {
		if m.pv.doc == nil || m.pv.doc.NumWidth == 0 {
			return
		}
		n := m.pv.doc.LineAt(m.pv.cur)
		if n <= 0 {
			return
		}
		return fmt.Sprintf("%s\x00%s\x00%d\x00", r.repo, r.file.Path, n), r.repo, r.file.Path, n, ""
	}
	if m.dv == nil {
		return
	}
	_, n := m.dv.TextAt(m.dcur)
	if n <= 0 {
		return
	}
	path = r.file.Path
	if m.dv.KindAt(m.dcur) == diffview.Del {
		rev = "HEAD"
	}
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s", r.repo, path, n, rev), r.repo, path, n, rev
}

// blameLater asks for blame of the cursor line once the cursor rests.
func (m *model) blameLater() tea.Cmd {
	m.blameSeq++
	seq := m.blameSeq
	return tea.Tick(180*time.Millisecond, func(time.Time) tea.Msg { return blameTick{seq} })
}

func (m *model) blameNow() tea.Cmd {
	key, repo, path, line, rev := m.blameKey()
	if key == "" {
		return nil
	}
	if text, ok := m.blames[key]; ok {
		m.blameFor, m.blameText = key, text
		return nil
	}
	return func() tea.Msg {
		text, err := git.Blame(context.Background(), repo, path, line, rev)
		if err != nil {
			text = ""
		}
		return blameMsg{key, text}
	}
}

// updateLogFilter handles inline commit filtering in the Log sidebar.
func (m *model) updateLogFilter(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc":
		m.logFiltering = false
		m.logFilter.Blur()
		m.logFilter.SetValue("")
		m.buildRows()
		return m, m.requestDiff()
	case "enter":
		m.logFiltering = false
		m.logFilter.Blur()
		return m, m.requestDiff()
	case "ctrl+v":
		m.logFiltering = false
		m.logFilter.Blur()
		m.openViewSwitcher()
		return m, nil
	case "ctrl+k":
		m.logFiltering = false
		m.logFilter.Blur()
		m.openPalette()
		return m, nil
	case "up", "ctrl+p", "shift+tab":
		return m, m.selectFile(-1)
	case "down", "ctrl+n", "ctrl+j", "tab":
		return m, m.selectFile(1)
	}
	before := m.logFilter.Value()
	var cmd tea.Cmd
	m.logFilter, cmd = m.logFilter.Update(k)
	if m.logFilter.Value() != before {
		m.ccur, m.coff, m.selKey = 0, 0, ""
		m.buildRows()
		cmd = tea.Batch(cmd, m.requestDiff())
	}
	return m, cmd
}

// openCommitFilesPicker opens an outline picker listing all files in a multi-file diff (commit/stash/base).
func (m *model) openCommitFilesPicker() {
	if m.dv == nil {
		return
	}
	files := m.dv.FileRows()
	if len(files) == 0 {
		m.flash = "no file list for this diff"
		return
	}
	var cs []command
	curIdx := 0
	for i, f := range files {
		f := f
		if f.Row <= m.dcur {
			curIdx = i
		}
		stat := fmt.Sprintf("+%d −%d", f.Added, f.Removed)
		cs = append(cs, command{
			cat:  stat,
			name: f.Path,
			run: func(m *model) (tea.Model, tea.Cmd) {
				m.focusDiff = true
				m.scrollTo(f.Row)
				m.moveCursor(f.Row)
				return m, m.blameLater()
			},
		})
	}
	m.openPickerAt(fmt.Sprintf("Files in diff · %d", len(files)), cs, curIdx)
}

// jumpDiffFile steps between file headers inside a multi-file diff.
func (m *model) jumpDiffFile(dir int) tea.Cmd {
	if m.dv == nil {
		return nil
	}
	target := m.dv.NextFileRow(m.dcur, dir)
	if target < 0 {
		return nil
	}
	m.scrollTo(target)
	m.moveCursor(target)
	return m.blameLater()
}

// ---- view ----

// viewChangesFrame draws the changes or log screen.
func (m *model) viewChangesFrame() string {
	sw := m.sideWidth()
	rs := m.states[m.repo]
	switch {
	case len(m.repos) <= 1 && (rs == nil || !rs.loaded):
		return m.screen(m.topBar(), []string{sDim.Render("  loading…")}, nil, m.width)
	case len(m.repos) <= 1 && rs.st.Err != nil:
		return m.screen(m.topBar(), []string{sErr.Render("  " + rs.st.Err.Error())}, nil, m.width)
	}
	h := m.bodyHeight()
	return m.screen(m.topBar(), m.logSidebar(sw, h), m.underTitle(m.diffPane(m.diffWidth(), h-m.sp.gap)), sw)
}

func fileCode(r fileRow) byte {
	switch {
	case r.sec == secStaged:
		return r.file.X
	case r.file.Untrack:
		return '?'
	case r.sec == secConflict:
		return 'U'
	}
	return r.file.Y
}

// fileStat is how many lines changed in a file row's section.
func (m *model) fileStat(r fileRow) git.LineStat {
	rs := m.states[r.repo]
	if rs == nil {
		return git.LineStat{}
	}
	if r.sec == secStaged {
		return rs.stats.Staged[r.file.Path]
	}
	return rs.stats.Unstaged[r.file.Path]
}

// sectionStat adds up the files under a section heading.
func (m *model) sectionStat(h fileRow) git.LineStat {
	var sum git.LineStat
	if h.sec > secStaged || h.count < 2 {
		return sum
	}
	for _, r := range m.rows {
		if r.isFile() && r.repo == h.repo && r.sec == h.sec {
			s := m.fileStat(r)
			sum.Added, sum.Removed = sum.Added+s.Added, sum.Removed+s.Removed
		}
	}
	return sum
}

// cleanPane fills the diff side when there is nothing to review: the last
// commit, what is not pushed, and what to do next.
func (m *model) cleanPane(st git.Status, w int) []string {
	out := []string{fit(" "+sGreen.Render("✓")+sText.Bold(true).Render(" Working tree clean"), w)}
	if m.sp.gap == 0 {
		out = append(out, "")
	}
	add := func(s string) { out = append(out, fit(" "+s, w)) }
	if g := m.gits[m.repo]; g != nil && len(g.commits) > 0 {
		c := g.commits[0]
		add(sSection.Render("LAST COMMIT"))
		add("  " + c.Subject)
		add("  " + sDim.Render(c.Hash+"  "+c.Author+"  "+c.When))
		if st.Ahead > 0 {
			add("")
			add(sSection.Render("NOT PUSHED") + sDimmer.Render(fmt.Sprintf("  %d", st.Ahead)))
			shown := 0
			for _, c := range g.commits {
				if g.unpushed[c.Hash] && shown < 6 {
					shown++
					add("  " + sGreen.Render("↑ ") + c.Subject)
				}
			}
		}
		add("")
	}
	add(sSection.Render("NEXT"))
	next := hints{}
	if st.Ahead > 0 {
		next = append(next, [2]string{"P", fmt.Sprintf("push %d commit%s", st.Ahead, plural(st.Ahead))})
	}
	if st.Behind > 0 {
		next = append(next, [2]string{"U", fmt.Sprintf("pull %d commit%s", st.Behind, plural(st.Behind))})
	} else {
		next = append(next, [2]string{"f", "fetch"})
	}
	next = append(next, [2]string{"B", "switch branch"}, [2]string{"W", "worktrees"})
	for i, v := range m.barViews {
		if v.ID != m.activeView.ID {
			next = append(next, [2]string{fmt.Sprint(i + 1), strings.ToLower(v.Name)})
		}
	}
	for _, k := range next {
		add("  " + renderHint(k))
	}
	return out
}

// fileList draws the sidebar.
func (m *model) fileList(w, h int) []string {
	if w == 0 {
		return nil
	}
	out := make([]string, 0, h)
	if len(m.rows) == 0 {
		if m.mode == modeChanges {
			if rs := m.states[m.repo]; rs != nil && rs.loaded {
				return append(out, fit("  "+sGreen.Render("✓")+sText.Render(" Nothing to review"), w))
			}
		}
		return append(out, fit("  "+sDim.Render("loading…"), w))
	}
	sideFocused := m.listFocused()
	hdrStyle := sideHeaderStyle(sideFocused)
	hasFilter := m.logSidebarHasFilter()
	hasBar := len(m.rows) > m.changesSidebarHeight() && w > 12
	cw := w
	if hasBar {
		cw = w - 2
	}
	visIdx := 0
	visH := m.changesSidebarHeight()
	for i := m.coff; i < len(m.rows) && len(out) < h; i++ {
		r := m.rows[i]
		if r.spacer {
			rowStr := fit("", cw)
			if hasBar {
				rowStr += " " + scrollThumbCell(visIdx, visH, m.coff, len(m.rows))
			}
			out = append(out, rowStr)
			visIdx++
			continue
		}
		if r.header {
			if r.sec < 0 {
				label := "  " + filepath.Base(r.repo)
				if rs := m.states[r.repo]; rs != nil && rs.loaded {
					label += "  " + sCyan.Render(rs.st.Branch)
				}
				rowStr := fit(paneTitleStyle(sideFocused).Render(label), cw)
				if hasBar {
					rowStr += " " + scrollThumbCell(visIdx, visH, m.coff, len(m.rows))
				}
				out = append(out, rowStr)
				visIdx++
				continue
			}
			label := fmt.Sprintf("  %s", secNames[r.sec])
			count := fmt.Sprintf("  %d", r.count)
			if cmp := m.cmp[r.repo]; r.sec == secHistory && cmp != nil {
				if strings.TrimSpace(m.logFilter.Value()) == "" && len(cmp.commits) >= cmp.n {
					count += "+"
				}
				label = ansi.Truncate("  COMPARE  "+cmp.title(), max(10, cw-lipgloss.Width(count)), "…")
			} else if r.sec == secHistory {
				if g := m.gits[r.repo]; g != nil {
					if g.path != "" {
						label += "  " + filepath.Base(g.path)
					}
					if strings.TrimSpace(m.logFilter.Value()) == "" && len(g.commits) >= g.n {
						count = fmt.Sprintf("  %d+", r.count)
					}
				}
			}
			head := hdrStyle.Render(label) + sDim.Render(count)
			rowStr := fit(head, cw)
			if st := renderSegs(statText(m.sectionStat(r))); st != "" {
				rowStr = joinEnds(head, st, cw)
			}
			if hasBar {
				rowStr += " " + scrollThumbCell(visIdx, visH, m.coff, len(m.rows))
			}
			out = append(out, rowStr)
			visIdx++
			if hasFilter && i == 0 && len(out) < h {
				out = append(out, fit("  "+m.logFilter.View(), w))
				if len(out) < h {
					out = append(out, fit("  "+sDivider.Render(strings.Repeat("─", max(0, w-3))), w))
				}
			}
			continue
		}
		sel := i == m.ccur
		cursor := rowCursor(sel, sideFocused)
		if m.isMarked(r) {
			cursor = seg{"● ", sAccent}
		}
		var segs []seg
		switch {
		case r.isFile():
			code := fileCode(r)
			name, dir := filepath.Base(r.file.Path), filepath.Dir(r.file.Path)
			if dir == "." {
				dir = ""
			}
			done := m.fileReviewed(r.repo, r.file.Path)
			nameSeg := seg{name, plain}
			if done {
				nameSeg.style = sDim
			}
			right := statText(m.fileStat(r))
			if done {
				right = append(right, seg{" ✓", sGreen})
			}
			if len(right) > 0 {
				right = append([]seg{{" ", plain}}, right...)
			}
			left := []seg{nameSeg}
			room := cw - 5 - segsWidth(right)
			if d := room - lipgloss.Width(name) - 1; dir != "" && d > 3 {
				left = append(left, seg{" " + tail(dir, d), sDimmer})
			}
			segs = []seg{cursor, {string(code) + " ", statusStyle(code)}}
			segs = append(segs, padSegs(left, max(1, room))...)
			segs = append(append(segs, right...), seg{" ", plain})
		case r.since:
			segs = []seg{cursor, {"◷ ", sCyan}, {"since your last look", plain}, {fmt.Sprintf("  %d file%s", r.count, plural(r.count)), sDim}}
		case r.sec == secStash:
			when := shortWhen(r.stash.When)
			segs = []seg{cursor, {"≡ ", sDim}, {fit(r.stash.Message, max(4, cw-6-lipgloss.Width(when))), plain}, {" " + when, sDim}}
		case r.cmp != nil:
			segs = []seg{cursor, {"⎇ ", sCyan}, {"all changes", plain}}
		case r.base:
			segs = []seg{cursor, {"⎇ ", sCyan}, {"compare with base", plain}}
		case r.more:
			segs = []seg{cursor, {"… load more", sDim}}
		default:
			when := shortWhen(r.commit.When)
			mark := "  "
			if r.ahead {
				mark = " ↑"
			}
			hash := r.commit.Hash
			if len(hash) > 7 {
				hash = hash[:7]
			}
			room := max(4, cw-2-8-lipgloss.Width(when)-1-2)
			segs = []seg{cursor, {fit(hash, 7) + " ", sDimmer}, {fit(r.commit.Subject, room) + " ", plain}, {when, sDim}, {mark, sGreen}}
		}
		rowStr := styledLine(cw, rowHL(sel, sideFocused), segs...)
		if hasBar {
			rowStr += " " + scrollThumbCell(visIdx, visH, m.coff, len(m.rows))
		}
		out = append(out, rowStr)
		visIdx++
	}
	if hasFilter && len(m.rows) == 1 && len(out) < h {
		out = append(out, fit("  "+sDim.Render("no matching commits"), w))
	}
	return out
}

// diffPane draws the left/right-split diff header and rows (or rich preview when toggled via p).
func (m *model) diffPane(w, h int) []string {
	r, ok := m.currentRow()
	if !ok {
		if m.mode == modeChanges {
			if rs := m.states[m.repo]; rs != nil && rs.loaded {
				return m.cleanPane(rs.st, w)
			}
		}
		return []string{sDim.Render(" nothing selected")}
	}
	if m.changesPreview && r.isFile() {
		return m.renderPreviewPane(w, h, m.focusDiff, true)
	}
	title := paneTitleStyle(m.focusDiff)
	var left string
	var rightParts []string
	switch {
	case r.isFile():
		left = " " + title.Render(r.file.Path)
		if r.file.Orig != "" && r.sec == secStaged {
			left = " " + sDim.Render(r.file.Orig+" → ") + title.Render(r.file.Path)
		}
		stLabel := map[section]string{secStaged: "staged", secChanges: "unstaged", secConflict: "conflict"}[r.sec]
		stStyle := sYellow
		switch {
		case r.file.Untrack:
			stLabel, stStyle = "untracked", sDim
		case r.sec == secStaged:
			stStyle = sGreen
		case r.sec == secConflict:
			stStyle = sRed
		}
		left += "  " + stStyle.Render(stLabel)
		if m.focusDiff {
			if _, n := m.cursorText(); n > 0 {
				rightParts = append(rightParts, sDim.Render(fmt.Sprintf("Ln %d", n)))
			}
		}
		switch {
		case m.dv != nil && m.dd != nil && m.dv.Mode() == diffview.File:
			if _, removed := m.dd.Whole(); removed {
				rightParts = append(rightParts, sRed.Render(fmt.Sprintf("deleted file · %d lines", m.dd.Removed)))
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
	case r.sec == secStash:
		left = " " + title.Render(fmt.Sprintf("stash@{%d}", r.stash.Index))
		if r.stash.Message != "" {
			left += "  " + sDim.Render(r.stash.Message)
		}
		if r.stash.When != "" {
			rightParts = append(rightParts, sDim.Render(shortWhen(r.stash.When)))
		}
	case r.since:
		left = " " + title.Render("Since your last look") + sDim.Render("  "+m.seenWhen(r.repo))
	case r.cmp != nil:
		left = " " + title.Render(r.cmp.title()) + "  " + sDim.Render(r.cmp.kind())
	case r.base:
		left = " " + title.Render("Branch vs base")
	case r.more:
		left = " " + sDim.Render("loading older commits…")
	default:
		left = " " + sOrange.Render(r.commit.Hash) + "  " + title.Render(r.commit.Subject)
		if r.ahead {
			left += "  " + sGreen.Render("↑ unpushed")
		}
	}
	if m.dfiles != nil && !r.isFile() {
		add, del := 0, 0
		for _, f := range m.dfiles {
			add, del = add+f.Diff.Added, del+f.Diff.Removed
		}
		rightParts = append(rightParts, sDim.Render(fmt.Sprintf("%d file%s  ", len(m.dfiles), plural(len(m.dfiles))))+sGreen.Render(fmt.Sprintf("+%d", add))+" "+sRed.Render(fmt.Sprintf("−%d", del)))
	}
	if lo, hi, ok := m.diffSelRange(); ok {
		left += "  " + sYellow.Render(fmt.Sprintf("[VISUAL %dL]", hi-lo+1))
	}
	if m.dsearch != "" {
		left += "  " + sYellow.Render(fmt.Sprintf("/%s (%d)", m.dsearch, len(m.dhits)))
	}
	if m.dx > 0 {
		left += sDimmer.Render(fmt.Sprintf("  →%d", m.dx))
	}
	right := strings.Join(rightParts, sDimmer.Render(" · "))
	out := []string{joinEnds(left, right, w)}
	return m.drawDiff(out, w, h, m.focusDiff)
}
