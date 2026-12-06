package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2/lexers"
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

// sideWidth is the sidebar's width (0 when hidden).
func (m *model) sideWidth() int {
	if m.hideSide {
		return 0
	}
	return max(24, min(36, m.width*22/100))
}

// diffWidth is the width of the diff pane.
func (m *model) diffWidth() int {
	if sw := m.sideWidth(); sw > 0 {
		return max(10, m.width-sw-3)
	}
	return max(10, m.width)
}

// diffRows is how many diff rows fit under the diff pane's header line.
func (m *model) diffRows() int { return max(1, m.bodyHeight()-1) }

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
	m.dscroll = max(0, min(n, m.diffLen()-m.diffRows()))
}

// moveCursor puts the diff cursor on row n and scrolls it into view.
func (m *model) moveCursor(n int) {
	m.dcur = max(0, min(n, m.diffLen()-1))
	if m.dcur < m.dscroll {
		m.scrollTo(m.dcur)
	}
	if h := m.diffRows(); m.dcur >= m.dscroll+h {
		m.scrollTo(m.dcur - h + 1)
	}
}

// keepCursorInView moves the cursor after the view scrolled under it.
func (m *model) keepCursorInView() {
	m.dcur = max(m.dscroll, min(m.dcur, m.dscroll+m.diffRows()-1, m.diffLen()-1))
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
	lo, hi, active := m.diffSelRange()
	m.dsel = -1
	if !withRef {
		if !active {
			text, _ := m.cursorText()
			return m.copy(text)
		}
		var out []string
		for i := lo; i <= hi; i++ {
			if m.dv != nil {
				t, _ := m.dv.TextAt(i)
				out = append(out, t)
			} else if i < len(m.diff) {
				out = append(out, ansi.Strip(m.diff[i]))
			}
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
	startLine, endLine := 0, 0
	var body []string
	for i := lo; i <= hi; i++ {
		if m.dv != nil {
			t, n := m.dv.TextAt(i)
			body = append(body, t)
			if n > 0 {
				if startLine == 0 {
					startLine = n
				}
				endLine = n
			}
		} else if i < len(m.diff) {
			body = append(body, ansi.Strip(m.diff[i]))
		}
	}
	loc := ref
	switch {
	case startLine > 0 && endLine > startLine:
		loc = fmt.Sprintf("%s:%d-%d", ref, startLine, endLine)
	case startLine > 0:
		loc = fmt.Sprintf("%s:%d", ref, startLine)
	}
	lang := strings.TrimPrefix(strings.ToLower(filepath.Ext(ref)), ".")
	if lx := lexers.Match(filepath.Base(ref)); lx != nil && len(lx.Config().Aliases) > 0 {
		lang = lx.Config().Aliases[0]
	}
	text := strings.Join(body, "\n")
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
	m.jumpHunk(dir)
	return m.blameLater()
}

func (m *model) setDiff(r diffMsg) {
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
	m.relayout()
	m.moveCursor(m.dcur)
}

func (m *model) leaveChanges() (tea.Model, tea.Cmd) {
	return m.leaveRepoView()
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
		if m.env.KeepOpen {
			return m.leaveChanges()
		}
		return m.quit()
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
		return m.leaveChanges()
	case "backspace":
		return m.leaveChanges()
	case "tab":
		m.focusDiff = !m.focusDiff
		return m, nil
	case "/":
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
		if key == "left" || key == "h" {
			if !m.hideSide {
				m.focusDiff = false
			}
			return m, nil
		}
		return m, nil
	}

	switch key {
	case "left", "h":
		if m.focusDiff {
			if m.dx > 0 {
				m.dx = max(0, m.dx-8)
				return m, nil
			}
			if !m.hideSide {
				m.focusDiff = false
				return m, nil
			}
			return m, nil
		}
		return m.leaveChanges()
	case "right", "l":
		if m.focusDiff {
			m.dx += 8
		} else {
			m.focusDiff = true
		}
	case "enter":
		return m.choose(m.rowRepo())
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
	case "J", "ctrl+d", "pgdown":
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll+half, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll + half)
		m.moveCursor(m.dcur + half)
	case "K", "ctrl+u", "pgup":
		if m.changesPreview {
			m.pv.scrollTo(m.pv.scroll-half, m.diffRows())
			m.pv.keepCursorInView(m.diffRows())
			return m, nil
		}
		m.scrollTo(m.dscroll - half)
		m.moveCursor(m.dcur - half)
	case "home":
		m.moveCursor(0)
	case "end", "G":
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
	dir, f := r.repo, r.file
	if stage {
		return m.op(dir, "staged "+filepath.Base(f.Path), func(ctx context.Context) error { return git.Stage(ctx, dir, f.Path) })
	}
	return m.op(dir, "unstaged "+filepath.Base(f.Path), func(ctx context.Context) error { return git.Unstage(ctx, dir, f) })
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
	if m.hideSide {
		m.focusDiff = true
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
	if m.mode != modeChanges {
		return m, nil
	}
	inSide := e.X < m.sideWidth()
	switch e.Button {
	case tea.MouseButtonWheelUp:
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
		if e.Action != tea.MouseActionPress {
			return m, nil
		}
		if !inSide {
			m.focusDiff = true
			if row := e.Y - 2; row >= 0 { // top bar, diff header
				if m.changesPreview {
					m.pv.moveCursor(m.pv.scroll+row, m.diffRows())
				} else {
					m.moveCursor(m.dscroll + row)
				}
			}
			return m, m.blameLater()
		}
		m.focusDiff = false
		if i := m.coff + e.Y - 1; i >= 0 && i < len(m.rows) && !m.rows[i].header && i != m.ccur {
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
	if m.mode == modeFiles {
		if !m.fs.isGit || !m.fs.focusPreview || m.pv.doc == nil || m.pv.doc.NumWidth == 0 || m.pv.relPath == "" {
			return
		}
		n := m.pv.doc.LineAt(m.pv.cur)
		if n <= 0 {
			return
		}
		return fmt.Sprintf("%s\x00%s\x00%d\x00", m.fs.root, m.pv.relPath, n), m.fs.root, m.pv.relPath, n, ""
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

// ---- view ----

// viewChangesFrame draws the whole changes screen.
func (m *model) viewChangesFrame() string {
	h := m.bodyHeight()
	body := m.viewChangesBody(h)
	for len(body) < h {
		body = append(body, "")
	}
	bottom := [2]string{m.statusLine(), m.footer()}
	if m.prompt.active {
		bottom = m.promptLines()
	}
	return strings.Join(append(append([]string{m.topBar()}, body[:h]...), bottom[0], bottom[1]), "\n")
}

// topBar: where you are and active tab on the left, branch and sync state on the right.
func (m *model) topBar() string {
	var name, repo string
	isGit := true
	if m.mode == modeFiles {
		name = filepath.Base(m.fs.root)
		isGit = m.fs.isGit
		if isGit {
			repo = m.fs.root
		}
	} else {
		name = filepath.Base(m.repo)
		if len(m.repos) > 1 {
			name = m.multiRoot + " › all changes"
		}
		repo = m.rowRepo()
	}
	left := sTitle.Render(" hop") + sDim.Render(" › ") + sAccent.Render(name)
	if len(m.repos) <= 1 {
		if isGit {
			chgLabel := "1 Changes"
			if rs := m.states[repo]; rs != nil && rs.loaded && len(rs.st.Files) > 0 {
				chgLabel += fmt.Sprintf(" ●%d", len(rs.st.Files))
			}
			if m.mode == modeChanges {
				left += "   " + sSel.Render(" "+chgLabel+" ") + "  " + sDim.Render("2 Files")
			} else {
				left += "   " + sDim.Render(chgLabel) + "  " + sSel.Render(" 2 Files ")
			}
		} else {
			left += "   " + sSel.Render(" Files ")
		}
	}
	right := ""
	if rs := m.states[repo]; isGit && rs != nil && rs.loaded && rs.st.Err == nil {
		st := rs.st
		if len(m.repos) > 1 {
			right = sAccent.Render(filepath.Base(repo)) + "  "
		}
		right += sCyan.Render(st.Branch)
		if st.Upstream != "" {
			right += sDim.Render(" → " + st.Upstream)
		}
		if st.Ahead > 0 {
			right += sGreen.Render(fmt.Sprintf("  ↑%d", st.Ahead))
		}
		if st.Behind > 0 {
			right += sRed.Render(fmt.Sprintf("  ↓%d", st.Behind))
		}
		if g := m.gits[repo]; g != nil && g.loaded {
			if g.fetched.IsZero() {
				right += sDimmer.Render("   never fetched")
			} else {
				right += sDimmer.Render("   fetched " + git.Ago(g.fetched))
			}
		}
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 2 {
		return fit(left, m.width)
	}
	return left + strings.Repeat(" ", gap) + right + " "
}

func (m *model) viewChangesBody(h int) []string {
	rs := m.states[m.repo]
	switch {
	case len(m.repos) <= 1 && (rs == nil || !rs.loaded):
		return []string{sDim.Render("  loading…")}
	case len(m.repos) <= 1 && rs.st.Err != nil:
		return []string{sErr.Render("  " + rs.st.Err.Error())}
	}
	sw, dw := m.sideWidth(), m.diffWidth()
	left := m.fileList(sw, h)
	right := m.diffPane(dw, h)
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

// fileList draws the sidebar.
func (m *model) fileList(w, h int) []string {
	if w == 0 {
		return nil
	}
	out := make([]string, 0, h)
	if len(m.rows) == 0 {
		return append(out, fit(sDim.Render(" loading…"), w))
	}
	for i := m.coff; i < len(m.rows) && len(out) < h; i++ {
		r := m.rows[i]
		if r.header {
			if r.sec < 0 {
				label := " " + filepath.Base(r.repo)
				if rs := m.states[r.repo]; rs != nil && rs.loaded {
					label += "  " + sCyan.Render(rs.st.Branch)
				}
				out = append(out, fit(sTitle.Render(label), w))
				continue
			}
			label := fmt.Sprintf(" %s  %d", secNames[r.sec], r.count)
			if r.sec == secHistory {
				label = " " + secNames[r.sec]
				if g := m.gits[r.repo]; g != nil && g.path != "" {
					label += "  " + filepath.Base(g.path)
				}
			}
			out = append(out, fit(sSection.Render(label), w))
			continue
		}
		sel := i == m.ccur
		cursor := seg{"  ", plain}
		if sel {
			if m.focusDiff {
				cursor = seg{"▌ ", sDim}
			} else {
				cursor = seg{"▌ ", sAccent}
			}
		}
		var segs []seg
		switch {
		case r.isFile():
			code := fileCode(r)
			name, dir := filepath.Base(r.file.Path), filepath.Dir(r.file.Path)
			if dir == "." {
				dir = ""
			}
			segs = []seg{cursor, {string(code) + " ", statusStyle(code)}, {name, plain}}
			if room := w - 4 - lipgloss.Width(name) - 1; dir != "" && room > 3 {
				segs = append(segs, seg{" " + tail(dir, room), sDimmer})
			}
		case r.sec == secStash:
			when := shortWhen(r.stash.When)
			segs = []seg{cursor, {"≡ ", sAccent}, {fit(r.stash.Message, max(4, w-6-len(when))), plain}, {" " + when, sDim}}
		case r.base:
			segs = []seg{cursor, {"⎇ ", sCyan}, {"compare with base", sDim}}
		case r.more:
			segs = []seg{cursor, {"… load more", sDim}}
		default:
			when := shortWhen(r.commit.When)
			mark := "  "
			if r.ahead {
				mark = " ↑"
			}
			room := max(4, w-2-8-lipgloss.Width(when)-1-2)
			segs = []seg{cursor, {fit(r.commit.Hash, 8), sOrange}, {fit(r.commit.Subject, room) + " ", plain}, {when, sDim}, {mark, sGreen}}
		}
		out = append(out, line(w, sel && !m.focusDiff, segs...))
	}
	return out
}

// diffPane draws the diff header and rows (or rich preview when toggled via p).
func (m *model) diffPane(w, h int) []string {
	r, ok := m.currentRow()
	if !ok {
		return []string{sDim.Render(" nothing selected")}
	}
	if m.changesPreview && r.isFile() {
		return m.renderPreviewPane(w, h, m.focusDiff, true)
	}
	title := sTitle
	if !m.focusDiff {
		title = lipgloss.NewStyle().Foreground(cDim).Bold(true)
	}
	var hdr string
	switch {
	case r.isFile():
		hdr = " " + title.Render(r.file.Path)
		if r.file.Orig != "" && r.sec == secStaged {
			hdr = " " + sDim.Render(r.file.Orig+" → ") + title.Render(r.file.Path)
		}
		switch {
		case m.dv != nil && m.dd != nil && m.dv.Mode() == diffview.File:
			if _, removed := m.dd.Whole(); removed {
				hdr += "  " + sRed.Render(fmt.Sprintf("deleted file · %d lines", m.dd.Removed))
			} else {
				hdr += "  " + sGreen.Render(fmt.Sprintf("new file · %d lines", m.dd.Added))
			}
		case m.dd != nil && m.dv != nil:
			hdr += "  " + sGreen.Render(fmt.Sprintf("+%d", m.dd.Added)) + " " + sRed.Render(fmt.Sprintf("−%d", m.dd.Removed))
			if n := len(m.dv.Hunks()); n > 0 {
				hdr += sDim.Render(fmt.Sprintf("  hunk %d/%d", m.dv.HunkAt(m.dcur)+1, n))
			}
		}
	case r.sec == secStash:
		hdr = " " + title.Render(fmt.Sprintf("stash@{%d}", r.stash.Index))
	case r.base:
		hdr = " " + title.Render("branch vs base")
	case r.more:
		hdr = " " + sDim.Render("loading older commits…")
	default:
		hdr = " " + title.Render(r.commit.Hash) + " " + sDim.Render(r.commit.Subject)
	}
	if m.dfiles != nil && !r.isFile() {
		add, del := 0, 0
		for _, f := range m.dfiles {
			add, del = add+f.Diff.Added, del+f.Diff.Removed
		}
		hdr += "  " + sDim.Render(fmt.Sprintf("%d files ", len(m.dfiles))) + sGreen.Render(fmt.Sprintf("+%d", add)) + " " + sRed.Render(fmt.Sprintf("−%d", del))
	}
	if lo, hi, ok := m.diffSelRange(); ok {
		hdr += "  " + sYellow.Render(fmt.Sprintf("[VISUAL %d lines]", hi-lo+1))
	}
	if m.dsearch != "" {
		hdr += "  " + sYellow.Render(fmt.Sprintf("/%s (%d)", m.dsearch, len(m.dhits)))
	}
	if m.dx > 0 {
		hdr += sDimmer.Render(fmt.Sprintf("  →%d", m.dx))
	}
	out := []string{fit(hdr, w)}
	for i := 0; i < h-1; i++ {
		j := m.dscroll + i
		switch {
		case m.dv != nil:
			if j >= m.dv.Len() {
				return out
			}
			m.dv.Cursor = -1
			m.dv.SelStart, m.dv.SelEnd = -1, -1
			if m.focusDiff {
				m.dv.Cursor = m.dcur
				if lo, hi, ok := m.diffSelRange(); ok {
					m.dv.SelStart, m.dv.SelEnd = lo, hi
				}
			}
			out = append(out, m.dv.Render(j, w, m.dx))
		case j < len(m.diff):
			if m.focusDiff && j == m.dcur {
				out = append(out, sAccent.Render("▌")+ansi.Cut(m.diff[j], m.dx+1, m.dx+w)+"\x1b[0m")
				continue
			}
			out = append(out, ansi.Cut(m.diff[j], m.dx, m.dx+w)+"\x1b[0m")
		default:
			return out
		}
	}
	return out
}

// statusLine describes what is under the cursor; action results replace its
// right side for a moment.
func (m *model) statusLine() string {
	var left, right string
	r, ok := m.currentRow()
	switch {
	case !ok:
	case r.isFile():
		if m.changesPreview {
			left = m.previewStatusLeft(m.focusDiff)
			if k, _, _, _, _ := m.blameKey(); k != "" && k == m.blameFor && m.blameText != "" {
				right = sDim.Render("last changed by ") + m.blameText
			}
			break
		}
		path := m.cursorPath()
		_, n := m.cursorText()
		left = sAccent.Render(filepath.Base(path))
		if m.focusDiff && n > 0 {
			left += sDim.Render(fmt.Sprintf(":%d", n))
		}
		if lx := lexers.Match(filepath.Base(path)); lx != nil {
			left += sDim.Render("  " + lx.Config().Name)
		}
		state := map[section]string{secStaged: "staged", secChanges: "unstaged", secConflict: "conflict"}[r.sec]
		if r.file.Untrack {
			state = "untracked"
		}
		left += sDim.Render(" · " + state)
		if k, _, _, _, _ := m.blameKey(); k != "" && k == m.blameFor && m.blameText != "" {
			right = sDim.Render("last changed by ") + m.blameText
		}
	case r.sec == secStash:
		left = sAccent.Render(fmt.Sprintf("stash@{%d}", r.stash.Index)) + "  " + r.stash.Message + sDim.Render(" · "+r.stash.When)
	case r.base:
		left = sDim.Render("everything this branch changed since it left its base")
	case r.more:
		left = sDim.Render("loading older commits…")
	default:
		c := r.commit
		left = sOrange.Render(c.Hash) + "  " + c.Subject
		right = sDim.Render(c.Author + " · " + c.When)
		if m.dfiles != nil {
			right += sDim.Render(fmt.Sprintf(" · %d files", len(m.dfiles)))
		}
		if r.ahead {
			right += sGreen.Render(" · not pushed")
		}
	}
	if m.flash != "" {
		right = sYellow.Render(m.flash)
	}
	if jl := m.jobLine(); jl != "" {
		right = jl
	}
	left = " " + left
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 2 {
		return fit(left, m.width)
	}
	return left + strings.Repeat(" ", gap) + right + " "
}
