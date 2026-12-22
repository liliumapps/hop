package tui

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/place"
)

// The list screen: the list on the left, a preview of the selected place on
// the right (hidden on narrow terminals), mouse support, and as many rows as
// fit.

const (
	fullCap      = 300 // places kept in the full-screen list
	previewMinW  = 100 // terminal width below which the preview is hidden
	previewRepos = 12
	doubleClick  = 400 * time.Millisecond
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
	m.rebuild()
	m.toStart()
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
	return sText.Bold(true).Render(strings.Join(parts, " › ")) + " "
}

// limit is how many places the list keeps.
func (m *model) limit() int { return fullCap }

func (m *model) showPreview() bool { return m.width >= previewMinW }

func (m *model) listWidth() int {
	if !m.showPreview() {
		return m.width
	}
	return max(44, min(80, m.width*48/100))
}

// previewCmd loads what the preview of the selected place needs.
func (m *model) previewCmd() tea.Cmd {
	if !m.showPreview() || m.mode != modeList {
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
		m.previews[p.Path] = &previewCache{loading: true}
		path, repo, unit := p.Path, place.RepoOf(p), p.Kind == place.Unit
		cmds = append(cmds, func() tea.Msg { return previewMsg{path, readPreview(path, repo, unit)} })
	}
	cmds = append(cmds, m.previewStats(p))
	return tea.Batch(cmds...)
}

// readReadme returns up to 4 KiB of the README in dir.
func readReadme(dir string) string {
	for _, n := range []string{"README.md", "readme.md", "README.markdown", "README", "README.txt", "README.rst"} {
		f, err := os.Open(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		buf := make([]byte, 4096)
		k, _ := f.Read(buf)
		f.Close()
		return strings.TrimSpace(string(buf[:k]))
	}
	return ""
}

// listMouse handles the mouse in the list: wheel moves, click selects,
// double-click goes.
func (m *model) listMouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	m.moved = true
	switch e.Button {
	case tea.MouseButtonWheelUp:
		m.cur = max(0, m.cur-1)
	case tea.MouseButtonWheelDown:
		if len(m.items) > 0 {
			m.cur = min(len(m.items)-1, m.cur+1)
		}
	case tea.MouseButtonLeft:
		if e.Action != tea.MouseActionPress || e.X >= m.listWidth() {
			return m, nil
		}
		if e.Y < 2 || e.Y >= 2+m.bodyHeight() {
			return m, nil
		}
		row := m.loff + e.Y - 2 // input line + top rule
		if row >= len(m.lrows) || m.lrows[row].item < 0 {
			return m, nil
		}
		i := m.lrows[row].item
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
	top := "  " + sTitle.Render("hop") + "  " + m.breadcrumb() + m.input.View() + sDimmer.Render("  "+m.listCount())
	rightTop := ""
	if len(m.scopes) > 0 {
		rightTop = m.wsHeaderSummary()
	} else if m.env.Cwd != "" {
		rightTop = sDim.Render(tildify(m.env.Cwd))
	}
	if rightTop != "" {
		if gap := m.width - lipgloss.Width(top) - lipgloss.Width(rightTop) - 1; gap > 1 {
			top += strings.Repeat(" ", gap) + rightTop
		}
	}
	h, lw := m.bodyHeight(), m.listWidth()
	var right []string
	if m.showPreview() {
		right = m.previewBody(m.width-lw-m.betweenPanes(), h)
	}
	return m.screen(top, m.listBody(lw, h), right, lw)
}

// previewBody describes the selected place.
func (m *model) previewBody(w, h int) []string {
	p, ok := m.selected()
	if !ok || w < 20 {
		return nil
	}
	if p.Kind == place.Group {
		return m.wsPreviewBody(p, w, h)
	}
	return m.repoPreviewBody(p, w, h)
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

// wrap breaks text into at most n lines of width w.
func wrap(s string, w, n int) []string {
	var out []string
	cur := ""
	for _, word := range strings.Fields(s) {
		if cur != "" && lipgloss.Width(cur)+1+lipgloss.Width(word) > w {
			out = append(out, cur)
			cur = ""
			if len(out) == n {
				out[n-1] = strings.TrimRight(out[n-1], ".,;:") + "…"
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
