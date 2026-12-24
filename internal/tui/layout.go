package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Where everything goes: the space around the screen, between the panes, and
// under the rules. Small terminals, and the compact setting, use every cell.

const (
	roomyW = 110 // from this many columns there is space at the sides and between the panes
	roomyH = 34  // from this many rows there is space under the top rule and the titles
)

// spacing is the empty space of a layout, in cells.
type spacing struct {
	x      int // at the sides of the screen
	gutter int // on each side of the line between two panes
	gap    int // under the top rule and under a pane's title
}

// resize fits the interface in a terminal of w by h. width and height are what
// is left between the margins, so nothing else has to know about them.
func (m *model) resize(w, h int) {
	m.sp = spacing{gutter: 1}
	if !m.env.Compact {
		if w >= roomyW {
			m.sp.x, m.sp.gutter = 2, 2
		}
		if h >= roomyH {
			m.sp.gap = 1
		}
	}
	m.width, m.height = max(1, w-2*m.sp.x), h
}

// withMargins puts the space at the sides of a finished frame.
func (m *model) withMargins(frame string) string {
	if m.sp.x == 0 {
		return frame
	}
	pad := strings.Repeat(" ", m.sp.x)
	return pad + strings.ReplaceAll(frame, "\n", "\n"+pad)
}

// bodyHeight is the height of the panes: all but the top bar, the two rules,
// the footer, and the space under the top rule.
func (m *model) bodyHeight() int { return max(1, m.height-4-m.sp.gap) }

// betweenPanes is the width of the line between two panes and its space.
func (m *model) betweenPanes() int { return 2*m.sp.gutter + 1 }

// inFrame moves a mouse event from the terminal into the frame.
func (m *model) inFrame(e tea.MouseMsg) tea.MouseMsg {
	e.X -= m.sp.x
	return e
}

// inBody drops the space inside the frame from a mouse event, so row 2 is
// always a pane's first row and row 3 the first one under its title.
// titled is whether the right pane has a title.
func (m *model) inBody(e tea.MouseMsg, titled bool) tea.MouseMsg {
	if m.sp.gap == 0 || e.Y < 2 || e.Y >= m.height-2 {
		return e
	}
	e.Y = max(1, e.Y-m.sp.gap) // the space itself counts as the rule
	if titled && e.Y > 2 && e.X >= m.sideWidth() {
		e.Y = max(2, e.Y-m.sp.gap)
	}
	return e
}

// underTitle puts the space under the title line of a pane.
func (m *model) underTitle(pane []string) []string {
	if m.sp.gap == 0 || len(pane) < 2 {
		return pane
	}
	return append([]string{pane[0], ""}, pane[1:]...)
}

// screen draws a full screen: the top bar, one or two panes between rules, and
// the two bottom lines. leftW is the left pane's width; 0 hides it, and the
// full width hides the right one.
func (m *model) screen(top string, left, right []string, leftW int) string {
	split := -1
	if leftW > 0 && leftW < m.width {
		split = leftW + m.sp.gutter
	}
	bottom := [2]string{hRule(m.width, split, "┴"), m.footer()}
	if m.prompt.active && (m.mode != modeList || m.trees.open) {
		bottom = m.promptLines()
	} else if m.comp.active && !m.comp.shown {
		bottom = m.draftLines()
	}
	h := m.bodyHeight()
	lines := make([]string, 0, m.height)
	lines = append(lines, fit(top, m.width), hRule(m.width, split, "┬"))
	space := strings.Repeat(" ", m.sp.gutter)
	div := space + sDivider.Render("│") + space
	row := func(l, r string) {
		switch {
		case split >= 0:
			lines = append(lines, fit(l, leftW)+div+r)
		case leftW > 0:
			lines = append(lines, fit(l, m.width))
		default:
			lines = append(lines, r)
		}
	}
	at := func(s []string, i int) string {
		if i < len(s) {
			return s[i]
		}
		return ""
	}
	for i := 0; i < m.sp.gap; i++ {
		row("", "")
	}
	for i := 0; i < h; i++ {
		row(at(left, i), at(right, i))
	}
	return strings.Join(append(lines, bottom[0], bottom[1]), "\n")
}
