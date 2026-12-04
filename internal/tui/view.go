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
	return m.withPalette(m.withPrompt(m.frame()))
}

// withPrompt draws an open prompt (a question or a text box) over the last
// two lines of the list screens; the changes screen places it itself.
func (m *model) withPrompt(frame string) string {
	if !m.prompt.active || m.repo != "" {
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
	if m.repo != "" {
		return m.viewChangesFrame()
	}
	if m.env.Full {
		return m.viewFull()
	}
	return m.viewList()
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
	if jl := m.jobLine(); jl != "" && m.repo == "" && len(m.scopes) == 0 {
		return fit(" "+jl, m.width)
	}
	if m.flash != "" {
		return fit(sYellow.Render(" "+m.flash), m.width)
	}
	var keys [][2]string
	if m.repo != "" {
		focus := "diff"
		if m.focusDiff {
			focus = "files"
		}
		keys = [][2]string{{"/", "commands"}, {"space", "stage"}, {"tab", focus}, {"e", "edit"}, {"←", "back"}}
	} else {
		changed := "changed only"
		if m.dirtyOnly {
			changed = "show all"
		}
		keys = [][2]string{{"enter", "go"}, {"→", "changes"}, {"tab", changed}, {"^e", "edit"}, {"^o", "open"}, {"^g", "git tool"}, {"^f", "fetch"}, {"^r", "rescan"}}
		if m.env.Full {
			keys = [][2]string{{"/", "commands"}, {"enter", "go"}, {"→", "changes"}, {"tab", changed}, {"^e", "edit"}, {"^o", "open"}, {"^g", "git tool"}}
		}
		if h := m.escHint(); h != "" {
			keys = append(keys, [2]string{"esc", h})
		} else {
			keys = append(keys, [2]string{"^c", "quit"})
		}
		if p, ok := m.selected(); ok && p.Kind == place.Group {
			keys[indexOf(keys, "→")][1] = "open folder"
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

// viewList draws the inline list: the input, rows best first, then key hints,
// at a fixed height so the screen does not jump while typing.
func (m *model) viewList() string {
	rows := m.listRows()
	count := fmt.Sprintf("  %d/%d", len(m.items), m.total)
	if m.dirtyOnly {
		count += "  changed only"
	}
	if m.scanning {
		count += "  scanning…"
	}
	lines := make([]string, 0, rows+2)
	lines = append(lines, fit(" "+m.breadcrumb()+m.input.View()+sDimmer.Render(count), m.width))

	var body []string
	switch {
	case len(m.ix.Places) == 0 && m.scanning:
		body = []string{sDim.Render("  looking for repos…")}
	case len(m.ix.Places) == 0:
		body = []string{sDim.Render("  no repos yet: cd into one and hop learns its folder")}
	case len(m.items) == 0:
		body = []string{sDim.Render("  no match")}
	default:
		nameW := 12
		for _, p := range m.items {
			nameW = max(nameW, lipgloss.Width(p.Name))
		}
		nameW = min(nameW, max(16, m.width/3))
		for i := m.loff; i < min(len(m.items), m.loff+rows); i++ {
			body = append(body, m.listRow(i, nameW, m.width))
		}
	}
	lines = append(lines, body...)
	for len(lines) < rows+1 {
		lines = append(lines, "")
	}
	lines = append(lines, m.footer())
	return strings.Join(lines, "\n")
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
