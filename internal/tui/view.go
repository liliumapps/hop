package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/place"
)

var home, _ = os.UserHomeDir()

// links maps resolved roots back to the symlinked paths the user types.
var links map[string]string

// tildify shows a path the way the user knows it: symlinked roots restored,
// the home directory as ~.
func tildify(p string) string {
	for resolved, link := range links {
		if place.Within(p, resolved) {
			p = link + strings.TrimPrefix(p, resolved)
			break
		}
	}
	if home != "" && place.Within(p, home) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

// fit truncates or pads a (possibly styled) string to exactly w cells.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	if pad := w - lipgloss.Width(s); pad > 0 {
		s += strings.Repeat(" ", pad)
	}
	return s
}

// tail keeps the end of a plain string within w cells.
func tail(s string, w int) string {
	r := []rune(s)
	if len(r) <= w || w < 2 {
		return s
	}
	return "…" + string(r[len(r)-w+1:])
}

type seg struct {
	text  string
	style lipgloss.Style
}

var plain = lipgloss.NewStyle()

// line renders segments to width w; selected rows get the selection background.
func line(w int, selected bool, segs ...seg) string {
	var b strings.Builder
	for _, s := range segs {
		st := s.style
		if selected {
			st = st.Background(cSelBg)
		}
		b.WriteString(st.Render(s.text))
	}
	out := ansi.Truncate(b.String(), w, "…")
	if pad := w - lipgloss.Width(out); pad > 0 {
		fill := strings.Repeat(" ", pad)
		if selected {
			fill = sSel.Render(fill)
		}
		out += fill
	}
	return out
}

func (m *model) View() string {
	if m.quitting || m.width == 0 {
		return ""
	}
	return m.withHelp(m.withFinder(m.withPalette(m.withPrompt(m.frame()))))
}

// withPrompt draws an open prompt (a question or a text box) over the last
// two lines of the list screens; the changes/files screens place it themselves.
func (m *model) withPrompt(frame string) string {
	if !m.prompt.active || m.mode != modeList {
		return frame
	}
	lines := strings.Split(frame, "\n")
	if len(lines) < 2 {
		return frame
	}
	p := m.promptLines()
	lines[len(lines)-2], lines[len(lines)-1] = p[0], p[1]
	return strings.Join(lines, "\n")
}

func (m *model) frame() string {
	switch m.mode {
	case modeChanges, modeLog:
		return m.viewChangesFrame()
	case modeFiles:
		return m.viewFilesFrame()
	case modeSearch:
		return m.viewSearchFrame()
	default:
		return m.viewFull()
	}
}

func indexOf(keys [][2]string, k string) int {
	for i, kv := range keys {
		if kv[0] == k {
			return i
		}
	}
	return 0
}

func (m *model) footer() string {
	// The global list has no status line: running jobs take the key line.
	if jl := m.jobLine(); jl != "" && m.mode == modeList && len(m.scopes) == 0 {
		return fit(" "+jl, m.width)
	}
	if m.flash != "" {
		return fit(sYellow.Render(" "+m.flash), m.width)
	}
	var keys [][2]string
	switch m.mode {
	case modeChanges:
		focus := "diff"
		if m.changesPreview {
			focus = "preview"
		}
		if m.focusDiff {
			focus = "files"
		}
		pvLabel := "preview"
		if m.changesPreview {
			pvLabel = "diff"
		}
		keys = [][2]string{{":", "commands"}, {"^v", "views"}, {"p", pvLabel}, {"space", "stage"}, {"tab", focus}, {"/", "search"}, {"^p", "open"}, {"e", "edit"}, {"0", "places"}}
		if m.focusDiff {
			keys = [][2]string{{":", "commands"}, {"p", pvLabel}, {"V", "select"}, {"Y", "ref"}, {"C", "snippet"}, {"/", "search"}}
			if m.hideSide {
				keys = append(keys, [2]string{"b", "sidebar"})
			} else {
				keys = append(keys, [2]string{"tab", "sidebar"})
			}
			keys = append(keys, [2]string{"e", "edit"}, [2]string{"esc", "back"})
		}
	case modeLog:
		if m.focusDiff {
			keys = [][2]string{{":", "commands"}, {"V", "select"}, {"Y", "ref"}, {"C", "snippet"}, {"/", "search"}}
			if m.hideSide {
				keys = append(keys, [2]string{"b", "sidebar"})
			} else {
				keys = append(keys, [2]string{"tab", "sidebar"})
			}
			keys = append(keys, [2]string{"e", "edit"}, [2]string{"esc", "back"})
		} else {
			keys = [][2]string{{":", "commands"}, {"^v", "views"}, {"tab", "diff"}, {"/", "search"}, {"^p", "open"}, {"r", "refresh"}, {"0", "places"}}
		}
	case modeFiles:
		if m.fs.filtering {
			keys = [][2]string{{"enter", "focus in tree"}, {"↑↓", "select"}, {"esc", "clear filter"}}
		} else if m.fs.focusPreview {
			keys = [][2]string{{":", "commands"}, {"/", "search"}, {"V", "select"}, {"Y", "ref"}, {"C", "snippet"}}
			if m.pv.doc != nil && m.pv.doc.CanToggleRaw {
				lbl := "raw"
				if m.pv.raw {
					lbl = "rendered"
				}
				keys = append(keys, [2]string{"m", lbl})
			}
			if m.pv.doc != nil && len(m.pv.doc.Outline) > 0 {
				keys = append(keys, [2]string{"O", "outline"})
			}
			if m.hideSide {
				keys = append(keys, [2]string{"b", "sidebar"})
			}
			keys = append(keys, [2]string{"w", "wrap"}, [2]string{"e", "edit"}, [2]string{"esc", "tree"})
		} else {
			keys = [][2]string{{":", "commands"}, {"^v", "views"}, {"/", "filter"}, {"^p", "open"}, {"^f", "grep"}}
			if m.fs.view.ID == "" || m.fs.view.ID == "files" {
				keys = append(keys, [2]string{"t", fileViewNames[(m.fs.kind+1)%3]}, [2]string{".", "ignored"})
			}
			keys = append(keys, [2]string{"tab", "preview"}, [2]string{"0", "places"})
		}
	case modeSearch:
		if m.sr.editing {
			keys = [][2]string{{"enter", "results"}, {"↓", "first match"}, {"esc", "unfocus"}, {"^v", "views"}}
		} else if m.sr.focusRight {
			keys = [][2]string{{":", "commands"}, {"V", "select"}, {"Y", "ref"}, {"C", "snippet"}, {"[ ]", "match"}, {"e", "edit"}, {"esc", "results"}}
		} else {
			keys = [][2]string{{":", "commands"}, {"^v", "views"}, {"/", "edit query"}, {"R", "regex"}, {"tab", "preview"}, {"^p", "open"}, {"e", "edit"}, {"0", "places"}}
		}
	default:
		changed := "changed only"
		if m.dirtyOnly {
			changed = "show all"
		}
		keys = [][2]string{{"^k", "commands"}, {"enter", "go"}, {"→", "open"}, {"^p", "files"}, {"^f", "grep"}, {"tab", changed}, {"^e", "edit"}}
		if h := m.escHint(); h != "" {
			keys = append(keys, [2]string{"esc", h})
		} else {
			keys = append(keys, [2]string{"^c", "quit"})
		}
		if p, ok := m.selected(); ok {
			switch {
			case p.Kind == place.Group:
				keys[indexOf(keys, "→")][1] = "open folder"
			case place.RepoOf(p) != "":
				if rs := m.states[place.RepoOf(p)]; rs != nil && rs.loaded && !rs.st.Dirty() {
					keys[indexOf(keys, "→")][1] = "files"
				} else {
					keys[indexOf(keys, "→")][1] = "changes"
				}
			}
		}
		if m.canLeaveScope() {
			keys = append(keys[:1:1], append([][2]string{{"←", "back"}}, keys[1:]...)...)
		}
	}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(" " + sKey.Render(k[0]) + sDimmer.Render(" "+k[1]))
	}
	return fit(b.String(), m.width)
}

// badge summarises a repo's state.
func (m *model) badge(dir string) []seg {
	rs := m.states[dir]
	if dir == "" || rs == nil || !rs.loaded {
		return nil
	}
	if rs.st.Err != nil {
		return []seg{{"git error", sRed}}
	}
	branch := rs.st.Branch
	if rs.st.Detached {
		branch = "@" + branch
	}
	out := []seg{{branch, sCyan}}
	if n := len(rs.st.Files); n > 0 {
		out = append(out, seg{fmt.Sprintf(" ●%d", n), sYellow})
	}
	if rs.st.Ahead > 0 {
		out = append(out, seg{fmt.Sprintf(" ↑%d", rs.st.Ahead), sGreen})
	}
	if rs.st.Behind > 0 {
		out = append(out, seg{fmt.Sprintf(" ↓%d", rs.st.Behind), sRed})
	}
	if rs.st.Stashes > 0 {
		out = append(out, seg{fmt.Sprintf(" ≡%d", rs.st.Stashes), sAccent})
	}
	if rs.busy != "" {
		out = append(out, seg{" " + rs.busy + "…", sYellow})
	}
	return out
}

func kindSeg(k place.Kind) seg {
	switch k {
	case place.Repo:
		return seg{"●", sKindRepo}
	case place.Unit:
		return seg{"◦", sKindUnit}
	}
	return seg{"▪", sKindGrp}
}

func (m *model) listRow(i, nameW, w int) string {
	const badgeW = 24
	p := m.items[i]
	sel := i == m.cur
	cursor := seg{"  ", plain}
	if sel {
		cursor = seg{"▌ ", sAccent}
	}
	name := p.Name
	if m.env.Current != nil && p.Path == m.env.Current.Path {
		name += " ·"
	}
	if m.pinned(p.Path) {
		name = "★ " + name
	}
	segs := []seg{cursor, kindSeg(p.Kind), {" " + fit(name, nameW) + "  ", plain}}
	badge := m.badge(place.RepoOf(p))
	bw := 0
	for _, b := range badge {
		bw += lipgloss.Width(b.text)
	}
	segs = append(segs, badge...)
	segs = append(segs, seg{strings.Repeat(" ", max(1, badgeW-bw)), plain}, seg{filepath.Dir(tildify(p.Path)), sDim})
	return line(w, sel, segs...)
}

func statusStyle(c byte) lipgloss.Style {
	switch c {
	case 'A':
		return sGreen
	case 'D', 'U':
		return sRed
	case 'R', 'C':
		return sCyan
	case '?':
		return sDim
	}
	return sYellow
}

func visibleWidth(s string) int { return lipgloss.Width(s) }
