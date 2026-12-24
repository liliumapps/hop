package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/review"
)

// Comments are the feedback for an agent, drawn in boxes under the lines they
// are about, in diffs and in file previews. The boxes are not rows: the cursor
// and everything that counts rows skip them.

const (
	aboveRows = diffview.Above // where comments on a whole file go
	noRow     = diffview.NotShown

	maxCardWidth   = 100
	maxDraftHeight = 12
)

// cards are the comment boxes of a pane, as lines ready to draw.
type cards struct {
	lines map[int][]string      // after each row; aboveRows for before the first
	notes map[int][]review.Note // what they say, in the same order
	draft int                   // the row of the comment being written, or noRow
}

// height is how many lines row i takes with its boxes.
func (c cards) height(i int) int {
	h := 1 + len(c.lines[i])
	if i == 0 {
		h += len(c.lines[aboveRows])
	}
	return h
}

// span is how many lines rows [from, to) take.
func (c cards) span(from, to int) int {
	n := max(0, to-from)
	for row, ls := range c.lines {
		if (row >= from && row < to) || (row == aboveRows && from == 0 && to > 0) {
			n += len(ls)
		}
	}
	return n
}

// maxScroll is the first row to show so that the last one is at the bottom.
func (c cards) maxScroll(total, h int) int {
	top := total
	for top > 0 && h >= c.height(top-1) {
		top--
		h -= c.height(top)
	}
	return max(0, min(top, total-1))
}

// reveal is the scroll position, nearest to scroll, that shows row cur and its boxes.
func (c cards) reveal(cur, scroll, total, h int) int {
	if cur < scroll {
		return max(0, min(cur, c.maxScroll(total, h)))
	}
	for used := c.span(scroll, cur+1); scroll < cur && used > h; scroll++ {
		used -= c.height(scroll)
	}
	return scroll
}

// lastVisible is the last row whose own line fits in h lines from scroll.
func (c cards) lastVisible(scroll, total, h int) int {
	used, last := 0, scroll
	for i := scroll; i < total; i++ {
		if used+c.height(i)-len(c.lines[i]) > h {
			break
		}
		last = i
		used += c.height(i)
	}
	return last
}

// rowAt is the row drawn y lines below the top of the pane; a box belongs to its row.
func (c cards) rowAt(scroll, y, total int) int {
	i := scroll
	for i < total-1 && y >= c.height(i) {
		y -= c.height(i)
		i++
	}
	return i
}

// drawRows adds rows and their comment boxes to a pane, with a scroll bar when
// they don't all fit.
func (m *model) drawRows(out []string, w, viewH, scroll, total int, c cards, row func(i, width int) string) []string {
	all := c.span(0, total)
	bar := all > viewH && w > 12
	cw := w
	if bar {
		cw = w - 2
	}
	off, n := c.span(0, scroll), 0
	add := func(s string) {
		if n >= viewH {
			return
		}
		if bar {
			s = fit(s, cw) + " " + scrollThumbCell(n, viewH, off, all)
		}
		out = append(out, s)
		n++
	}
	box := func(i int) {
		if i == c.draft && n < viewH {
			m.comp.shown = true
		}
		for _, l := range c.lines[i] {
			add(l)
		}
	}
	if scroll == 0 {
		box(aboveRows)
	}
	for i := scroll; i < total && n < viewH; i++ {
		add(row(i, cw))
		box(i)
	}
	return out
}

// ---- where comments go ----

// commentsOnPreview is whether the pane shows a file rather than a diff.
func (m *model) commentsOnPreview() bool {
	switch m.mode {
	case modeFiles:
		return !m.filesDiff
	case modeSearch:
		return true
	case modeChanges, modeLog:
		r, ok := m.currentRow()
		return m.changesPreview && ok && r.isFile()
	}
	return false
}

// commentRepo is the folder that paths on this screen are relative to.
func (m *model) commentRepo() string {
	switch m.mode {
	case modeFiles:
		return m.fs.root
	case modeSearch:
		return m.sr.root
	}
	return m.rowRepo()
}

// paneFocused is whether keys go to the diff or preview, not to the list.
func (m *model) paneFocused() bool {
	switch m.mode {
	case modeFiles:
		return m.fs.focusPreview
	case modeSearch:
		return m.sr.focusRight
	}
	return m.focusDiff
}

func (m *model) diffCards() cards {
	if m.dv == nil {
		// Text from another diff program: its lines are unknown.
		path := m.cursorPath()
		return m.layCards(m.dcur, func(n review.Note) int {
			if p, _ := n.Place(); p == path && path != "" {
				return aboveRows
			}
			return noRow
		})
	}
	single := ""
	if len(m.dv.Paths()) == 0 {
		single = m.cursorPath()
	}
	return m.layCards(m.dcur, func(n review.Note) int {
		path, line := n.Place()
		if single != "" && path != single {
			return noRow
		}
		return m.dv.RowFor(path, line, n.Old, n.Code)
	})
}

func (m *model) previewCards() cards {
	return m.layCards(m.pv.cur, func(n review.Note) int {
		path, line := n.Place()
		switch {
		case path != m.pv.relPath || path == "":
			return noRow
		case n.Old || m.pv.doc == nil:
			return aboveRows
		}
		return m.pv.doc.RowFor(line, n.Code)
	})
}

// layCards draws the comments that place puts on a row. place gets notes with
// paths relative to this screen's folder.
func (m *model) layCards(cur int, place func(review.Note) int) cards {
	c := cards{draft: noRow}
	all := m.rev.Notes()
	if len(all) == 0 && !m.comp.active {
		return c
	}
	c.lines, c.notes = map[int][]string{}, map[int][]review.Note{}
	root := m.commentRepo()
	find := func(n review.Note) int {
		if n.Repo != root {
			path, line := n.Place()
			rel, err := filepath.Rel(root, filepath.Join(n.Repo, filepath.FromSlash(path)))
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return noRow
			}
			n.Path, n.Line = filepath.ToSlash(rel), line
		}
		return place(n)
	}
	w := m.diffWidth() - 2 // the same with and without a scroll bar
	if m.comp.active {
		if c.draft = find(m.comp.note); c.draft != noRow {
			c.lines[c.draft] = m.draftCard(w)
		}
	}
	for _, n := range all {
		if m.comp.active && m.comp.editing && n == m.comp.old {
			continue
		}
		if row := find(n); row != noRow {
			c.notes[row] = append(c.notes[row], n)
		}
	}
	for row, ns := range c.notes {
		for i, n := range ns {
			style, hint := sDim, ""
			if !m.comp.active && i == len(ns)-1 && m.editable(row, cur, n) {
				style, hint = sAccent, "A edit · X delete · a send to agent · ^y copy all"
			}
			text := n.Note
			if text == "" {
				text = sDimmer.Render("take a second look")
			}
			c.lines[row] = append(c.lines[row], m.card(noteTitle(n), hint, strings.Split(ansi.Wrap(text, cardText(w), ""), "\n"), w, style)...)
		}
	}
	return c
}

// editable is whether A changes this comment instead of starting one: it is on
// the cursor's row or, from the file list, about the whole file.
func (m *model) editable(row, cur int, n review.Note) bool {
	if m.paneFocused() {
		return row == cur
	}
	return n.WholeFile()
}

func noteTitle(n review.Note) string {
	path, _ := n.Place()
	lines := strings.TrimPrefix(strings.TrimPrefix(n.Ref, path), ":")
	switch {
	case n.WholeFile():
		return "Comment on this file"
	case lines == "":
		return "Comment"
	case strings.Contains(lines, "-"):
		return "Comment on lines " + lines
	case n.Old:
		return "Comment on removed line " + lines
	}
	return "Comment on line " + lines
}

// cardText is the width of the text in a box on a pane w columns wide.
func cardText(w int) int { return max(4, min(w-2, maxCardWidth)-6) }

// cardSpace is the empty lines inside a box, above and below its text, and
// those between it and the code. Small windows have no room for them.
func (m *model) cardSpace() (inside, outside int) {
	if m.diffRows() < 12 {
		return 0, 0
	}
	if m.sp.gap == 0 {
		return 1, 0
	}
	return 1, 1
}

// card draws a box: a title in its top edge and keys in its bottom one.
func (m *model) card(title, hint string, body []string, w int, edge lipgloss.Style) []string {
	tw := cardText(w)
	rule := func(l, text, r string, st lipgloss.Style) string {
		if text == "" {
			return fit("  "+edge.Render(l+strings.Repeat("─", tw+4)+r), w)
		}
		text = ansi.Truncate(text, max(0, tw-2), "…")
		return fit("  "+edge.Render(l+"─ ")+st.Render(text)+edge.Render(" "+strings.Repeat("─", max(0, tw+1-lipgloss.Width(text)))+r), w)
	}
	inside, outside := m.cardSpace()
	pad := make([]string, inside)
	margin := make([]string, outside)
	for i := range margin {
		margin[i] = fit("", w)
	}
	text := append(append(slices.Clone(pad), body...), pad...)
	out := append(slices.Clone(margin), rule("╭", title, "╮", edge))
	for _, l := range text {
		out = append(out, fit("  "+edge.Render("│")+"  "+fit(l, tw)+"  "+edge.Render("│"), w))
	}
	return append(append(out, rule("╰", hint, "╯", sDim)), margin...)
}

// ---- writing a comment ----

// composer is the comment being written, in its place under the code.
type composer struct {
	active  bool
	shown   bool // drawn in the last frame
	input   textarea.Model
	note    review.Note
	editing bool
	old     review.Note   // the comment being edited
	more    []review.Note // the same comment on the other selected files
	cur     int           // where the cursor was
	scroll  int
}

// comment starts a comment on the selection, or edits the one under the cursor.
func (m *model) comment() tea.Cmd {
	n, ok := m.noteHere()
	if !ok {
		m.flash = "nothing here to comment on"
		return nil
	}
	c := composer{active: true, note: n, cur: m.dcur, scroll: m.dscroll}
	if m.commentsOnPreview() {
		c.cur, c.scroll = m.pv.cur, m.pv.scroll
	}
	if rows := m.marked(); len(rows) > 0 {
		all := markedNotes(rows)
		c.note, c.more = all[0], all[1:]
		if r, ok := m.currentRow(); ok { // written where the cursor is
			for i, n := range all {
				if n.Repo == r.repo && n.Path == r.file.Path {
					all[0], all[i] = all[i], all[0]
					c.note = all[0]
				}
			}
		}
	} else if old, ok := m.noteAtCursor(); ok {
		c.editing, c.old, c.note = true, old, old
	}
	ti := textarea.New()
	ti.Prompt = ""
	ti.Placeholder = "What should change?"
	ti.ShowLineNumbers = false
	ti.CharLimit, ti.MaxHeight = 0, 0
	ti.KeyMap.InsertNewline.SetKeys("ctrl+j", "alt+enter", "shift+enter")
	plain := lipgloss.NewStyle()
	ti.FocusedStyle = textarea.Style{Base: plain, CursorLine: plain, Text: sText, Placeholder: sDimmer, EndOfBuffer: plain, Prompt: plain}
	ti.Cursor.SetMode(cursor.CursorStatic)
	ti.SetWidth(cardText(m.diffWidth() - 2))
	ti.SetHeight(maxDraftHeight)
	ti.SetValue(c.note.Note)
	ti.Focus()
	c.input = ti
	m.dsel, m.pv.selStart = -1, -1
	m.pv.follow = false
	m.comp = c
	m.revealDraft()
	return nil
}

// noteAtCursor is the comment that A edits. A selection always starts a new one.
func (m *model) noteAtCursor() (review.Note, bool) {
	c, cur, sel := cards{}, 0, false
	if m.commentsOnPreview() {
		c, cur = m.previewCards(), m.pv.cur
		_, _, sel = m.pv.selRange()
	} else {
		c, cur = m.diffCards(), m.dcur
		_, _, sel = m.diffSelRange()
	}
	if sel {
		return review.Note{}, false
	}
	row := aboveRows
	if m.paneFocused() {
		row = cur
	}
	for i := len(c.notes[row]) - 1; i >= 0; i-- {
		if n := c.notes[row][i]; m.editable(row, cur, n) {
			return n, true
		}
	}
	return review.Note{}, false
}

// deleteComment removes the comment under the cursor.
func (m *model) deleteComment() tea.Cmd {
	n, ok := m.noteAtCursor()
	if !ok {
		return nil
	}
	m.saved(m.rev.RemoveNotes([]review.Note{n}))
	if m.commentsOnPreview() {
		m.pv.scrollTo(m.pv.scroll, m.diffRows())
	} else {
		m.scrollTo(m.dscroll)
	}
	if m.flash == "" {
		m.flash = "comment deleted"
	}
	return nil
}

// revealDraft scrolls to the comment being written and puts the cursor there.
func (m *model) revealDraft() {
	if m.commentsOnPreview() {
		if c := m.previewCards(); c.draft != noRow {
			m.pv.moveCursor(max(0, c.draft), m.diffRows())
		}
		return
	}
	if c := m.diffCards(); c.draft != noRow {
		m.moveCursor(max(0, c.draft))
	}
}

func (m *model) updateComposer(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "ctrl+c":
		m.comp.active = false
		if m.commentsOnPreview() {
			m.pv.scrollTo(m.comp.scroll, m.diffRows())
			m.pv.moveCursor(m.comp.cur, m.diffRows())
		} else {
			m.scrollTo(m.comp.scroll)
			m.moveCursor(m.comp.cur)
		}
		return m, nil
	case "enter":
		m.comp.active = false
		n := m.comp.note
		n.Note = strings.TrimSpace(m.comp.input.Value())
		done := "comment added"
		if m.comp.editing {
			done = "comment changed"
			m.saved(m.rev.ReplaceNote(m.comp.old, n))
		} else {
			m.saved(m.rev.AddNote(n))
			for _, o := range m.comp.more {
				o.Note = n.Note
				m.saved(m.rev.AddNote(o))
			}
			if k := len(m.comp.more); k > 0 {
				done = "comment added to " + countFiles(k+1)
				m.marks = nil
			}
		}
		if m.flash == "" {
			all := len(m.rev.Notes())
			m.flash = fmt.Sprintf("%s (%d in the prompt)  ·  a send to agent  ·  ^y copy", done, all)
		}
		return m, nil
	case "ctrl+x":
		if m.comp.editing {
			m.comp.active = false
			m.saved(m.rev.RemoveNotes([]review.Note{m.comp.old}))
			if m.flash == "" {
				m.flash = "comment deleted"
			}
			return m, nil
		}
	}
	// At full height the text area doesn't scroll away lines it has room for.
	m.comp.input.SetHeight(maxDraftHeight)
	var cmd tea.Cmd
	m.comp.input, cmd = m.comp.input.Update(k)
	m.revealDraft()
	return m, cmd
}

func (m *model) draftHints() string {
	h := "enter save · ^j new line · esc cancel"
	if m.comp.editing {
		h += " · ^x delete"
	}
	return h
}

func (m *model) draftCard(w int) []string {
	ti := &m.comp.input
	tw := cardText(w)
	ti.SetWidth(tw)
	h := 0
	for i, l := range strings.Split(ti.Value(), "\n") {
		if i == ti.Line() {
			h += ti.LineInfo().Height
			continue
		}
		h += strings.Count(ansi.Wrap(l, tw, ""), "\n") + 1
	}
	inside, outside := m.cardSpace()
	ti.SetHeight(max(1, min(h, maxDraftHeight, m.diffRows()-3-2*(inside+outside))))
	return m.card(noteTitle(m.comp.note), m.draftHints(), strings.Split(ti.View(), "\n"), w, sAccent)
}

// draftLines draws the comment in the two bottom lines, for when its code
// went away while it was being written.
func (m *model) draftLines() [2]string {
	lines := strings.Split(m.comp.input.Value(), "\n")
	return [2]string{
		fit(" "+sTitle.Render("Comment on "+m.comp.note.Ref)+"   "+sDimmer.Render("("+m.draftHints()+")"), m.width),
		fit(" › "+lines[min(m.comp.input.Line(), len(lines)-1)], m.width),
	}
}

// ---- moving between comments ----

// jumpComment goes to the next or previous comment: here, or in the next file
// of the screen that has one.
func (m *model) jumpComment(dir int) tea.Cmd {
	c, cur := m.diffCards(), m.dcur
	if m.commentsOnPreview() {
		c, cur = m.previewCards(), m.pv.cur
	}
	if !m.paneFocused() {
		cur = -1 // comments on the whole file are in view already
	}
	if row, ok := nextRow(noteRows(c), cur, dir); ok {
		return m.showNote(row)
	}
	switch m.mode {
	case modeChanges:
		for i := m.ccur + dir; i >= 0 && i < len(m.rows); i += dir {
			r := m.rows[i]
			line, ok := m.firstNote(r.repo, r.file.Path)
			if !r.isFile() || !ok {
				continue
			}
			m.ccur = i
			m.fixFileCursor(dir)
			m.focusDiff = false
			if m.changesPreview {
				cmd := m.selectionChanged()
				if line > 0 {
					m.focusDiff, m.pv.pendingL = true, line
				}
				return cmd
			}
			return m.selectAndLand(func(m *model) tea.Cmd {
				from := -1
				if dir < 0 {
					from = m.diffLen()
				}
				if row, ok := nextRow(noteRows(m.diffCards()), from, dir); ok {
					return m.showNote(row)
				}
				return nil
			})
		}
	case modeFiles:
		var paths []string
		for _, n := range m.rev.Notes() {
			if p, _ := n.Place(); n.Repo == m.fs.root && !slices.Contains(paths, p) {
				if _, err := os.Stat(filepath.Join(n.Repo, filepath.FromSlash(p))); err == nil {
					paths = append(paths, p)
				}
			}
		}
		slices.Sort(paths)
		if dir < 0 {
			slices.Reverse(paths)
		}
		here := m.currentFile()
		for _, p := range paths {
			if strings.Compare(p, here)*dir > 0 {
				line, _ := m.firstNote(m.fs.root, p)
				return m.openFiles(m.fs.root, m.fs.isGit, p, line, line > 0)
			}
		}
	}
	m.flash = "no more comments this way"
	return nil
}

// noteRows are the rows with a comment under them, in order.
func noteRows(c cards) []int {
	var rows []int
	for r := range c.notes {
		if r >= 0 {
			rows = append(rows, r)
		}
	}
	slices.Sort(rows)
	return rows
}

// firstNote is the line of the topmost comment on a file (0: on all of it).
func (m *model) firstNote(repo, path string) (line int, ok bool) {
	for _, n := range m.rev.Notes() {
		if p, l := n.Place(); n.Repo == repo && p == path && path != "" && (!ok || l < line) {
			line, ok = l, true
		}
	}
	return line, ok
}

// showNote puts the cursor on row of the diff or preview, and the focus there.
func (m *model) showNote(row int) tea.Cmd {
	if !m.commentsOnPreview() && m.mode != modeFiles {
		return m.showRow(row)
	}
	switch m.mode {
	case modeFiles:
		m.fs.focusPreview = true
	case modeSearch:
		m.sr.focusRight = true
	default:
		m.focusDiff = true
	}
	if m.commentsOnPreview() {
		m.pv.follow = false
		m.pv.moveCursor(row, m.diffRows())
		return m.blameLater()
	}
	m.moveCursor(row)
	return m.blameLater()
}
