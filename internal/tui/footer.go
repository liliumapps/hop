package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/place"
)

// The footer: the few keys you most likely want next, a short message, or a
// running job. ? has the rest.

const maxHints = 4

type hints = [][2]string

func (m *model) footer() string {
	m.branchHit = tabHit{}
	if m.comp.active {
		return fit("  "+sDim.Render("writing a comment  ·  "+m.draftHints()), m.width)
	}
	if jl := m.jobLine(); jl != "" {
		return fit("  "+jl, m.width)
	}
	if m.flash != "" {
		return fit("  "+sYellow.Render(m.flash), m.width)
	}
	prefix := m.branchChip()
	left := m.shownHints(m.hints())
	left = left[:min(len(left), maxHints)]
	if m.mode != modeList && !m.trees.open {
		// Blame for the line the cursor rests on.
		if k, _, _, _, _ := m.blameKey(); k != "" && k == m.blameFor && m.blameText != "" {
			return renderFooter(prefix, left, sDim.Render(m.blameText), m.width)
		}
	}
	right := hints{{"^k", "commands"}, {"?", "keys"}}
	if m.mode != modeList && !m.typing() {
		right[0][0] = ":"
	}
	if m.trees.open {
		right = right[1:]
	}
	return renderFooter(prefix, left, renderHints(m.shownHints(right)), m.width)
}

func (m *model) typing() bool {
	return m.mode == modeFiles && m.fs.filtering || m.mode == modeLog && m.logFiltering || m.mode == modeSearch && m.sr.editing
}

func (m *model) branchChip() string {
	if m.mode == modeList || m.trees.open {
		return ""
	}
	repo := m.activeGitRepo()
	rs := m.states[repo]
	if repo == "" || rs == nil || !rs.loaded || rs.st.Err != nil || rs.st.Branch == "" {
		return ""
	}
	chip := sCyan.Render("⎇ " + ansi.Truncate(rs.st.Branch, 22, "…"))
	m.branchHit = tabHit{x0: 0, x1: 3 + lipgloss.Width(chip), id: repo}
	return chip
}

// hints are the likely next keys, most useful first.
func (m *model) hints() hints {
	if m.trees.open {
		return hints{{"enter", "review"}, {"g", "go there"}, {"n", "new"}, {"d", "remove"}}
	}
	switch m.mode {
	case modeChanges:
		return m.changesHints()
	case modeLog:
		switch {
		case m.logFiltering:
			return hints{{"↑↓", "select"}, {"enter", "apply"}, {"esc", "clear"}}
		case m.focusDiff:
			if m.dsel >= 0 {
				return selectionHints()
			}
			return hints{{"n", "next hunk"}, {"enter", "open file"}, {"O", "files"}, {"V", "select"}, {"esc", "back"}}
		}
		if m.treeFocused() {
			enter := "diff"
			if m.ft.rows[m.ft.cur].dir() {
				enter = "fold"
			}
			return hints{{"↑↓", "select"}, {"enter", enter}, {"tab", "diff"}, {"esc", "commits"}, {"o", "actions"}}
		}
		back := m.backHint()
		cmp := m.cmp[m.rowRepo()]
		if strings.TrimSpace(m.logFilter.Value()) != "" {
			back = [2]string{"esc", "clear filter"}
		} else if g := m.gits[m.rowRepo()]; cmp != nil || g != nil && g.path != "" {
			back = [2]string{"esc", "full log"}
		}
		if cmp != nil {
			other := "direct diff"
			if cmp.direct {
				other = "since the split"
			}
			return hints{{"enter", "diff"}, {"s", "swap"}, {"d", other}, back, {"o", "actions"}, {"/", "filter"}}
		}
		return hints{{"enter", "diff"}, {"tab", "files"}, {"o", "actions"}, {"/", "filter"}, back}
	case modeFiles:
		return m.filesHints()
	case modeSearch:
		switch {
		case m.sr.editing && strings.TrimSpace(m.sr.input.Value()) == "":
			if len(m.recentSearches()) > 0 {
				return hints{{"↓", "recent searches"}, {"^v", "other views"}, {"esc", "back"}}
			}
			return hints{{"^v", "other views"}, {"esc", "back"}}
		case m.sr.editing:
			return hints{{"enter", "search"}, {"↓", "to the matches"}, {"esc", "done"}}
		case m.sr.focusRight && m.pv.selStart >= 0:
			return selectionHints()
		case m.sr.focusRight:
			return hints{{"[ ]", "match"}, {"e", "edit"}, {"V", "select"}, {"esc", "matches"}}
		case len(m.sr.matches) == 0:
			return hints{{"/", "search"}, m.backHint()}
		}
		return hints{{"enter", "read"}, {"e", "edit"}, {"/", "new search"}, m.backHint()}
	}
	return m.listHints()
}

func selectionHints() hints {
	return hints{{"A", "comment"}, {"C", "copy for AI"}, {"Y", "copy path:line"}, {"esc", "clear"}}
}

func (m *model) changesHints() hints {
	r, ok := m.currentRow()
	staged := 0
	if rs := m.states[m.rowRepo()]; rs != nil {
		staged, _, _, _ = rs.st.Counts()
	}
	commit := [2]string{"c", fmt.Sprintf("commit %d staged", staged)}
	onFile := ok && r.isFile()
	if n := len(m.marked()); n > 0 {
		stage := "stage "
		if len(pick(m.marked(), canStage)) == 0 {
			stage = "unstage "
		}
		out := hints{{"space", stage + countFiles(n)}}
		if len(pick(m.marked(), canDiscard)) > 0 {
			out = append(out, [2]string{"D", "discard"})
		}
		return append(out, [2]string{"A", "comment"}, [2]string{"esc", "clear"})
	}
	if onFile && r.sec == secConflict && m.dsel < 0 && !m.changesPreview {
		return hints{{"n", "next conflict"}, {"t", "take a side"}, {"space", "resolved"}, {"e", "edit"}}
	}
	if m.focusDiff {
		switch {
		case m.changesPreview && m.pv.selStart >= 0:
			return selectionHints()
		case m.changesPreview:
			return hints{{"p", "diff"}, {"x", "reviewed"}, {"V", "select"}, {"esc", "files"}}
		case m.dsel >= 0 && onFile && !r.file.Untrack && m.dd != nil:
			if r.sec == secStaged {
				return hints{{"u", "unstage lines"}, {"A", "comment"}, {"C", "copy for AI"}, {"esc", "clear"}}
			}
			return hints{{"s", "stage lines"}, {"D", "discard lines"}, {"A", "comment"}, {"esc", "clear"}}
		case m.dsel >= 0:
			return selectionHints()
		case onFile:
			out := hints{{"x", "reviewed"}}
			switch {
			case r.file.Untrack || m.dd == nil:
				out = append(out, [2]string{"space", "stage file"})
			case r.sec == secStaged:
				out = append(out, [2]string{"u", "unstage hunk"})
			default:
				out = append(out, [2]string{"s", "stage hunk"})
			}
			if staged > 0 {
				out = append(out, commit)
			} else {
				out = append(out, [2]string{"A", "comment"})
			}
			return append(out, [2]string{"enter", "open file"}, [2]string{"V", "select"})
		}
		return hints{{"n", "next hunk"}, {"enter", "open file"}, {"O", "files"}, {"V", "select"}, {"esc", "back"}}
	}
	if !ok {
		out := hints{}
		if rs := m.states[m.repo]; rs != nil && rs.st.Ahead > 0 {
			out = append(out, [2]string{"P", "push"})
		}
		return append(out, [2]string{"3", "log"}, m.backHint())
	}
	if r.since {
		return hints{{"enter", "read"}, {"M", "mark all as seen"}, m.backHint()}
	}
	if !onFile {
		return hints{{"enter", "read"}, m.backHint()}
	}
	out := hints{{"enter", "read"}, {"x", "reviewed"}}
	if r.sec == secStaged {
		out = append(out, [2]string{"space", "unstage"})
	} else {
		out = append(out, [2]string{"space", "stage"})
	}
	if staged > 0 {
		return append(out, commit)
	}
	return append(out, m.backHint())
}

func (m *model) filesHints() hints {
	switch {
	case m.fs.filtering:
		return hints{{"↑↓", "select"}, {"enter", "open"}, {"esc", "clear"}}
	case m.fs.focusPreview && (m.pv.selStart >= 0 || m.filesDiff && m.dsel >= 0):
		return selectionHints()
	case m.fs.focusPreview && m.filesDiff:
		return hints{{"p", "preview"}, {"n", "next hunk"}, {"V", "select"}, {"esc", "tree"}}
	case m.fs.focusPreview:
		out := hints{{"/", "find"}}
		if m.pv.doc != nil && len(m.pv.doc.Outline) > 0 {
			out = append(out, [2]string{"O", "outline"})
		}
		out = append(out, [2]string{"V", "select"}, [2]string{"e", "edit"})
		if m.hideSide {
			return append(out, [2]string{"b", "sidebar"})
		}
		return append(out, [2]string{"esc", "tree"})
	}
	enter := "read"
	if !m.isFlatFiles() && m.fs.cur >= 0 && m.fs.cur < len(m.fs.rows) && m.fs.rows[m.fs.cur].Dir {
		enter = "open"
		if m.fs.rows[m.fs.cur].Expanded {
			enter = "close"
		}
	}
	out := hints{{"enter", enter}, {"/", "filter"}}
	if _, _, dirty := m.selectedGitFile(); m.filesDiff {
		out = append(out, [2]string{"p", "preview"})
	} else if dirty {
		out = append(out, [2]string{"p", "diff"})
	}
	return append(out, [2]string{"^f", "search text"}, m.backHint())
}

func (m *model) listHints() hints {
	out := hints{{"enter", "go"}}
	if p, ok := m.selected(); ok {
		open := ""
		switch {
		case p.Kind == place.Group:
			open = "repos"
		case place.RepoOf(p) != "":
			open = "changes"
			if rs := m.states[place.RepoOf(p)]; rs != nil && rs.loaded && !rs.st.Dirty() {
				open = "files"
			}
		}
		if open != "" {
			out = append(out, [2]string{"→", open})
		}
	}
	if !m.dirtyOnly && !m.filtering() {
		out = append(out, [2]string{"tab", "changed only"})
	}
	if h := m.escHint(); h != "" {
		return append(out, [2]string{"esc", h})
	}
	return append(out, [2]string{"^c", "quit"})
}

const hintSep = "   "

func renderHint(k [2]string) string { return sKey.Render(k[0]) + " " + sDim.Render(k[1]) }

func renderHints(hs hints) string {
	parts := make([]string, len(hs))
	for i, h := range hs {
		parts[i] = renderHint(h)
	}
	return strings.Join(parts, hintSep)
}

// renderFooter puts hints on the left and right (already styled) on the
// right, dropping the least useful hints when there is no room.
func renderFooter(prefix string, left hints, right string, w int) string {
	if w <= 0 {
		return ""
	}
	inner := max(0, w-3)
	first := 0
	if len(left) > 0 {
		first = lipgloss.Width(renderHint(left[0]))
	}
	if lipgloss.Width(right)+first+lipgloss.Width(prefix)+6 > inner {
		right = ansi.Truncate(right, max(0, inner-first-lipgloss.Width(prefix)-6), "…")
		if lipgloss.Width(right) < 6 {
			right = ""
		}
	}
	room := inner - lipgloss.Width(right)
	if right != "" {
		room -= 3
	}
	l := prefix
	for i, h := range left {
		add := renderHint(h)
		if l != "" {
			add = hintSep + add
		}
		if lipgloss.Width(l)+lipgloss.Width(add) > room && !(i == 0 && prefix == "") {
			break
		}
		l += add
	}
	gap := max(1, inner-lipgloss.Width(l)-lipgloss.Width(right))
	return fit("  "+l+strings.Repeat(" ", gap)+right+" ", w)
}
