package tui

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

// The list screen: the list on the left, a preview of the selected place on
// the right (hidden on narrow terminals), mouse support, and as many rows as
// fit.

const (
	fullCap        = 300 // places kept in the full-screen list
	previewMinW    = 100 // terminal width below which the preview is hidden
	previewCommits = 5
	previewFiles   = 6
	previewRepos   = 12
	doubleClick    = 400 * time.Millisecond
)

// scope is a folder opened with →: the list shows only what is inside it.
// It remembers the query and selection to restore on ←.
type scope struct {
	place place.Place
	query string
	sel   string
}

func (m *model) scope() (place.Place, bool) {
	if len(m.scopes) == 0 {
		return place.Place{}, false
	}
	return m.scopes[len(m.scopes)-1].place, true
}

func (m *model) enterScope(p place.Place) {
	delete(m.ws, p.Path) // fresh numbers when opening a folder
	m.scopes = append(m.scopes, scope{place: p, query: m.input.Value(), sel: p.Path})
	m.input.SetValue("")
	m.cur, m.loff = 0, 0
	m.rebuild()
	m.cur, m.loff = 0, 0
	m.keepListInView()
}

// canLeaveScope reports whether ← can go up a folder (never past the folder
// hop was started in).
func (m *model) canLeaveScope() bool { return len(m.scopes) > m.baseScopes }

func (m *model) leaveScope() {
	last := m.scopes[len(m.scopes)-1]
	m.scopes = m.scopes[:len(m.scopes)-1]
	m.input.SetValue(last.query)
	m.input.CursorEnd()
	m.rebuild()
	for i, p := range m.items {
		if p.Path == last.sel {
			m.cur = i
		}
	}
	m.keepListInView()
}

// breadcrumb shows the opened folders before the input: "lumen › ".
func (m *model) breadcrumb() string {
	if len(m.scopes) == 0 {
		return ""
	}
	var parts []string
	for _, s := range m.scopes {
		parts = append(parts, s.place.Name)
	}
	return sOrange.Render(strings.Join(parts, " › ")) + sDim.Render(" › ")
}

type preview struct {
	commits []git.Commit
	fetched time.Time
	readme  string
	loading bool
	err     error
}

type previewMsg struct {
	path string
	pv   preview
}

// limit is how many places the list keeps.
func (m *model) limit() int { return fullCap }

// listRows is how many list rows are visible.
func (m *model) listRows() int {
	if len(m.scopes) > 0 {
		return max(1, m.height-3) // input line, workspace status, footer
	}
	return max(1, m.height-2) // input line and footer
}

func (m *model) showPreview() bool { return m.width >= previewMinW }

func (m *model) listWidth() int {
	if !m.showPreview() {
		return m.width
	}
	return max(44, min(80, m.width*48/100))
}

// keepListInView scrolls the list so the cursor is visible.
func (m *model) keepListInView() {
	h := m.listRows()
	if m.cur < m.loff {
		m.loff = m.cur
	}
	if m.cur >= m.loff+h {
		m.loff = m.cur - h + 1
	}
	m.loff = max(0, min(m.loff, max(0, len(m.items)-h)))
}

// previewCmd loads what the preview of the selected place needs.
func (m *model) previewCmd() tea.Cmd {
	if !m.showPreview() || m.repo != "" {
		return nil
	}
	p, ok := m.selected()
	if !ok {
		return nil
	}
	var cmds []tea.Cmd
	if p.Kind == place.Group {
		cmds = append(cmds, m.requestWorkspace(p.Path))
	} else {
		cmds = append(cmds, m.requestStatus(place.RepoOf(p), false))
	}
	if pv := m.previews[p.Path]; pv == nil {
		m.previews[p.Path] = &preview{loading: true}
		path, repo, unit := p.Path, place.RepoOf(p), p.Kind == place.Unit
		cmds = append(cmds, func() tea.Msg {
			var pv preview
			if repo != "" {
				scope := ""
				if unit {
					scope = path
				}
				pv.commits, pv.err = git.Log(context.Background(), repo, previewCommits, scope)
				pv.fetched = git.LastFetch(context.Background(), repo)
			}
			pv.readme = readmeSummary(path)
			return previewMsg{path, pv}
		})
	}
	return tea.Batch(cmds...)
}

// readmeSummary returns the first sentence-like line of a README in dir.
func readmeSummary(dir string) string {
	for _, n := range []string{"README.md", "README", "readme.md", "README.markdown", "README.txt", "README.rst"} {
		f, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		line := firstProse(f)
		f.Close()
		return line
	}
	return ""
}

// firstProse returns the first line of a README that is prose, not a heading,
// badge, code, quote, table, or HTML.
func firstProse(f *os.File) string {
	sc := bufio.NewScanner(f)
	inCode := false
	for i := 0; sc.Scan() && i < 80; i++ {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "```") {
			inCode = !inCode
			continue
		}
		if inCode || l == "" || strings.HasPrefix(l, "#") || strings.HasPrefix(l, "[!") ||
			strings.HasPrefix(l, "<") || strings.HasPrefix(l, "![") || strings.HasPrefix(l, "===") ||
			strings.HasPrefix(l, "---") || strings.HasPrefix(l, ">") || strings.HasPrefix(l, "|") {
			continue
		}
		return l
	}
	return ""
}

// listMouse handles the mouse in the list: wheel moves, click selects,
// double-click goes.
func (m *model) listMouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch e.Button {
	case tea.MouseButtonWheelUp:
		m.cur = max(0, m.cur-1)
	case tea.MouseButtonWheelDown:
		m.cur = min(len(m.items)-1, m.cur+1)
	case tea.MouseButtonLeft:
		if e.Action != tea.MouseActionPress || e.X >= m.listWidth() {
			return m, nil
		}
		i := m.loff + e.Y - 1
		if len(m.scopes) > 0 {
			i-- // the dashboard's column header
		}
		if i < 0 || i >= len(m.items) {
			return m, nil
		}
		now := time.Now()
		if m.cur == m.lastClick && i == m.lastClick && now.Sub(m.lastClickAt) < doubleClick {
			return m.choose(m.items[i].Path)
		}
		m.cur, m.lastClick, m.lastClickAt = i, i, now
	default:
		return m, nil
	}
	m.keepListInView()
	return m, tea.Batch(m.badgeCmds(), m.previewCmd())
}

// ---- view ----

func (m *model) viewFull() string {
	count := fmt.Sprintf("  %d/%d", len(m.items), m.total)
	if m.dirtyOnly {
		count += "  changed only"
	}
	if m.scanning {
		count += "  scanning…"
	}
	top := " " + m.breadcrumb() + m.input.View() + sDimmer.Render(count)
	if m.env.Cwd != "" {
		where := tildify(m.env.Cwd)
		if gap := m.width - lipgloss.Width(top) - lipgloss.Width(where) - 2; gap > 1 {
			top += strings.Repeat(" ", gap) + sDim.Render(where)
		}
	}
	h := m.listRows()
	lw := m.listWidth()
	left := m.listBody(lw, h)
	var right []string
	if m.showPreview() {
		right = m.previewBody(m.width-lw-3, h)
	}
	lines := []string{fit(top, m.width)}
	div := sDivider.Render(" │ ")
	for i := 0; i < h; i++ {
		l := ""
		if i < len(left) {
			l = left[i]
		}
		if !m.showPreview() {
			lines = append(lines, fit(l, m.width))
			continue
		}
		r := ""
		if i < len(right) {
			r = right[i]
		}
		lines = append(lines, fit(l, lw)+div+r)
	}
	if len(m.scopes) > 0 {
		lines = append(lines, m.wsStatusLine())
	}
	lines = append(lines, m.footer())
	return strings.Join(lines, "\n")
}

func (m *model) listBody(w, h int) []string {
	switch {
	case len(m.ix.Places) == 0 && m.scanning:
		return []string{sDim.Render("  looking for repos…")}
	case len(m.ix.Places) == 0:
		return []string{sDim.Render("  no repos yet: cd into one and hop learns its folder")}
	case len(m.items) == 0:
		return []string{sDim.Render("  no match")}
	}
	end := min(len(m.items), m.loff+h)
	if sc, ok := m.scope(); ok {
		return m.dashBody(sc, w, h, end)
	}
	nameW := 12
	for i := m.loff; i < end; i++ {
		nameW = max(nameW, lipgloss.Width(m.items[i].Name))
	}
	nameW = min(nameW, max(16, w*45/100))
	out := make([]string, 0, h)
	for i := m.loff; i < end; i++ {
		out = append(out, m.listRow(i, nameW, w))
	}
	return out
}

// previewBody describes the selected place: where it is, its git state, what
// changed, recent commits, packages or repos inside, and the README's opening.
func (m *model) previewBody(w, h int) []string {
	p, ok := m.selected()
	if !ok || w < 20 {
		return nil
	}
	var out []string
	add := func(s string) { out = append(out, fit(s, w)) }
	section := func(t string) {
		if len(out) > 0 {
			add("")
		}
		add(sSection.Render(t))
	}

	kind := map[place.Kind]string{place.Repo: "repo", place.Unit: "package", place.Group: "folder"}[p.Kind]
	add(sTitle.Render(p.Name) + sDimmer.Render("  "+kind))
	add(sDim.Render(tildify(p.Path)))

	repo := place.RepoOf(p)
	if repo != "" {
		rs := m.states[repo]
		switch {
		case rs == nil || !rs.loaded:
			add(sDim.Render("…"))
		case rs.st.Err != nil:
			add(sErr.Render(rs.st.Err.Error()))
		default:
			st := rs.st
			b := sCyan.Render(st.Branch)
			if st.Upstream != "" {
				b += sDim.Render(" → " + st.Upstream)
			} else {
				b += sDimmer.Render("  no upstream")
			}
			if st.Ahead > 0 {
				b += sGreen.Render(fmt.Sprintf("  ↑%d", st.Ahead))
			}
			if st.Behind > 0 {
				b += sRed.Render(fmt.Sprintf("  ↓%d", st.Behind))
			}
			if st.Stashes > 0 {
				b += sAccent.Render(fmt.Sprintf("  ≡%d stashed", st.Stashes))
			}
			add(b)

			files := st.Files
			if p.Kind == place.Unit {
				rel, _ := filepath.Rel(repo, p.Path)
				files = nil
				for _, f := range st.Files {
					if place.Within(filepath.Join(repo, f.Path), filepath.Join(repo, rel)) {
						files = append(files, f)
					}
				}
			}
			if len(files) == 0 {
				add(sGreen.Render("clean"))
			} else {
				section(fmt.Sprintf("Changes (%d)", len(files)))
				for i, f := range files {
					if i == previewFiles {
						add(sDim.Render(fmt.Sprintf("  … %d more   → to see them", len(files)-i)))
						break
					}
					code := f.Y
					switch {
					case f.Conflict:
						code = 'U'
					case f.Untrack:
						code = '?'
					case f.Y == '.':
						code = f.X
					}
					add("  " + statusStyle(code).Render(string(code)) + " " + tail(f.Path, w-5))
				}
			}
		}
	}

	pv := m.previews[p.Path]
	if pv != nil && len(pv.commits) > 0 {
		section("Recent commits")
		for _, c := range pv.commits {
			when := shortWhen(c.When)
			subj := c.Subject
			room := w - 2 - 8 - lipgloss.Width(when) - 2
			add("  " + sOrange.Render(fit(c.Hash, 8)) + fit(subj, max(4, room)) + "  " + sDim.Render(when))
		}
	}

	switch p.Kind {
	case place.Repo:
		if units := m.ix.Units(p.Path); len(units) > 0 {
			section(fmt.Sprintf("Packages (%d)", len(units)))
			var names []string
			for _, u := range units {
				names = append(names, strings.TrimPrefix(u.Name, p.Name+"/"))
			}
			add("  " + sCyan.Render(wrapJoin(names, w-2)))
		}
	case place.Group:
		m.wsPreview(p, w, add, section)
	}

	if pv != nil && pv.readme != "" {
		section("README")
		for _, l := range wrap(pv.readme, w-2, 3) {
			add("  " + sDim.Render(l))
		}
	}
	if len(out) > h {
		out = out[:h]
	}
	return out
}

// shortWhen turns "2 hours ago" into "2h".
func shortWhen(s string) string {
	f := strings.Fields(s)
	if len(f) < 2 {
		return s
	}
	unit := map[string]string{"second": "s", "minute": "m", "hour": "h", "day": "d", "week": "w", "month": "mo", "year": "y"}
	u := strings.TrimSuffix(strings.TrimSuffix(f[1], ","), "s")
	if short, ok := unit[u]; ok {
		return f[0] + short
	}
	return s
}

func wrapJoin(items []string, _ int) string { return strings.Join(items, "  ") }

// wrap breaks text into at most n lines of width w.
func wrap(s string, w, n int) []string {
	var out []string
	cur := ""
	for _, word := range strings.Fields(s) {
		if cur != "" && lipgloss.Width(cur)+1+lipgloss.Width(word) > w {
			out = append(out, cur)
			cur = ""
			if len(out) == n {
				out[n-1] += "…"
				return out
			}
		}
		if cur != "" {
			cur += " "
		}
		cur += word
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// dashBody draws an opened folder as columns: repo, branch, state.
func (m *model) dashBody(sc place.Place, w, h, end int) []string {
	rel := func(p place.Place) string {
		r, err := filepath.Rel(sc.Path, p.Path)
		if err != nil {
			return p.Name
		}
		return filepath.ToSlash(r)
	}
	nameW, brW := 12, 8
	for i := m.loff; i < end; i++ {
		p := m.items[i]
		nameW = max(nameW, lipgloss.Width(rel(p)))
		if rs := m.states[place.RepoOf(p)]; rs != nil && rs.loaded {
			brW = max(brW, lipgloss.Width(rs.st.Branch))
		}
	}
	nameW = min(nameW, max(16, w*50/100))
	brW = min(brW, max(8, w*25/100))
	out := []string{sDimmer.Render(fit("    "+fit("REPO", nameW)+"  "+fit("BRANCH", brW)+"  STATE", w))}
	for i := m.loff; i < end && len(out) < h; i++ {
		p := m.items[i]
		sel := i == m.cur
		cursor := seg{"  ", plain}
		if sel {
			cursor = seg{"▌ ", sAccent}
		}
		label := rel(p)
		if m.pinned(p.Path) {
			label = "★ " + label
		}
		segs := []seg{cursor, kindSeg(p.Kind), {" " + fit(label, nameW) + "  ", plain}}
		rs := m.states[place.RepoOf(p)]
		switch {
		case p.Kind == place.Group:
			n := len(m.ix.ReposUnder(p.Path))
			segs = append(segs, seg{fit("", brW) + "  ", plain}, seg{fmt.Sprintf("%d repos", n), sDim})
		case rs == nil || !rs.loaded:
			segs = append(segs, seg{fit("…", brW), sDim})
		case rs.st.Err != nil:
			segs = append(segs, seg{fit("", brW) + "  ", plain}, seg{"git error", sRed})
		default:
			st := rs.st
			segs = append(segs, seg{fit(st.Branch, brW) + "  ", sCyan})
			if needsAttention(st) == "" {
				segs = append(segs, seg{"✓", sGreen})
			}
			if n := len(st.Files); n > 0 {
				segs = append(segs, seg{fmt.Sprintf("●%d ", n), sYellow})
			}
			if st.Ahead > 0 {
				segs = append(segs, seg{fmt.Sprintf("↑%d ", st.Ahead), sGreen})
			}
			if st.Behind > 0 {
				segs = append(segs, seg{fmt.Sprintf("↓%d ", st.Behind), sRed})
			}
			if st.Stashes > 0 {
				segs = append(segs, seg{fmt.Sprintf("≡%d", st.Stashes), sAccent})
			}
		}
		out = append(out, line(w, sel, segs...))
	}
	return out
}
