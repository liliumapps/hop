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

func (m *model) copyLine(withRef bool) tea.Cmd {
	text, n := m.cursorText()
	if !withRef {
		return m.copy(text)
	}
	ref := m.cursorPath()
	if ref == "" {
		return nil
	}
	if n > 0 {
		ref = fmt.Sprintf("%s:%d", ref, n)
	}
	return m.copy(ref)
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
	m.repo, m.repos, m.focusDiff = "", nil, false
	m.rebuild()
	if m.env.Full {
		return m, tea.Batch(m.badgeCmds(), m.previewCmd())
	}
	return m, tea.Batch(tea.ExitAltScreen, tea.DisableMouse, m.badgeCmds())
}

// refreshRepo reloads status and history after a change to repo.
func (m *model) refreshRepo(repo string) tea.Cmd {
	m.diffKey = ""
	return tea.Batch(m.requestStatus(repo, true), m.requestGitInfo(repo))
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
		if m.focusDiff {
			m.focusDiff = false
			return m, nil
		}
		return m.leaveChanges()
	case "backspace":
		return m.leaveChanges()
	case "left", "h":
		if m.focusDiff {
			m.dx = max(0, m.dx-8)
			return m, nil
		}
		return m.leaveChanges()
	case "right", "l":
		if m.focusDiff {
			m.dx += 8
		} else {
			m.focusDiff = true
		}
	case "tab":
		m.focusDiff = !m.focusDiff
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
	case "[":
		return m, m.selectFile(-1)
	case "]":
		return m, m.selectFile(1)
	case "{":
		return m, m.jumpSection(-1)
	case "}":
		return m, m.jumpSection(1)
	case "J", "ctrl+d", "pgdown":
		m.scrollTo(m.dscroll + half)
		m.moveCursor(m.dcur + half)
	case "K", "ctrl+u", "pgup":
		m.scrollTo(m.dscroll - half)
		m.moveCursor(m.dcur - half)
	case "home":
		m.moveCursor(0)
	case "end":
		m.moveCursor(m.diffLen())
	case "n":
		m.jumpHunk(1)
	case "N", "p":
		m.jumpHunk(-1)
	case "y":
		return m, m.copyLine(false)
	case "Y":
		return m, m.copyLine(true)
	case "v":
		m.layout = (m.layout + 1) % 3
		m.relayout()
		m.flash = "layout: " + layoutNames[m.layout]
	case "c":
		return m, m.toggleWholeFile()
	case "b":
		return m, m.toggleSidebar()
	case " ", "s", "u":
		r, ok := m.currentRow()
		if !ok || !r.isFile() {
			return m, nil
		}
		dir, f := r.repo, r.file
		wantStage := key == "s" || (key == " " && r.sec != secStaged)
		switch {
		case wantStage && r.sec != secStaged:
			return m, m.op(dir, "staged "+filepath.Base(f.Path), func(ctx context.Context) error { return git.Stage(ctx, dir, f.Path) })
		case !wantStage && r.sec == secStaged:
			return m, m.op(dir, "unstaged "+filepath.Base(f.Path), func(ctx context.Context) error { return git.Unstage(ctx, dir, f) })
		}
	case "e":
		if p := m.cursorPath(); p != "" {
			return m, m.edit(m.rowRepo(), p, m.editLine())
		}
		return m, m.edit(m.rowRepo(), "", 0)
	case "o":
		return m, m.open(m.rowRepo())
	case "g":
		return m, m.handoff(m.rowRepo())
	case "f":
		return m, m.fetch(m.rowRepo())
	case "r":
		return m, m.refreshRepo(m.rowRepo())
	}
	return m, blame
}

func (m *model) toggleWholeFile() tea.Cmd {
	m.fullCtx = !m.fullCtx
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
	if m.hideSide {
		m.focusDiff = true
	}
	m.relayout()
	if m.env.Diff != "" {
		m.diffKey = ""
		return m.requestDiff() // filters render for a width
	}
	return nil
}

// mouse scrolls the pane under the pointer and selects clicked rows.
func (m *model) mouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	if m.repo == "" {
		return m, nil
	}
	inSide := e.X < m.sideWidth()
	switch e.Button {
	case tea.MouseButtonWheelUp:
		if inSide {
			return m, m.selectFile(-1)
		}
		m.scrollTo(m.dscroll - 3)
		m.keepCursorInView()
	case tea.MouseButtonWheelDown:
		if inSide {
			return m, m.selectFile(1)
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
				m.moveCursor(m.dscroll + row)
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
	r, ok := m.currentRow()
	if !ok || !r.isFile() || r.file.Untrack || m.dv == nil || !m.focusDiff {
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

// topBar: where you are on the left, the branch and its sync state on the right.
func (m *model) topBar() string {
	name := filepath.Base(m.repo)
	if len(m.repos) > 1 {
		name = m.multiRoot + " › all changes"
	}
	left := sTitle.Render(" hop") + sDim.Render(" › ") + sAccent.Render(name)
	right := ""
	repo := m.rowRepo()
	if rs := m.states[repo]; rs != nil && rs.loaded && rs.st.Err == nil {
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

// diffPane draws the diff header and rows.
func (m *model) diffPane(w, h int) []string {
	r, ok := m.currentRow()
	if !ok {
		return []string{sDim.Render(" nothing selected")}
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
			if m.focusDiff {
				m.dv.Cursor = m.dcur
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
