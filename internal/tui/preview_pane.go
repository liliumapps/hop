package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/preview"
)

// previewPane manages a scrollable, cursor-driven rich file preview.
// It is shared by the Files tab and the rendered-preview toggle inside Changes.
type previewPane struct {
	doc           *preview.Document
	key           string
	absPath       string
	relPath       string
	loading       bool
	err           error
	scroll        int
	cur           int
	x             int
	raw           bool
	wrap          bool
	follow        bool
	selStart      int // -1 when visual line selection is off
	search        string
	hits          []int
	hitSet        map[int]bool
	pendingL      int // 1-based line number to jump to once loaded
	pendingRow    int // saved display row to restore once loaded
	pendingScroll int // saved scroll offset to restore once loaded
	hasPendingPos bool
}

func newPreviewPane(wrap bool) previewPane {
	return previewPane{
		wrap:     wrap,
		selStart: -1,
	}
}

type previewDocMsg struct {
	key        string
	absPath    string
	relPath    string
	doc        *preview.Document
	err        error
	keepScroll bool
}

func previewRules(in []config.PreviewRule) []preview.Rule {
	if len(in) == 0 {
		return nil
	}
	out := make([]preview.Rule, len(in))
	for i, r := range in {
		out[i] = preview.Rule{Match: r.Match, Run: r.Run}
	}
	return out
}

func (p *previewPane) resetForFile() {
	p.scroll = 0
	p.cur = 0
	p.x = 0
	p.selStart = -1
	p.search = ""
	p.hits = nil
	p.hitSet = nil
	p.follow = false
	p.raw = false
}

func (p *previewPane) clear() {
	p.doc = nil
	p.key = ""
	p.absPath = ""
	p.relPath = ""
	p.loading = false
	p.err = nil
	p.resetForFile()
}

func (p *previewPane) len() int {
	if p.doc == nil {
		return 0
	}
	return p.doc.Len()
}

func (p *previewPane) scrollTo(n, viewH int) {
	maxScroll := max(0, p.len()-max(1, viewH))
	p.scroll = max(0, min(n, maxScroll))
}

func (p *previewPane) moveCursor(n, viewH int) {
	total := p.len()
	if total == 0 {
		p.cur, p.scroll = 0, 0
		return
	}
	p.cur = max(0, min(n, total-1))
	if p.cur < p.scroll {
		p.scrollTo(p.cur, viewH)
	}
	h := max(1, viewH)
	if p.cur >= p.scroll+h {
		p.scrollTo(p.cur-h+1, viewH)
	}
}

func (p *previewPane) keepCursorInView(viewH int) {
	total := p.len()
	if total == 0 {
		p.cur = 0
		return
	}
	h := max(1, viewH)
	p.cur = max(p.scroll, min(p.cur, p.scroll+h-1, total-1))
}

func (p *previewPane) selRange() (lo, hi int, active bool) {
	if p.selStart < 0 || p.doc == nil || p.doc.Len() == 0 {
		return p.cur, p.cur, false
	}
	lo, hi = p.selStart, p.cur
	if lo > hi {
		lo, hi = hi, lo
	}
	return lo, hi, true
}

func (p *previewPane) toggleVisual() bool {
	if p.selStart >= 0 {
		p.selStart = -1
		return false
	}
	p.selStart = p.cur
	return true
}

func (p *previewPane) setSearch(q string, viewH int) int {
	p.search = q
	p.hits = nil
	p.hitSet = nil
	if q == "" || p.doc == nil {
		return 0
	}
	p.hits = p.doc.Search(q)
	if len(p.hits) > 0 {
		p.hitSet = make(map[int]bool, len(p.hits))
		for _, r := range p.hits {
			p.hitSet[r] = true
		}
		// Jump to the first match at or after cursor, wrapping if needed.
		target := p.hits[0]
		for _, r := range p.hits {
			if r >= p.cur {
				target = r
				break
			}
		}
		p.moveCursor(target, viewH)
	}
	return len(p.hits)
}

func (p *previewPane) nextHit(dir, viewH int) (idx, total int, ok bool) {
	if len(p.hits) == 0 {
		return 0, 0, false
	}
	if dir > 0 {
		for i, r := range p.hits {
			if r > p.cur {
				p.moveCursor(r, viewH)
				return i + 1, len(p.hits), true
			}
		}
		p.moveCursor(p.hits[0], viewH)
		return 1, len(p.hits), true
	}
	for i := len(p.hits) - 1; i >= 0; i-- {
		if p.hits[i] < p.cur {
			p.moveCursor(p.hits[i], viewH)
			return i + 1, len(p.hits), true
		}
	}
	last := len(p.hits) - 1
	p.moveCursor(p.hits[last], viewH)
	return len(p.hits), len(p.hits), true
}

func (p *previewPane) hitIndex() int {
	for i, r := range p.hits {
		if r == p.cur {
			return i + 1
		}
	}
	return 0
}

// request loads or re-renders absPath asynchronously if the key changed.
func (m *model) requestPreview(absPath, relPath string, keepScroll bool) tea.Cmd {
	if absPath == "" {
		m.pv.clear()
		return nil
	}
	sameFile := absPath == m.pv.absPath
	if !sameFile && !keepScroll {
		// Save position of the file we're leaving before resetting.
		m.saveCurrentFilePos()
		m.pv.resetForFile()
		// Restore saved cursor/scroll/raw state for the newly selected file
		// unless an explicit line jump (grep / link / go-to-line) is pending.
		if root := m.previewProjectRoot(); root != "" {
			if p := m.st.Project(root); p != nil {
				if pos := p.Pos(relPath); pos != nil {
					m.pv.raw = pos.Raw
					if m.pv.pendingL == 0 {
						m.pv.pendingRow = pos.Row
						m.pv.pendingScroll = pos.Scroll
						m.pv.hasPendingPos = true
					}
				}
			}
			m.st.EnsureProject(root).TouchRecent(relPath)
		}
	}
	w, h := m.diffWidth(), m.diffRows()
	key := fmt.Sprintf("%s\x00%d\x00%d\x00%v\x00%v", absPath, w, h, m.pv.raw, m.pv.wrap)
	if !keepScroll && key == m.pv.key {
		return nil
	}
	m.pv.key = key
	m.pv.absPath = absPath
	m.pv.relPath = relPath
	m.pv.loading = true
	m.pv.err = nil
	opts := preview.Options{
		Width:  w,
		Height: h,
		Raw:    m.pv.raw,
		Wrap:   m.pv.wrap,
		Rules:  previewRules(m.env.Previews),
	}
	return func() tea.Msg {
		doc, err := preview.Render(context.Background(), absPath, relPath, opts)
		return previewDocMsg{
			key:        key,
			absPath:    absPath,
			relPath:    relPath,
			doc:        doc,
			err:        err,
			keepScroll: keepScroll || sameFile,
		}
	}
}

func (m *model) applyPreviewDoc(msg previewDocMsg) {
	if msg.key != m.pv.key {
		return
	}
	m.pv.loading = false
	m.pv.err = msg.err
	m.pv.doc = msg.doc
	h := m.diffRows()
	switch {
	case m.pv.pendingL > 0 && m.pv.doc != nil:
		row := m.pv.doc.RowForLine(m.pv.pendingL)
		m.pv.pendingL = 0
		m.pv.hasPendingPos = false
		m.pv.scrollTo(max(0, row-h/3), h)
		m.pv.moveCursor(row, h)
	case m.pv.hasPendingPos && m.pv.doc != nil:
		m.pv.hasPendingPos = false
		m.pv.scrollTo(m.pv.pendingScroll, h)
		m.pv.moveCursor(m.pv.pendingRow, h)
	case m.pv.follow && m.pv.doc != nil:
		m.pv.moveCursor(max(0, m.pv.len()-1), h)
	case msg.keepScroll:
		m.pv.scrollTo(m.pv.scroll, h)
		m.pv.moveCursor(m.pv.cur, h)
	default:
		m.pv.scroll, m.pv.cur, m.pv.x = 0, 0, 0
	}
	if m.pv.search != "" && m.pv.doc != nil {
		m.pv.hits = m.pv.doc.Search(m.pv.search)
		m.pv.hitSet = make(map[int]bool, len(m.pv.hits))
		for _, r := range m.pv.hits {
			m.pv.hitSet[r] = true
		}
	}
}

// checkPreviewReload checks if the active previewed file changed on disk (e.g.
// edited by an AI agent) and reloads it silently.
func (m *model) checkPreviewReload() tea.Cmd {
	if m.pv.doc == nil || m.pv.absPath == "" || m.pv.loading {
		return nil
	}
	fi, err := os.Stat(m.pv.absPath)
	if err != nil {
		return nil
	}
	if fi.ModTime().Equal(m.pv.doc.ModTime) && fi.Size() == m.pv.doc.Size {
		return nil
	}
	return m.requestPreview(m.pv.absPath, m.pv.relPath, true)
}

func (m *model) renderPreviewPane(w, h int, focused, inChanges bool) []string {
	title := paneTitleStyle(focused)
	rel := m.pv.relPath
	if rel == "" {
		if m.mode == modeSearch {
			if strings.TrimSpace(m.sr.input.Value()) == "" {
				return []string{fit(" "+sDim.Render("Press / or ^f to search across files"), w)}
			}
			if !m.sr.loading {
				return []string{fit(" "+sDim.Render("No matching lines"), w)}
			}
		}
		return []string{fit(" "+sDim.Render("select a file to preview"), w)}
	}
	left := " " + title.Render(rel)
	if m.pv.doc != nil {
		if m.pv.doc.CanToggleRaw {
			if m.pv.raw {
				left += "  " + sOrange.Render("[raw · m rendered]")
			} else if inChanges {
				left += "  " + sAccent.Render("[preview · p diff]")
			}
		} else if inChanges {
			left += "  " + sAccent.Render("[preview · p diff]")
		}
	} else if m.pv.loading {
		left += "  " + sDim.Render("loading…")
	}
	if m.pv.follow {
		left += "  " + sGreen.Render("[follow]")
	}
	if focused {
		if lo, hi, ok := m.pv.selRange(); ok {
			left += "  " + sYellow.Render(fmt.Sprintf("[VISUAL %dL]", hi-lo+1))
		}
		if m.pv.doc != nil {
			if _, ok := m.pv.doc.LinkAt(m.pv.cur); ok {
				left += "  " + sCyan.Render("enter follow link")
			}
		}
	}
	if m.pv.search != "" {
		if len(m.pv.hits) == 0 {
			left += "  " + sRed.Render(fmt.Sprintf("/%s (0)", m.pv.search))
		} else if idx := m.pv.hitIndex(); idx > 0 {
			left += "  " + sYellow.Render(fmt.Sprintf("/%s (%d/%d)", m.pv.search, idx, len(m.pv.hits)))
		} else {
			left += "  " + sYellow.Render(fmt.Sprintf("/%s (%d)", m.pv.search, len(m.pv.hits)))
		}
	}
	if m.pv.x > 0 {
		left += sDimmer.Render(fmt.Sprintf("  →%d", m.pv.x))
	}

	var rightParts []string
	if m.pv.doc != nil {
		if focused && m.pv.doc.Len() > 0 {
			pct := 100
			if m.pv.doc.Len() > 1 {
				pct = (m.pv.cur * 100) / (m.pv.doc.Len() - 1)
			}
			if ln := m.pv.doc.LineAt(m.pv.cur); m.pv.doc.NumWidth > 0 && ln > 0 {
				rightParts = append(rightParts, sAccent.Render(fmt.Sprintf("Ln %d", ln))+sDim.Render(fmt.Sprintf(" · %d%%", pct)))
			} else {
				rightParts = append(rightParts, sDim.Render(fmt.Sprintf("%d%%", pct)))
			}
		}
		if len(m.pv.doc.Outline) > 0 {
			rightParts = append(rightParts, sDimmer.Render(fmt.Sprintf("%d sym (O)", len(m.pv.doc.Outline))))
		}
		rightParts = append(rightParts, sCyan.Render(m.pv.doc.Kind))
		if m.pv.doc.Meta != "" {
			rightParts = append(rightParts, sDim.Render(m.pv.doc.Meta))
		}
	}
	right := strings.Join(rightParts, sDimmer.Render(" · "))

	out := []string{joinEnds(left, right, w)}
	if m.pv.err != nil {
		return append(out, fit(" "+sErr.Render(m.pv.err.Error()), w))
	}
	if m.pv.doc == nil {
		if m.pv.loading {
			return append(out, fit(" "+sDim.Render("rendering…"), w))
		}
		return out
	}

	st := preview.RenderState{
		Cursor:   -1,
		SelStart: -1,
		SelEnd:   -1,
		Search:   m.pv.search,
	}
	if focused {
		st.Cursor = m.pv.cur
		if lo, hi, ok := m.pv.selRange(); ok {
			st.SelStart, st.SelEnd = lo, hi
		}
	}

	viewH := max(1, h-1)
	total := m.pv.doc.Len()
	hasBar := total > viewH && w > 12
	cw := w
	if hasBar {
		cw = w - 2
	}
	for i := 0; i < viewH; i++ {
		row := m.pv.scroll + i
		if row >= total {
			break
		}
		st.SearchHit = m.pv.hitSet[row]
		lineStr := m.pv.doc.RenderRow(row, cw, m.pv.x, st)
		if hasBar {
			lineStr += " " + scrollThumbCell(i, viewH, m.pv.scroll, total)
		}
		out = append(out, lineStr)
	}
	return out
}

// updatePreviewKeys handles navigation, visual selection, search, and toggles
// when a preview pane has focus. Returns (handled, cmd).
func (m *model) updatePreviewKeys(k tea.KeyMsg) (bool, tea.Cmd) {
	h := m.diffRows()
	half := max(1, h/2)
	switch k.String() {
	case "up", "k":
		m.pv.follow = false
		m.pv.moveCursor(m.pv.cur-1, h)
		return true, m.blameLater()
	case "down", "j":
		m.pv.moveCursor(m.pv.cur+1, h)
		return true, m.blameLater()
	case "J", "ctrl+d", "pgdown":
		m.pv.scrollTo(m.pv.scroll+half, h)
		m.pv.moveCursor(m.pv.cur+half, h)
		return true, m.blameLater()
	case "K", "ctrl+u", "pgup":
		m.pv.follow = false
		m.pv.scrollTo(m.pv.scroll-half, h)
		m.pv.moveCursor(m.pv.cur-half, h)
		return true, m.blameLater()
	case "home":
		m.pv.follow = false
		m.pv.moveCursor(0, h)
		return true, m.blameLater()
	case "end", "G":
		m.pv.moveCursor(max(0, m.pv.len()-1), h)
		return true, m.blameLater()
	case "left", "h":
		m.pv.x = max(0, m.pv.x-8)
		return true, nil
	case "right", "l":
		m.pv.x += 8
		return true, nil
	case "V":
		if m.pv.toggleVisual() {
			m.flash = "visual select: j/k extend · y copy · Y ref · C snippet · esc clear"
		} else {
			m.flash = ""
		}
		return true, nil
	case "/":
		m.openPreviewSearch()
		return true, nil
	case "n":
		if m.pv.search != "" {
			if idx, tot, ok := m.pv.nextHit(1, h); ok {
				m.flash = fmt.Sprintf("match %d/%d", idx, tot)
			} else {
				m.flash = "no matches"
			}
			return true, nil
		}
	case "N":
		if m.pv.search != "" {
			if idx, tot, ok := m.pv.nextHit(-1, h); ok {
				m.flash = fmt.Sprintf("match %d/%d", idx, tot)
			} else {
				m.flash = "no matches"
			}
			return true, nil
		}
	case "enter":
		if m.mode == modeFiles {
			return true, m.followPreviewLink()
		}
	}
	return false, nil
}

func (m *model) copyPreview(asRef, asSnippet bool) tea.Cmd {
	if m.pv.doc == nil {
		return nil
	}
	lo, hi, _ := m.pv.selRange()
	m.pv.selStart = -1
	switch {
	case asSnippet:
		return m.copy(m.pv.doc.FormatSnippet(lo, hi))
	case asRef:
		return m.copy(m.pv.doc.FormatRangeRef(lo, hi))
	default:
		return m.copy(m.pv.doc.RangeText(lo, hi))
	}
}

func (m *model) openPreviewSearch() {
	m.ask("Search in file", "enter search · esc cancel", m.pv.search, func(m *model, q string) (tea.Model, tea.Cmd) {
		n := m.pv.setSearch(q, m.diffRows())
		if n == 0 {
			m.flash = fmt.Sprintf("no matches for %q", q)
		} else {
			switch m.mode {
			case modeFiles:
				m.fs.focusPreview = true
			case modeSearch:
				m.sr.focusRight = true
			default:
				m.focusDiff = true
			}
			m.flash = fmt.Sprintf("%d match%s (n/N next/prev)", n, pluralES(n))
		}
		return m, nil
	})
}

func pluralES(n int) string {
	if n == 1 {
		return ""
	}
	return "es"
}

func (m *model) openOutlinePicker() {
	if m.pv.doc == nil || len(m.pv.doc.Outline) == 0 {
		m.flash = "no outline items for this file"
		return
	}
	var cs []command
	curIdx := 0
	for i, it := range m.pv.doc.Outline {
		it := it
		if it.Row <= m.pv.cur {
			curIdx = i
		}
		indent := strings.Repeat("  ", min(it.Depth, 4))
		cat := "Outline"
		if it.LineNo > 0 {
			cat = "L" + strconv.Itoa(it.LineNo)
		}
		cs = append(cs, command{
			cat:  cat,
			name: indent + it.Title,
			run: func(m *model) (tea.Model, tea.Cmd) {
				h := m.diffRows()
				m.pv.scrollTo(max(0, it.Row-2), h)
				m.pv.moveCursor(it.Row, h)
				switch m.mode {
				case modeFiles:
					m.fs.focusPreview = true
				case modeSearch:
					m.sr.focusRight = true
				default:
					m.focusDiff = true
				}
				return m, nil
			},
		})
	}
	m.openPickerAt("Outline · "+filepath.Base(m.pv.relPath), cs, curIdx)
}

func (m *model) followPreviewLink() tea.Cmd {
	if m.pv.doc == nil {
		return nil
	}
	lk, ok := m.pv.doc.LinkAt(m.pv.cur)
	if !ok {
		return nil
	}
	// Try relative to current file's folder first, then relative to root.
	curDir := filepath.Dir(m.pv.absPath)
	candidates := []string{
		filepath.Clean(filepath.Join(curDir, filepath.FromSlash(lk.Target))),
		filepath.Clean(filepath.Join(m.fs.root, filepath.FromSlash(lk.Target))),
	}
	if filepath.IsAbs(lk.Target) {
		candidates = append([]string{filepath.Clean(lk.Target)}, candidates...)
	}
	for _, cand := range candidates {
		fi, err := os.Stat(cand)
		if err != nil || fi.IsDir() {
			continue
		}
		rel, err := filepath.Rel(m.fs.root, cand)
		if err != nil || strings.HasPrefix(rel, "..") {
			// External file outside root: preview it directly!
			m.pv.pendingL = lk.Line
			return m.requestPreview(cand, filepath.Base(cand), false)
		}
		rel = filepath.ToSlash(rel)
		m.flash = "opened " + rel
		return m.selectFileInTree(rel, lk.Line, true)
	}
	m.flash = "link not found: " + lk.Target
	return nil
}
