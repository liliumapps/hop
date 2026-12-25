package tui

import (
	"path"
	"slices"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/git"
)

// The files of the selected commit or comparison, as a tree below the log. It
// is an index of the diff: a file selected here scrolls the diff to it, and
// scrolling the diff moves the selection here.

// fileTreeMinBody is the body height below which the log keeps all its rows.
const fileTreeMinBody = 14

type fileTree struct {
	focused bool // keys go to the tree, while the diff has no focus
	row     string
	root    []*pathNode
	folded  map[string]bool
	rows    []pathRow
	cur     int
	off     int
}

type pathNode struct {
	name, path string
	file       int // index in the diff's files, -1 for a folder
	kids       []*pathNode
	stat       git.LineStat
}

type pathRow struct {
	*pathNode
	depth int
}

func (n *pathNode) dir() bool { return n.file < 0 }

// newFileNodes keeps the order of the diff, so that reading the diff moves
// down the tree. A folder that holds only a folder shares its row.
func newFileNodes(files []diffview.FileDiff) []*pathNode {
	root := &pathNode{file: -1}
	for i, f := range files {
		if f.Path == "" {
			continue
		}
		st := git.LineStat{Added: f.Diff.Added, Removed: f.Diff.Removed}
		at := root
		parts := strings.Split(f.Path, "/")
		for d, name := range parts {
			n := &pathNode{name: name, path: strings.Join(parts[:d+1], "/"), file: -1}
			if d == len(parts)-1 {
				n.file = i
			}
			if k := len(at.kids) - 1; k >= 0 && n.dir() && at.kids[k].dir() && at.kids[k].name == name {
				n = at.kids[k] // paths are sorted, so a folder's files are together
			} else {
				at.kids = append(at.kids, n)
			}
			n.stat.Added, n.stat.Removed = n.stat.Added+st.Added, n.stat.Removed+st.Removed
			at = n
		}
	}
	joinFolders(root)
	return root.kids
}

func joinFolders(n *pathNode) {
	for i, k := range n.kids {
		for k.dir() && len(k.kids) == 1 && k.kids[0].dir() {
			only := k.kids[0]
			only.name = k.name + "/" + only.name
			k = only
		}
		n.kids[i] = k
		joinFolders(k)
	}
}

func (t *fileTree) layout() {
	at := ""
	if t.cur < len(t.rows) {
		at = t.rows[t.cur].path
	}
	t.rows = t.rows[:0]
	var add func(ns []*pathNode, depth int)
	add = func(ns []*pathNode, depth int) {
		for _, n := range ns {
			t.rows = append(t.rows, pathRow{n, depth})
			if !t.folded[n.path] {
				add(n.kids, depth+1)
			}
		}
	}
	add(t.root, 0)
	if i := slices.IndexFunc(t.rows, func(r pathRow) bool { return r.path == at }); i >= 0 {
		t.cur = i
	}
	t.cur = max(0, min(t.cur, len(t.rows)-1))
}

// readFileTree follows a new diff.
func (m *model) readFileTree() {
	t := &m.ft
	if t.row != m.shownRow {
		*t = fileTree{focused: t.focused, row: m.shownRow, folded: map[string]bool{}}
	}
	t.root = newFileNodes(m.dfiles)
	t.layout()
}

// fileTreeHeight is how many rows the tree takes, with its two header rows:
// always half the body, so that nothing moves as the selection does. It is 0
// when hidden.
func (m *model) fileTreeHeight() int {
	h := m.bodyHeight()
	if m.mode != modeLog || m.hideSide || h < fileTreeMinBody || len(m.rows) == 0 {
		return 0
	}
	return h / 2
}

// fileTreeTop is the tree's first row in the body.
func (m *model) fileTreeTop() int { return m.bodyHeight() - m.fileTreeHeight() }

// hasFileTree is whether the tree is on screen with files in it.
func (m *model) hasFileTree() bool {
	return m.fileTreeHeight() > 0 && len(m.dfiles) > 0 && len(m.ft.rows) > 0
}

func (m *model) treeFocused() bool {
	return m.ft.focused && !m.focusDiff && m.hasFileTree()
}

// listFocused is whether keys go to the list of files or commits.
func (m *model) listFocused() bool { return !m.focusDiff && !m.treeFocused() }

// syncFileTree selects the file under the diff cursor, or its closest folder
// on screen when that is folded.
func (m *model) syncFileTree() {
	t := &m.ft
	if m.dv == nil || len(t.rows) == 0 {
		return
	}
	if !m.treeFocused() || !t.rows[t.cur].dir() {
		p := m.dv.FileAt(m.dcur)
		for i, r := range t.rows {
			if r.path == p || r.dir() && t.folded[r.path] && strings.HasPrefix(p, r.path+"/") {
				t.cur = i
				break
			}
		}
	}
	h := max(1, m.fileTreeHeight()-2)
	if t.cur < t.off {
		t.off = t.cur
	}
	if t.cur >= t.off+h {
		t.off = t.cur - h + 1
	}
	t.off = max(0, min(t.off, len(t.rows)-h))
}

// selectTreeRow selects row i and scrolls the diff to its file, or to the
// first file of a folder.
func (m *model) selectTreeRow(i int) tea.Cmd {
	t := &m.ft
	t.cur = max(0, min(i, len(t.rows)-1))
	n := t.rows[t.cur].pathNode
	for n.dir() {
		n = n.kids[0]
	}
	if m.dv == nil || n.file >= len(m.dv.FileRows()) {
		return nil
	}
	at := m.dv.FileRows()[n.file].Row
	m.dsel = -1
	m.scrollTo(at)
	m.moveCursor(at)
	return nil
}

func (m *model) focusTree() {
	m.focusDiff, m.dsel = false, -1
	m.ft.focused = true
	m.ft.cur = 0
	for i, r := range m.ft.rows { // not the folder it may have been on
		if !r.dir() {
			m.ft.cur = i
			break
		}
	}
	m.syncFileTree()
}

func (m *model) foldTree(fold bool) {
	t := &m.ft
	t.folded[t.rows[t.cur].path] = fold
	t.layout()
}

// updateFileTree handles the keys that move in the tree.
func (m *model) updateFileTree(key string) (cmd tea.Cmd, handled bool) {
	m.syncFileTree()
	t := &m.ft
	r := t.rows[t.cur]
	page := max(1, m.fileTreeHeight()-3)
	switch key {
	case "up", "k":
		return m.selectTreeRow(t.cur - 1), true
	case "down", "j":
		return m.selectTreeRow(t.cur + 1), true
	case "pgup", "ctrl+u":
		return m.selectTreeRow(t.cur - page), true
	case "pgdown", "ctrl+d":
		return m.selectTreeRow(t.cur + page), true
	case "home":
		return m.selectTreeRow(0), true
	case "end", "G":
		return m.selectTreeRow(len(t.rows) - 1), true
	case "enter":
		if r.dir() {
			m.foldTree(!t.folded[r.path])
			return nil, true
		}
		m.focusDiff = true
		return m.blameLater(), true
	case "right", "l":
		if !r.dir() {
			m.focusDiff = true
			return m.blameLater(), true
		}
		m.foldTree(false)
		return nil, true
	case "left", "h":
		if r.dir() && !t.folded[r.path] {
			m.foldTree(true)
			return nil, true
		}
		for i := t.cur - 1; i >= 0; i-- {
			if t.rows[i].depth < r.depth {
				return m.selectTreeRow(i), true
			}
		}
		t.focused = false
		return nil, true
	}
	return nil, false
}

// wheelFileTree steps over files only: without the focus the selection is
// always the file on screen.
func (m *model) wheelFileTree(dir int) tea.Cmd {
	if !m.hasFileTree() {
		return nil
	}
	m.syncFileTree()
	for i := m.ft.cur + dir; i >= 0 && i < len(m.ft.rows); i += dir {
		if !m.ft.rows[i].dir() {
			return m.selectTreeRow(i)
		}
	}
	return nil
}

// clickFileTree handles a click on the tree's row y, counted from its top.
func (m *model) clickFileTree(y int) tea.Cmd {
	if !m.hasFileTree() {
		return nil
	}
	m.focusTree()
	i := m.ft.off + y - 2
	if y < 2 || i >= len(m.ft.rows) {
		return nil
	}
	cmd := m.selectTreeRow(i)
	if r := m.ft.rows[m.ft.cur]; r.dir() {
		m.foldTree(!m.ft.folded[r.path])
	}
	return cmd
}

func changeCode(d *diffview.Diff) byte {
	for _, l := range d.Meta {
		switch {
		case strings.HasPrefix(l, "new file"):
			return 'A'
		case strings.HasPrefix(l, "deleted file"):
			return 'D'
		case strings.HasPrefix(l, "rename "):
			return 'R'
		}
	}
	return 'M'
}

// fileTreePane draws the tree w columns wide.
func (m *model) fileTreePane(w int) []string {
	h := m.fileTreeHeight()
	if h == 0 {
		return nil
	}
	rule := fit("  "+sDivider.Render(strings.Repeat("─", max(0, w-3))), w)
	if !m.hasFileTree() {
		return []string{rule, fit(sideHeaderStyle(false).Render("  FILES")+sDim.Render("  0"), w)}
	}
	m.syncFileTree()
	t := &m.ft
	focused := m.treeFocused()
	var sum git.LineStat
	for _, n := range t.root {
		sum.Added, sum.Removed = sum.Added+n.stat.Added, sum.Removed+n.stat.Removed
	}
	head := sideHeaderStyle(focused).Render("  FILES") + sDim.Render("  "+strconv.Itoa(len(m.dfiles)))
	out := []string{rule, joinEnds(head, renderSegs(statText(sum)), w)}
	vis := h - 2
	cw := w
	bar := len(t.rows) > vis && w > 12
	if bar {
		cw -= 2
	}
	for i := t.off; i < min(len(t.rows), t.off+vis); i++ {
		r := t.rows[i]
		sel := i == t.cur
		segs := []seg{rowCursor(sel, focused)}
		left := []seg{{strings.Repeat("  ", min(r.depth, 8)), plain}}
		var right []seg
		if r.dir() {
			glyph := "▾ "
			if t.folded[r.path] {
				glyph, right = "▸ ", statText(r.stat)
			}
			left = append(left, seg{glyph, sDim}, seg{r.name, sOrange})
		} else {
			code := changeCode(m.dfiles[r.file].Diff)
			left = append(left, seg{string(code) + " ", statusStyle(code)}, seg{path.Base(r.name), plain})
			right = statText(r.stat)
		}
		room := max(1, cw-4-segsWidth(right))
		segs = append(segs, padSegs(left, room)...)
		segs = append(append(append(segs, seg{" ", plain}), right...), seg{" ", plain})
		s := styledLine(cw, rowHL(sel, focused), segs...)
		if bar {
			s += " " + scrollThumbCell(i-t.off, vis, t.off, len(t.rows))
		}
		out = append(out, s)
	}
	return out
}

// logSidebar is the log with the file tree below it.
func (m *model) logSidebar(w, h int) []string {
	files := m.fileTreePane(w)
	if len(files) == 0 {
		return m.fileList(w, h)
	}
	top := m.fileTreeTop()
	out := m.fileList(w, top)
	for len(out) < top {
		out = append(out, "")
	}
	return append(out[:top], files...)
}
