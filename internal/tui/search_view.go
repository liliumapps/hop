package tui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/views"
)

// searchState powers the persistent split-pane Search view (built-in "search"
// and custom kind="grep" views like TODOs).
type searchState struct {
	root       string
	isGit      bool
	viewID     string
	regex      bool
	include    []string
	input      textinput.Model
	editing    bool // typing in query box vs navigating results
	matches    []git.GrepMatch
	loading    bool
	err        error
	seq        int
	cur        int
	off        int
	focusRight bool
}

type (
	searchTickMsg struct {
		seq   int
		root  string
		query string
	}
	searchResMsg struct {
		seq     int
		root    string
		matches []git.GrepMatch
		err     error
	}
)

func newSearchState() searchState {
	ti := textinput.New()
	ti.Prompt = "› "
	ti.PromptStyle = sAccent
	ti.Placeholder = "search across files…"
	return searchState{input: ti}
}

func (m *model) setSearchEditing(on bool) {
	m.sr.editing = on
	if on {
		m.sr.focusRight = false
		m.sr.input.PromptStyle = sAccent
		m.sr.input.Placeholder = "search across files…"
		m.sr.input.Focus()
	} else {
		m.sr.input.PromptStyle = sDim
		m.sr.input.Placeholder = "/ to search"
		m.sr.input.Blur()
	}
}

func (m *model) openSearchView(root string, isGit bool, v views.View, focusInput bool) tea.Cmd {
	if root == "" {
		return nil
	}
	m.saveProjectState()
	sameSession := m.sr.root == root && m.sr.viewID == v.ID
	m.mode = modeSearch
	m.activeView = v
	m.changesPreview = false
	if isGit {
		if m.repo != root {
			m.repo = root
			m.repos = []string{root}
			m.multiRoot = ""
		}
	} else {
		m.repo = ""
		m.repos = nil
	}

	var cmds []tea.Cmd
	if isGit {
		cmds = append(cmds, m.requestStatus(root, false), m.requestGitInfo(root))
	}

	if !sameSession {
		m.sr = newSearchState()
		m.sr.root = root
		m.sr.isGit = isGit
		m.sr.viewID = v.ID
		m.sr.regex = v.Regex
		m.sr.include = v.Include
		m.pv.clear()
		if v.Query != "" {
			m.sr.input.SetValue(v.Query)
			m.sr.input.CursorEnd()
			m.setSearchEditing(false)
			m.sr.focusRight = m.hideSide
			cmds = append(cmds, m.runSearchNow())
			return tea.Batch(cmds...)
		}
	}

	if focusInput || (!sameSession && strings.TrimSpace(m.sr.input.Value()) == "") {
		m.setSearchEditing(true)
	} else {
		m.setSearchEditing(false)
		if m.hideSide {
			m.sr.focusRight = true
		}
		if len(m.sr.matches) > 0 {
			cmds = append(cmds, m.previewSearchMatch())
		}
	}
	return tea.Batch(cmds...)
}

func (m *model) runSearchNow() tea.Cmd {
	q := strings.TrimSpace(m.sr.input.Value())
	m.sr.seq++
	seq := m.sr.seq
	if q == "" {
		m.sr.matches = nil
		m.sr.loading = false
		m.sr.err = nil
		m.sr.cur, m.sr.off = 0, 0
		m.pv.clear()
		return nil
	}
	m.sr.loading = true
	m.sr.err = nil
	root, isGit := m.sr.root, m.sr.isGit
	opts := git.GrepOptions{
		Query:   q,
		Regex:   m.sr.regex,
		Include: m.sr.include,
		Limit:   300,
	}
	return func() tea.Msg {
		matches, err := git.Grep(context.Background(), root, isGit, opts)
		return searchResMsg{seq: seq, root: root, matches: matches, err: err}
	}
}

func (m *model) scheduleSearch() tea.Cmd {
	q := strings.TrimSpace(m.sr.input.Value())
	m.sr.seq++
	seq, root := m.sr.seq, m.sr.root
	if q == "" {
		m.sr.matches = nil
		m.sr.loading = false
		m.sr.err = nil
		m.sr.cur, m.sr.off = 0, 0
		m.pv.clear()
		return nil
	}
	m.sr.loading = true
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg {
		return searchTickMsg{seq: seq, root: root, query: q}
	})
}

func (m *model) applySearchMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case searchTickMsg:
		if m.mode != modeSearch || msg.seq != m.sr.seq || msg.root != m.sr.root {
			return nil, true
		}
		return m.runSearchNow(), true
	case searchResMsg:
		if msg.seq != m.sr.seq || msg.root != m.sr.root {
			return nil, true
		}
		m.sr.loading = false
		m.sr.err = msg.err
		m.sr.matches = msg.matches
		m.sr.cur, m.sr.off = 0, 0
		if len(msg.matches) == 0 {
			m.pv.clear()
			return nil, true
		}
		return m.previewSearchMatch(), true
	}
	return nil, false
}

func (m *model) searchRowsAvail() int {
	return max(1, m.bodyHeight()-2) // header + input line
}

func (m *model) keepSearchInView() {
	h := m.searchRowsAvail()
	n := len(m.sr.matches)
	if m.sr.cur < m.sr.off {
		m.sr.off = m.sr.cur
	}
	if m.sr.cur >= m.sr.off+h {
		m.sr.off = m.sr.cur - h + 1
	}
	m.sr.off = max(0, min(m.sr.off, max(0, n-h)))
}

func (m *model) currentSearchMatch() (git.GrepMatch, bool) {
	if m.sr.cur < 0 || m.sr.cur >= len(m.sr.matches) {
		return git.GrepMatch{}, false
	}
	return m.sr.matches[m.sr.cur], true
}

func (m *model) previewSearchMatch() tea.Cmd {
	hit, ok := m.currentSearchMatch()
	if !ok {
		return nil
	}
	abs := filepath.Join(m.sr.root, filepath.FromSlash(hit.Path))
	m.pv.pendingL = hit.Line
	q := strings.TrimSpace(m.sr.input.Value())
	if !m.sr.regex {
		m.pv.search = q
	} else {
		m.pv.search = ""
	}
	if abs == m.pv.absPath && m.pv.doc != nil {
		h := m.diffRows()
		row := m.pv.doc.RowForLine(hit.Line)
		m.pv.pendingL = 0
		m.pv.scrollTo(max(0, row-h/3), h)
		m.pv.moveCursor(row, h)
		if !m.sr.regex && q != "" {
			m.pv.setSearch(q, h)
			m.pv.moveCursor(row, h)
		}
		return nil
	}
	return m.requestPreview(abs, hit.Path, false)
}

func (m *model) updateSearch(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	if m.sr.editing {
		switch key {
		case "esc", "tab":
			m.setSearchEditing(false)
			return m, nil
		case "ctrl+v":
			m.setSearchEditing(false)
			m.openViewSwitcher()
			return m, nil
		case "ctrl+k":
			m.setSearchEditing(false)
			m.openPalette()
			return m, nil
		case "ctrl+p":
			m.setSearchEditing(false)
			return m, m.openQuickOpen()
		case "enter":
			m.setSearchEditing(false)
			if m.sr.loading || len(m.sr.matches) == 0 {
				return m, m.runSearchNow()
			}
			return m, m.previewSearchMatch()
		case "down", "ctrl+n", "ctrl+j":
			if len(m.sr.matches) > 0 {
				m.setSearchEditing(false)
				m.sr.cur = min(len(m.sr.matches)-1, m.sr.cur+1)
				m.keepSearchInView()
				return m, m.previewSearchMatch()
			}
			return m, nil
		}
		before := m.sr.input.Value()
		var cmd tea.Cmd
		m.sr.input, cmd = m.sr.input.Update(k)
		if m.sr.input.Value() != before {
			cmd = tea.Batch(cmd, m.scheduleSearch())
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
		m.sr.focusRight = !m.sr.focusRight
		return m, nil
	case "esc":
		if m.pv.selStart >= 0 {
			m.pv.selStart = -1
			return m, nil
		}
		if m.sr.focusRight && !m.hideSide {
			m.sr.focusRight = false
			return m, nil
		}
		return m.leaveRepoView()
	case "backspace":
		return m.leaveRepoView()
	}

	if m.sr.focusRight {
		if handled, cmd := m.updatePreviewKeys(k); handled {
			return m, cmd
		}
		switch key {
		case "[":
			if m.sr.cur > 0 {
				m.sr.cur--
				m.keepSearchInView()
				return m, m.previewSearchMatch()
			}
		case "]":
			if m.sr.cur < len(m.sr.matches)-1 {
				m.sr.cur++
				m.keepSearchInView()
				return m, m.previewSearchMatch()
			}
		}
		return m, nil
	}

	// Results sidebar focused.
	n := len(m.sr.matches)
	switch key {
	case "/", "i":
		m.setSearchEditing(true)
		m.sr.input.CursorEnd()
		return m, nil
	case "R":
		m.sr.regex = !m.sr.regex
		if m.sr.regex {
			m.flash = "regex search on"
		} else {
			m.flash = "literal search"
		}
		return m, m.runSearchNow()
	case "up", "k":
		if n > 0 {
			m.sr.cur = max(0, m.sr.cur-1)
			m.keepSearchInView()
			return m, m.previewSearchMatch()
		}
	case "down", "j":
		if n > 0 {
			m.sr.cur = min(n-1, m.sr.cur+1)
			m.keepSearchInView()
			return m, m.previewSearchMatch()
		}
	case "pgup", "ctrl+u", "K":
		h := m.diffRows()
		m.pv.scrollTo(m.pv.scroll-max(1, h/2), h)
		m.pv.keepCursorInView(h)
	case "pgdown", "ctrl+d", "J":
		h := m.diffRows()
		m.pv.scrollTo(m.pv.scroll+max(1, h/2), h)
		m.pv.keepCursorInView(h)
	case "home":
		if n > 0 {
			m.sr.cur = 0
			m.keepSearchInView()
			return m, m.previewSearchMatch()
		}
	case "end", "G":
		if n > 0 {
			m.sr.cur = n - 1
			m.keepSearchInView()
			return m, m.previewSearchMatch()
		}
	case "enter", "right", "l":
		if n > 0 {
			m.sr.focusRight = true
			return m, m.previewSearchMatch()
		}
	case "left", "h":
		return m.leaveRepoView()
	}
	return m, nil
}

func (m *model) searchMouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	inSide := !m.hideSide && e.X < m.sideWidth()
	h := m.diffRows()
	switch e.Button {
	case tea.MouseButtonWheelUp:
		if inSide && len(m.sr.matches) > 0 {
			m.sr.cur = max(0, m.sr.cur-1)
			m.keepSearchInView()
			return m, m.previewSearchMatch()
		}
		m.pv.scrollTo(m.pv.scroll-3, h)
		m.pv.keepCursorInView(h)
	case tea.MouseButtonWheelDown:
		if inSide && len(m.sr.matches) > 0 {
			m.sr.cur = min(len(m.sr.matches)-1, m.sr.cur+1)
			m.keepSearchInView()
			return m, m.previewSearchMatch()
		}
		m.pv.scrollTo(m.pv.scroll+3, h)
		m.pv.keepCursorInView(h)
	case tea.MouseButtonLeft:
		if e.Action != tea.MouseActionPress {
			return m, nil
		}
		if !inSide {
			m.setSearchEditing(false)
			m.sr.focusRight = true
			if row := e.Y - 2; row >= 0 {
				m.pv.moveCursor(m.pv.scroll+row, h)
			}
			return m, nil
		}
		m.sr.focusRight = false
		if e.Y == 2 {
			m.setSearchEditing(true)
			return m, nil
		}
		m.setSearchEditing(false)
		idx := m.sr.off + e.Y - 3 // topBar + header + input
		if idx >= 0 && idx < len(m.sr.matches) {
			m.sr.cur = idx
			return m, m.previewSearchMatch()
		}
	}
	return m, nil
}

func (m *model) viewSearchFrame() string {
	h := m.bodyHeight()
	body := m.viewSearchBody(h)
	for len(body) < h {
		body = append(body, "")
	}
	bottom := [2]string{m.searchStatusLine(), m.footer()}
	if m.prompt.active {
		bottom = m.promptLines()
	}
	return strings.Join(append(append([]string{m.topBar()}, body[:h]...), bottom[0], bottom[1]), "\n")
}

func (m *model) viewSearchBody(h int) []string {
	sw, dw := m.sideWidth(), m.diffWidth()
	left := m.searchSidebar(sw, h)
	right := m.renderPreviewPane(dw, h, m.sr.focusRight, false)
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

func (m *model) searchSidebar(w, h int) []string {
	if w == 0 {
		return nil
	}
	out := make([]string, 0, h)
	hdr := " " + sSection.Render(strings.ToUpper(m.activeView.Name))
	if m.sr.loading {
		hdr += sDim.Render("  searching…")
	} else {
		hdr += sDim.Render(fmt.Sprintf("  %d", len(m.sr.matches)))
	}
	if m.sr.regex {
		hdr += sOrange.Render("  re")
	}
	out = append(out, fit(hdr, w))
	out = append(out, fit(" "+m.sr.input.View(), w))

	if m.sr.err != nil {
		return append(out, fit(" "+sErr.Render(m.sr.err.Error()), w))
	}
	if strings.TrimSpace(m.sr.input.Value()) == "" {
		if m.sr.editing {
			return append(out, fit(sDim.Render(" type to grep · esc to unfocus"), w))
		}
		return append(out, fit(sDim.Render(" / to search · 1-9 switch views"), w))
	}
	if len(m.sr.matches) == 0 && !m.sr.loading {
		return append(out, fit(sDim.Render(" no matches"), w))
	}

	for i := m.sr.off; i < len(m.sr.matches) && len(out) < h; i++ {
		hit := m.sr.matches[i]
		sel := i == m.sr.cur
		cursor := seg{"  ", plain}
		if sel {
			if m.sr.focusRight || m.sr.editing {
				cursor = seg{"▌ ", sDim}
			} else {
				cursor = seg{"▌ ", sAccent}
			}
		}
		name := fmt.Sprintf("%s:%d", path.Base(hit.Path), hit.Line)
		segs := []seg{cursor, {name, sCyan}}
		if room := w - 2 - len(name) - 1; room > 4 && hit.Text != "" {
			segs = append(segs, seg{" " + hit.Text, sDim})
		}
		out = append(out, line(w, sel && !m.sr.focusRight && !m.sr.editing, segs...))
	}
	return out
}

func (m *model) searchStatusLine() string {
	left := m.previewStatusLeft(m.sr.focusRight)
	if left == "" {
		left = sDim.Render(tildify(m.sr.root))
	}
	right := ""
	if m.flash != "" {
		right = sYellow.Render(m.flash)
	}
	if jl := m.jobLine(); jl != "" {
		right = jl
	}
	return joinEnds(" "+left, right, m.width)
}
