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
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/views"
)

// searchRow is one visible row in the grouped Search sidebar: either a file
// group header or a single line match belonging to that file.
type searchRow struct {
	header   bool
	path     string
	count    int
	matchIdx int // index into searchState.matches when !header
}

// searchState powers the persistent split-pane Search view (built-in "search"
// and custom kind="grep" views like TODOs).
type searchState struct {
	recent     int // selected recent search, -1 for none
	root       string
	isGit      bool
	viewID     string
	regex      bool
	caseSens   bool
	include    []string
	input      textinput.Model
	editing    bool // typing in query box vs navigating results
	matches    []git.GrepMatch
	rows       []searchRow // grouped display rows built from matches
	loading    bool
	err        error
	repoErrs   []git.RepoError
	seq        int
	cur        int // index into matches
	off        int // first visible row index into rows
	focusRight bool
	repoCount  int // repos searched one by one (a folder of repos), else 0
}

type (
	searchTickMsg struct {
		seq   int
		root  string
		query string
	}
	searchResMsg struct {
		seq      int
		root     string
		matches  []git.GrepMatch
		repoErrs []git.RepoError
		err      error
	}
)

func newSearchState() searchState {
	ti := textinput.New()
	ti.Prompt = "› "
	ti.PromptStyle = sAccent
	ti.Placeholder = "text, or text -- *.go"
	return searchState{input: ti, recent: -1}
}

// parseSearchInput splits optional inline path globs after " -- " (e.g. "Update -- *.go,*.md").
func parseSearchInput(raw string) (query string, extraGlobs []string) {
	raw = strings.TrimSpace(raw)
	if idx := strings.Index(raw, " -- "); idx >= 0 {
		query = strings.TrimSpace(raw[:idx])
		rest := strings.TrimSpace(raw[idx+4:])
		for _, tok := range strings.FieldsFunc(rest, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			if tok = strings.TrimSpace(tok); tok != "" {
				extraGlobs = append(extraGlobs, tok)
			}
		}
		return query, extraGlobs
	}
	return raw, nil
}

func (m *model) setSearchEditing(on bool) {
	m.sr.editing = on
	if on {
		m.sr.focusRight = false
		m.sr.input.PromptStyle = sAccent
		m.sr.recent = -1
		m.sr.input.Placeholder = "text, or text -- *.go"
		m.sr.input.Focus()
	} else {
		m.sr.input.PromptStyle = sDim
		m.sr.input.Placeholder = "/ to search…"
		m.sr.input.Blur()
	}
}

// openSearchView shows search. The box has the focus until there is something
// to look through.
func (m *model) openSearchView(root string, isGit bool, v views.View, focusInput bool) tea.Cmd {
	if root == "" {
		return nil
	}
	m.saveProjectState()
	sameSession := m.sr.root == root && m.sr.viewID == v.ID
	m.mode = modeSearch
	m.activeView = v
	m.changesPreview = false
	m.filesDiff = false
	if isGit {
		if m.repo != root {
			m.repo = root
			m.markSeen(root)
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

	q, _ := parseSearchInput(m.sr.input.Value())
	if focusInput && q == "" {
		m.setSearchEditing(true)
	} else {
		m.setSearchEditing(false)
		m.sr.focusRight = m.hideSide
		if len(m.sr.matches) > 0 {
			cmds = append(cmds, m.previewSearchMatch())
		} else {
			m.pv.clear()
		}
	}
	return tea.Batch(cmds...)
}

func (m *model) runSearchNow() tea.Cmd {
	q, extra := parseSearchInput(m.sr.input.Value())
	m.sr.seq++
	seq := m.sr.seq
	if q == "" {
		m.sr.matches = nil
		m.sr.rows = nil
		m.sr.loading = false
		m.sr.err = nil
		m.sr.repoErrs = nil
		m.sr.cur, m.sr.off = 0, 0
		m.pv.clear()
		return nil
	}
	m.sr.loading = true
	m.sr.err = nil
	m.sr.repoErrs = nil
	root, isGit := m.sr.root, m.sr.isGit
	include := make([]string, 0, len(m.sr.include)+len(extra))
	include = append(include, m.sr.include...)
	include = append(include, extra...)
	opts := git.GrepOptions{
		Query:         q,
		Regex:         m.sr.regex,
		CaseSensitive: m.sr.caseSens,
		Include:       include,
		Limit:         300,
	}
	// A folder of repos is searched repo by repo, each with its own ignores.
	var repos []string
	if !isGit {
		repos = m.wsRepos(root)
	}
	m.sr.repoCount = len(repos)
	return func() tea.Msg {
		var matches []git.GrepMatch
		var repoErrs []git.RepoError
		var err error
		if len(repos) > 0 {
			matches, repoErrs = git.GrepReposPartial(context.Background(), root, repos, opts)
		} else {
			matches, err = git.Grep(context.Background(), root, isGit, opts)
		}
		return searchResMsg{seq: seq, root: root, matches: matches, repoErrs: repoErrs, err: err}
	}
}

func (m *model) scheduleSearch() tea.Cmd {
	q, _ := parseSearchInput(m.sr.input.Value())
	m.sr.seq++
	seq, root := m.sr.seq, m.sr.root
	if q == "" {
		m.sr.matches = nil
		m.sr.rows = nil
		m.sr.loading = false
		m.sr.err = nil
		m.sr.repoErrs = nil
		m.sr.cur, m.sr.off = 0, 0
		m.pv.clear()
		return nil
	}
	m.sr.loading = true
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg {
		return searchTickMsg{seq: seq, root: root, query: q}
	})
}

func (m *model) rebuildSearchRows() {
	m.sr.rows = m.sr.rows[:0]
	if len(m.sr.matches) == 0 {
		return
	}
	for i := 0; i < len(m.sr.matches); {
		p := m.sr.matches[i].Path
		j := i + 1
		for j < len(m.sr.matches) && m.sr.matches[j].Path == p {
			j++
		}
		m.sr.rows = append(m.sr.rows, searchRow{header: true, path: p, count: j - i})
		for k := i; k < j; k++ {
			m.sr.rows = append(m.sr.rows, searchRow{matchIdx: k})
		}
		i = j
	}
}

func (m *model) searchRowForMatch(matchIdx int) int {
	for i, r := range m.sr.rows {
		if !r.header && r.matchIdx == matchIdx {
			return i
		}
	}
	return 0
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
		m.sr.repoErrs = msg.repoErrs
		m.sr.matches = msg.matches
		m.rebuildSearchRows()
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
	extra := 0
	if len(m.sr.repoErrs) > 0 && len(m.sr.matches) > 0 {
		extra = 1 // partial-failure warning line above matches
	}
	return max(1, m.bodyHeight()-3-extra) // header + input + hairline separator (+ warning)
}

func (m *model) keepSearchInView() {
	h := m.searchRowsAvail()
	n := len(m.sr.rows)
	if n == 0 {
		m.sr.off = 0
		return
	}
	rowIdx := m.searchRowForMatch(m.sr.cur)
	if rowIdx < m.sr.off {
		m.sr.off = rowIdx
		if m.sr.off > 0 && m.sr.rows[m.sr.off-1].header {
			m.sr.off--
		}
	}
	if rowIdx >= m.sr.off+h {
		m.sr.off = rowIdx - h + 1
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
	q, _ := parseSearchInput(m.sr.input.Value())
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

// recentSearches are the project's latest queries, newest first.
func (m *model) recentSearches() []string {
	if p := m.st.Project(m.sr.root); p != nil {
		return p.Searches
	}
	return nil
}

func (m *model) keepSearch() {
	if q := strings.TrimSpace(m.sr.input.Value()); q != "" && m.sr.root != "" {
		m.st.EnsureProject(m.sr.root).TouchSearch(q)
	}
}

func (m *model) updateSearch(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := k.String()
	if q, _ := parseSearchInput(m.sr.input.Value()); m.sr.editing && q == "" {
		rs := m.recentSearches()
		switch key {
		case "down", "ctrl+n", "ctrl+j":
			m.sr.recent = min(len(rs)-1, m.sr.recent+1)
			return m, nil
		case "up":
			m.sr.recent = max(-1, m.sr.recent-1)
			return m, nil
		case "enter":
			if m.sr.recent < 0 || m.sr.recent >= len(rs) {
				return m, nil
			}
			m.sr.input.SetValue(rs[m.sr.recent])
			m.sr.input.CursorEnd()
			m.keepSearch()
			m.setSearchEditing(false)
			return m, m.runSearchNow()
		case "esc":
			m.setSearchEditing(false)
			return m.leaveRepoView()
		}
	}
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
			m.keepSearch()
			m.setSearchEditing(false)
			if m.sr.loading || len(m.sr.matches) == 0 {
				return m, m.runSearchNow()
			}
			return m, m.previewSearchMatch()
		case "down", "ctrl+n", "ctrl+j":
			if len(m.sr.matches) > 0 {
				m.keepSearch()
				m.setSearchEditing(false)
				m.sr.cur = max(0, min(len(m.sr.matches)-1, m.sr.cur))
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
		if m.hideSide {
			m.flash = "sidebar hidden — press b to show"
			return m, nil
		}
		m.sr.focusRight = !m.sr.focusRight
		if !m.sr.focusRight {
			m.pv.selStart = -1
		}
		return m, nil
	case "esc":
		if m.pv.selStart >= 0 {
			m.pv.selStart = -1
			return m, nil
		}
		if m.sr.focusRight && m.pv.search != "" {
			grepQ, _ := parseSearchInput(m.sr.input.Value())
			if m.sr.regex || m.pv.search != grepQ {
				restore := ""
				if !m.sr.regex {
					restore = grepQ
				}
				m.pv.setSearch(restore, m.diffRows())
				return m, nil
			}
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
	case "I":
		m.sr.caseSens = !m.sr.caseSens
		if m.sr.caseSens {
			m.flash = "case-sensitive search"
		} else {
			m.flash = "smart-case search"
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
	case "pgup", "ctrl+u":
		if n > 0 {
			step := max(1, m.searchRowsAvail()/2)
			m.sr.cur = max(0, m.sr.cur-step)
			m.keepSearchInView()
			return m, m.previewSearchMatch()
		}
	case "pgdown", "ctrl+d":
		if n > 0 {
			step := max(1, m.searchRowsAvail()/2)
			m.sr.cur = min(n-1, m.sr.cur+step)
			m.keepSearchInView()
			return m, m.previewSearchMatch()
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
		if e.Action != tea.MouseActionPress || e.Y < 2 || e.Y >= 2+m.bodyHeight() {
			return m, nil
		}
		if !inSide {
			m.setSearchEditing(false)
			m.sr.focusRight = true
			if row := e.Y - 3; row >= 0 { // topBar + topRule + preview header
				m.pv.moveCursor(m.pv.scroll+row, h)
			}
			return m, m.blameLater()
		}
		m.sr.focusRight = false
		m.pv.selStart = -1
		if e.Y == 3 { // topBar + topRule + sidebar header -> input line
			m.setSearchEditing(true)
			return m, nil
		}
		m.setSearchEditing(false)
		headerOffset := 5 // topBar + topRule + header + input + hairline
		if len(m.sr.repoErrs) > 0 && len(m.sr.matches) > 0 {
			headerOffset++
		}
		rowIdx := m.sr.off + e.Y - headerOffset
		if rowIdx >= 0 && rowIdx < len(m.sr.rows) {
			r := m.sr.rows[rowIdx]
			if r.header && rowIdx+1 < len(m.sr.rows) && !m.sr.rows[rowIdx+1].header {
				r = m.sr.rows[rowIdx+1]
			}
			if !r.header {
				m.sr.cur = r.matchIdx
				return m, m.previewSearchMatch()
			}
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
	sideFocused := !m.sr.focusRight
	hdr := "  " + sideHeaderStyle(sideFocused).Render(strings.ToUpper(m.activeView.Name))
	if m.sr.loading {
		hdr += sDim.Render("  searching…")
	} else {
		hdr += sDim.Render(fmt.Sprintf("  %d", len(m.sr.matches)))
	}
	if m.sr.repoCount > 1 {
		hdr += sDimmer.Render(fmt.Sprintf("  %d repos", m.sr.repoCount))
	}
	if len(m.sr.repoErrs) > 0 && !m.sr.loading {
		hdr += sRed.Render(fmt.Sprintf("  %d failed", len(m.sr.repoErrs)))
	}
	if m.sr.regex {
		hdr += sOrange.Render("  re")
	}
	if m.sr.caseSens {
		hdr += sCyan.Render("  Aa")
	}
	out = append(out, fit(hdr, w))
	out = append(out, fit("  "+m.sr.input.View(), w))
	out = append(out, fit("  "+sDivider.Render(strings.Repeat("─", max(0, w-3))), w))

	if m.sr.err != nil {
		return append(out, fit("  "+sErr.Render(m.sr.err.Error()), w))
	}
	if q, _ := parseSearchInput(m.sr.input.Value()); q == "" {
		rs := m.recentSearches()
		if len(rs) == 0 {
			return append(out, fit("  "+sDim.Render("Searches every file git tracks or"), w), fit("  "+sDim.Render("would add."), w))
		}
		out = append(out, fit("  "+sSection.Render("RECENT"), w))
		for i, q := range rs {
			if len(out) >= h {
				break
			}
			sel := i == m.sr.recent && m.sr.editing
			out = append(out, line(w, sel, rowCursor(sel, true), seg{q, plain}))
		}
		return out
	}
	if len(m.sr.matches) == 0 && !m.sr.loading {
		if len(m.sr.repoErrs) > 0 {
			out = append(out, fit("  "+sErr.Render(formatRepoGrepErrors(m.sr.repoErrs)), w))
			return out
		}
		return append(out, fit("  "+sDim.Render("no matches"), w))
	}
	if len(m.sr.repoErrs) > 0 && !m.sr.loading {
		out = append(out, fit("  "+sYellow.Render("⚠ "+formatRepoGrepErrors(m.sr.repoErrs)), w))
	}

	listFocused := !m.sr.focusRight && !m.sr.editing
	listH := m.searchRowsAvail()
	total := len(m.sr.rows)
	hasBar := total > listH && w > 12
	cw := w
	if hasBar {
		cw = w - 2
	}

	for i := m.sr.off; i < total && len(out) < h; i++ {
		r := m.sr.rows[i]
		var rowStr string
		if r.header {
			base := path.Base(r.path)
			dir := path.Dir(r.path)
			if dir == "." {
				dir = ""
			}
			cnt := fmt.Sprintf(" %d", r.count)
			segs := []seg{{"  ", plain}, {base, sCyan}, {cnt, sDimmer}}
			if dir != "" {
				used := 2 + lipgloss.Width(base) + len(cnt) + 1
				if room := cw - used; room > 3 {
					segs = append(segs, seg{" " + tail(dir, room), sDimmer})
				}
			}
			rowStr = line(cw, false, segs...)
		} else {
			hit := m.sr.matches[r.matchIdx]
			sel := r.matchIdx == m.sr.cur
			lnStr := fmt.Sprintf("%4d ", hit.Line)
			segs := []seg{rowCursor(sel, listFocused), {lnStr, sDim}, {hit.Text, plain}}
			rowStr = styledLine(cw, rowHL(sel, listFocused), segs...)
		}
		if hasBar {
			rowStr += " " + scrollThumbCell(i-m.sr.off, listH, m.sr.off, total)
		}
		out = append(out, rowStr)
	}
	return out
}

func formatRepoGrepErrors(errs []git.RepoError) string {
	if len(errs) == 0 {
		return ""
	}
	fs := make([]repoFailure, len(errs))
	for i, e := range errs {
		fs[i] = repoFailure{repo: e.Repo, name: filepath.Base(e.Repo), err: errString(e.Err)}
	}
	return fmt.Sprintf("%d repo%s failed (%s)", len(errs), plural(len(errs)), formatFailures(fs, 2))
}
