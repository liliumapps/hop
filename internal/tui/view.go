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
	return m.withHelp(m.withBranchPopup(m.withFinder(m.withPalette(m.withPrompt(m.frame())))))
}

// withPrompt draws an open prompt (a question or a text box) over the last
// two lines of the list screens; the repo screens place it themselves.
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

// renderShortcuts formats an optional left prefix chip (e.g. clickable branch),
// contextual key hints on the left, and global utility hints on the right with
// clean spacing, dropping lower-priority left hints gracefully on narrow terminals.
func renderShortcuts(prefix string, left, right [][2]string, w int) string {
	if w <= 0 {
		return ""
	}
	sep := sDivider.Render("  ·  ")
	sepW := 5
	pair := func(k [2]string) string {
		return sKey.Render(k[0]) + " " + sDim.Render(k[1])
	}

	build := func(items [][2]string) (string, int) {
		if len(items) == 0 {
			return "", 0
		}
		var b strings.Builder
		for i, it := range items {
			if i > 0 {
				b.WriteString(sep)
			}
			b.WriteString(pair(it))
		}
		s := b.String()
		return s, lipgloss.Width(s)
	}

	rStr, rW := build(right)
	// Reserve 1 space outer padding on both edges and at least 3 spaces between left and right.
	innerW := max(0, w-2)
	if rW > 0 && rW+3 > innerW {
		// Terminal very narrow: drop right-side hints to preserve primary left hints.
		rStr, rW = "", 0
	}
	maxLeft := innerW
	if rW > 0 {
		maxLeft = innerW - rW - 3
	}

	var lBuf strings.Builder
	lW := 0
	if prefix != "" {
		lBuf.WriteString(prefix)
		lW = lipgloss.Width(prefix)
	}
	prefDiv := sDivider.Render("  │  ")
	prefDivW := 5
	for i, it := range left {
		p := pair(it)
		pw := lipgloss.Width(p)
		need := pw
		if i > 0 {
			need += sepW
		} else if prefix != "" {
			need += prefDivW
		}
		if lW+need > maxLeft {
			if i == 0 && prefix == "" {
				// Always show at least the first hint even on tiny widths.
				lBuf.WriteString(p)
				lW = pw
			}
			break
		}
		if i > 0 {
			lBuf.WriteString(sep)
			lW += sepW
		} else if prefix != "" {
			lBuf.WriteString(prefDiv)
			lW += prefDivW
		}
		lBuf.WriteString(p)
		lW += pw
	}

	if rW == 0 {
		return fit(" "+lBuf.String(), w)
	}
	gap := max(2, innerW-lW-rW)
	return fit(" "+lBuf.String()+strings.Repeat(" ", gap)+rStr+" ", w)
}

// renderFooterWithNote renders an optional left prefix chip and contextual left
// shortcuts alongside a quiet right-aligned status note (e.g. resting-cursor git blame).
func renderFooterWithNote(prefix string, left [][2]string, note string, w int) string {
	if w <= 0 {
		return ""
	}
	sep := sDivider.Render("  ·  ")
	sepW := 5
	pair := func(k [2]string) string {
		return sKey.Render(k[0]) + " " + sDim.Render(k[1])
	}
	innerW := max(0, w-2)
	maxNote := min(lipgloss.Width(note), max(12, innerW/2))
	rStr := ansi.Truncate(note, maxNote, "…")
	rW := lipgloss.Width(rStr)
	maxLeft := max(0, innerW-rW-3)

	var lBuf strings.Builder
	lW := 0
	if prefix != "" {
		lBuf.WriteString(prefix)
		lW = lipgloss.Width(prefix)
	}
	prefDiv := sDivider.Render("  │  ")
	prefDivW := 5
	for i, it := range left {
		p := pair(it)
		pw := lipgloss.Width(p)
		need := pw
		if i > 0 {
			need += sepW
		} else if prefix != "" {
			need += prefDivW
		}
		if lW+need > maxLeft {
			break
		}
		if i > 0 {
			lBuf.WriteString(sep)
			lW += sepW
		} else if prefix != "" {
			lBuf.WriteString(prefDiv)
			lW += prefDivW
		}
		lBuf.WriteString(p)
		lW += pw
	}
	gap := max(2, innerW-lW-rW)
	return fit(" "+lBuf.String()+strings.Repeat(" ", gap)+rStr+" ", w)
}

func (m *model) footer() string {
	m.branchHit = tabHit{}
	// Single clean bottom bar across all screens: running job or transient flash
	// takes over briefly, then returns cleanly to contextual shortcuts.
	if jl := m.jobLine(); jl != "" {
		return fit(" "+jl, m.width)
	}
	if m.flash != "" {
		return fit(" "+sYellow.Render(m.flash), m.width)
	}

	branchPrefix := ""
	if m.mode != modeList {
		if repo := m.activeGitRepo(); repo != "" {
			if rs := m.states[repo]; rs != nil && rs.loaded && rs.st.Err == nil && rs.st.Branch != "" {
				br := rs.st.Branch
				if lipgloss.Width(br) > 22 {
					br = ansi.Truncate(br, 22, "…")
				}
				branchPrefix = sCyan.Render("⎇ " + br)
				m.branchHit = tabHit{x0: 0, x1: 2 + lipgloss.Width(branchPrefix), id: repo}
			}
		}
	}

	var left, right [][2]string
	switch m.mode {
	case modeChanges:
		pvLabel := "preview"
		if m.changesPreview {
			pvLabel = "diff"
		}
		right = [][2]string{{":", "cmd"}, {"?", "help"}}
		if m.focusDiff {
			if m.changesPreview {
				left = [][2]string{{"p", "diff"}, {"V", "select"}, {"A", "tray"}, {"Y", "ref"}, {"C", "snippet"}, {"/", "search"}}
				if m.pv.doc != nil && m.pv.doc.CanToggleRaw {
					lbl := "raw"
					if m.pv.raw {
						lbl = "rendered"
					}
					left = append(left, [2]string{"m", lbl})
				}
			} else {
				left = [][2]string{}
				if r, ok := m.currentRow(); ok && r.isFile() && !r.file.Untrack && m.dd != nil {
					if r.sec == secStaged {
						left = append(left, [2]string{"u", "unstage hunk"})
					} else {
						left = append(left, [2]string{"s", "stage hunk"})
					}
				}
				left = append(left, [2]string{"V", "select"}, [2]string{"A", "tray"}, [2]string{"Y", "ref"}, [2]string{"C", "snippet"}, [2]string{"/", "search"}, [2]string{"p", pvLabel})
			}
			if m.hideSide {
				left = append(left, [2]string{"b", "sidebar"})
			} else {
				left = append(left, [2]string{"esc", "sidebar"})
			}
			left = append(left, [2]string{"e", "edit"})
		} else {
			stageLabel := "stage"
			if r, ok := m.currentRow(); ok && r.sec == secStaged {
				stageLabel = "unstage"
			}
			left = [][2]string{{"space", stageLabel}, {"enter", pvLabel}, {"p", pvLabel}, {"A", "tray"}, {"e", "edit"}, {"^p", "open"}, {"0", "places"}}
			right = [][2]string{{"^v", "views"}, {":", "cmd"}, {"?", "help"}}
		}
	case modeLog:
		if m.logFiltering {
			left = [][2]string{{"↑↓", "select"}, {"enter", "apply"}, {"esc", "clear"}}
			right = [][2]string{{"^v", "views"}, {"^k", "cmd"}}
			return renderShortcuts(branchPrefix, left, right, m.width)
		}
		right = [][2]string{{":", "cmd"}, {"?", "help"}}
		if m.focusDiff {
			left = [][2]string{}
			if len(m.dfiles) > 1 {
				left = append(left, [2]string{"O", "files"}, [2]string{"{ }", "file"})
			}
			left = append(left, [2]string{"V", "select"}, [2]string{"A", "tray"}, [2]string{"Y", "ref"}, [2]string{"C", "snippet"}, [2]string{"/", "search"}, [2]string{"e", "edit"})
			if m.hideSide {
				left = append(left, [2]string{"b", "sidebar"})
			} else {
				left = append(left, [2]string{"esc", "sidebar"})
			}
		} else {
			left = [][2]string{{"enter", "diff"}, {"/", "filter"}}
			if len(m.dfiles) > 1 {
				left = append(left, [2]string{"O", "files"})
			}
			left = append(left, [2]string{"e", "edit"}, [2]string{"^p", "open"})
			if g := m.gits[m.rowRepo()]; g != nil && g.path != "" {
				left = append(left, [2]string{"esc", "full log"})
			} else if strings.TrimSpace(m.logFilter.Value()) != "" {
				left = append(left, [2]string{"esc", "clear filter"})
			}
			left = append(left, [2]string{"0", "places"})
			right = [][2]string{{"^v", "views"}, {":", "cmd"}, {"?", "help"}}
		}
	case modeFiles:
		if m.fs.filtering {
			left = [][2]string{{"↑↓", "select"}, {"enter", "open in tree"}, {"esc", "clear"}}
			right = [][2]string{{"^v", "views"}, {"^k", "cmd"}}
		} else if m.fs.focusPreview {
			if m.filesDiff {
				left = [][2]string{{"p", "preview"}, {"V", "select"}, {"A", "tray"}, {"Y", "ref"}, {"C", "snippet"}, {"/", "search"}, {"e", "edit"}}
			} else {
				left = [][2]string{{"/", "search"}, {"V", "select"}, {"A", "tray"}, {"Y", "ref"}, {"C", "snippet"}}
				if m.pv.doc != nil && m.pv.doc.CanToggleRaw {
					lbl := "raw"
					if m.pv.raw {
						lbl = "rendered"
					}
					left = append(left, [2]string{"m", lbl})
				}
				if m.pv.doc != nil && len(m.pv.doc.Outline) > 0 {
					left = append(left, [2]string{"O", "outline"})
				}
				left = append(left, [2]string{"w", "wrap"}, [2]string{"e", "edit"})
			}
			if m.hideSide {
				left = append(left, [2]string{"b", "sidebar"})
			} else {
				left = append(left, [2]string{"esc", "tree"})
			}
			right = [][2]string{{":", "cmd"}, {"?", "help"}}
		} else {
			enterLabel := "preview"
			if !m.isFlatFiles() && m.fs.cur >= 0 && m.fs.cur < len(m.fs.rows) && m.fs.rows[m.fs.cur].Dir {
				if m.fs.rows[m.fs.cur].Expanded {
					enterLabel = "collapse"
				} else {
					enterLabel = "expand"
				}
			}
			left = [][2]string{{"enter", enterLabel}, {"/", "filter"}, {"^p", "open"}, {"^f", "grep"}}
			if m.filesDiff {
				left = append(left, [2]string{"p", "preview"})
			} else if _, _, dirty := m.selectedGitFile(); dirty {
				left = append(left, [2]string{"p", "diff"})
			}
			if m.fs.view.ID == "" || m.fs.view.ID == "files" {
				left = append(left, [2]string{"t", fileViewNames[(m.fs.kind+1)%3]}, [2]string{".", "ignored"})
			}
			left = append(left, [2]string{"0", "places"})
			right = [][2]string{{"^v", "views"}, {":", "cmd"}, {"?", "help"}}
		}
	case modeSearch:
		if m.sr.editing {
			left = [][2]string{{"enter", "results"}, {"↓", "first match"}, {"tab", "results"}, {"esc", "unfocus"}}
			right = [][2]string{{"^v", "views"}, {"^k", "cmd"}}
		} else if m.sr.focusRight {
			left = [][2]string{{"[ ]", "match"}, {"V", "select"}, {"A", "tray"}, {"Y", "ref"}, {"C", "snippet"}, {"e", "edit"}}
			if m.hideSide {
				left = append(left, [2]string{"b", "sidebar"})
			} else {
				left = append(left, [2]string{"esc", "results"})
			}
			right = [][2]string{{":", "cmd"}, {"?", "help"}}
		} else {
			left = [][2]string{{"/", "search"}, {"enter", "preview"}, {"R", "regex"}, {"I", "case"}, {"e", "edit"}, {"^p", "open"}, {"0", "places"}}
			right = [][2]string{{"^v", "views"}, {":", "cmd"}, {"?", "help"}}
		}
	default:
		changed := "changed only"
		if m.dirtyOnly {
			changed = "show all"
		}
		left = [][2]string{{"enter", "go"}, {"→", "open"}, {"^p", "files"}, {"^f", "grep"}, {"tab", changed}}
		if h := m.escHint(); h != "" {
			left = append(left, [2]string{"esc", h})
		} else {
			left = append(left, [2]string{"^c", "quit"})
		}
		left = append(left, [2]string{"^e", "edit"})
		if p, ok := m.selected(); ok {
			switch {
			case p.Kind == place.Group:
				left[indexOf(left, "→")][1] = "open folder"
			case place.RepoOf(p) != "":
				if rs := m.states[place.RepoOf(p)]; rs != nil && rs.loaded && !rs.st.Dirty() {
					left[indexOf(left, "→")][1] = "files"
				} else {
					left[indexOf(left, "→")][1] = "changes"
				}
			}
		}
		if m.canLeaveScope() {
			left = append([][2]string{{"←", "back"}}, left...)
		}
		right = [][2]string{{"^k", "cmd"}, {"?", "help"}}
	}

	// When focused in a diff/preview and resting on a blamed line, show blame quietly on the right.
	if m.mode != modeList {
		if k, _, _, _, _ := m.blameKey(); k != "" && k == m.blameFor && m.blameText != "" {
			return renderFooterWithNote(branchPrefix, left, sDim.Render(m.blameText), m.width)
		}
	}
	return renderShortcuts(branchPrefix, left, right, m.width)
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
		if rs.newUp > 0 {
			out = append(out, seg{fmt.Sprintf(" ↓%d new", rs.st.Behind), sNew})
		} else {
			out = append(out, seg{fmt.Sprintf(" ↓%d", rs.st.Behind), sRed})
		}
	}
	if rs.st.Stashes > 0 {
		out = append(out, seg{fmt.Sprintf(" ≡%d", rs.st.Stashes), sAccent})
	}
	if rs.busy != "" {
		out = append(out, seg{" " + rs.busy + "…", sYellow})
	} else if rs.jobErr != "" {
		out = append(out, seg{" ✗", sRed})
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
	p := m.items[i]
	sel := i == m.cur
	cursor := rowCursor(sel, true)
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

	badgeCol := min(22, max(14, w/4))
	gap := max(2, badgeCol-bw)
	used := 2 + 1 + 1 + nameW + 2 + bw + gap
	if room := w - used - 1; room > 4 {
		dir := filepath.Dir(tildify(p.Path))
		segs = append(segs, seg{strings.Repeat(" ", gap), plain}, seg{tail(dir, room), sDimmer})
	}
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
