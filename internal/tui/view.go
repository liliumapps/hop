package tui

import (
	"os"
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

type rowHighlight uint8

const (
	hlNone      rowHighlight = iota
	hlFocused                // active focused row: brand violet background + lifted legible foregrounds
	hlUnfocused              // selected row in an unfocused pane: quiet slate tint
)

func rowCursor(sel, focused bool) seg {
	if !sel {
		return seg{"  ", plain}
	}
	if focused {
		return seg{"▌ ", sAccent}
	}
	return seg{"▎ ", sDim}
}

// scrollThumbCell returns a whisper-quiet 1-cell floating scrollbar thumb for
// row i of a viewH-tall viewport over total items (blank on non-thumb rows).
func scrollThumbCell(i, viewH, offset, total int) string {
	if total <= viewH || viewH < 2 {
		return ""
	}
	thumbH := max(1, (viewH*viewH+total-1)/total)
	if thumbH > viewH {
		thumbH = viewH
	}
	maxOff := max(1, total-viewH)
	clamped := max(0, min(offset, maxOff))
	thumbTop := (clamped * (viewH - thumbH)) / maxOff
	if i >= thumbTop && i < thumbTop+thumbH {
		return sDimmer.Render("┃")
	}
	return " "
}

func rowHL(sel, focused bool) rowHighlight {
	if !sel {
		return hlNone
	}
	if focused {
		return hlFocused
	}
	return hlUnfocused
}

// line renders segments to width w; selected rows get the active highlight.
func line(w int, selected bool, segs ...seg) string {
	if selected {
		return styledLine(w, hlFocused, segs...)
	}
	return styledLine(w, hlNone, segs...)
}

// styledLine renders segments to exactly width w with focus-aware contrast lifting
// and clean truncation that preserves the highlight background.
func styledLine(w int, hl rowHighlight, segs ...seg) string {
	if w <= 0 {
		return ""
	}
	var b strings.Builder
	for _, s := range segs {
		st := s.style
		switch hl {
		case hlFocused:
			st = st.Background(cSelBg)
			switch st.GetForeground() {
			case lipgloss.NoColor{}:
				st = st.Foreground(cSelFg)
			case cDim:
				st = st.Foreground(cSelSubFg)
			case cDimmer:
				st = st.Foreground(cSelMutedFg)
			}
		case hlUnfocused:
			st = st.Background(cUnfocusedBg)
		}
		b.WriteString(st.Render(s.text))
	}
	out := b.String()
	if lipgloss.Width(out) > w {
		if w == 1 {
			switch hl {
			case hlFocused:
				return sSelMuted.Render("…")
			case hlUnfocused:
				return sDim.Background(cUnfocusedBg).Render("…")
			default:
				return sDim.Render("…")
			}
		}
		out = ansi.Truncate(out, w-1, "")
		switch hl {
		case hlFocused:
			out += sSelMuted.Render("…")
		case hlUnfocused:
			out += sDim.Background(cUnfocusedBg).Render("…")
		default:
			out += sDim.Render("…")
		}
	}
	if pad := w - lipgloss.Width(out); pad > 0 {
		fill := strings.Repeat(" ", pad)
		switch hl {
		case hlFocused:
			fill = sSel.Render(fill)
		case hlUnfocused:
			fill = sUnfocusedSel.Render(fill)
		}
		out += fill
	}
	return out
}

// hRule renders a full-width hairline divider, optionally placing a T-joint
// (e.g. "┬" or "┴") at column splitAt to meet a vertical pane divider seamlessly.
func hRule(w, splitAt int, joint string) string {
	if w <= 0 {
		return ""
	}
	if splitAt >= 0 && splitAt < w && joint != "" {
		left := strings.Repeat("─", splitAt)
		right := strings.Repeat("─", max(0, w-splitAt-1))
		return sDivider.Render(left + joint + right)
	}
	return sDivider.Render(strings.Repeat("─", w))
}

func (m *model) View() string {
	if m.quitting || m.width == 0 {
		return ""
	}
	m.comp.shown = false
	return m.withMargins(m.withHelp(m.withBranchPopup(m.withFinder(m.withPalette(m.withPrompt(m.frame()))))))
}

// withPrompt draws an open prompt (a question or a text box) over the last
// two lines of the list screens; the repo screens place it themselves.
func (m *model) withPrompt(frame string) string {
	if !m.prompt.active || m.mode != modeList || m.trees.open {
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
	if m.trees.open {
		return m.viewTrees()
	}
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
