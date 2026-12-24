package diffview

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mattn/go-runewidth"

	"github.com/liliumapps/hop/internal/theme"
)

// Mode is the diff layout.
type Mode int

const (
	Inline Mode = iota
	Split
	File // a whole new (or deleted) file shown as the file itself
)

type rowKind uint8

const (
	rowHunk rowKind = iota
	rowLine
	rowMeta
	rowTitle // commit subject in a commit header
	rowFile  // file header in a multi-file diff
)

// row is one screen line. Inline rows use left only; split rows pair the old
// line (left) with the new line (right), either of which may be nil.
type row struct {
	kind        rowKind
	left, right *Line
	hunk        int
	text        string
	file        int // index into View.paths
}

// FileRowInfo describes a file header row inside a multi-file diff view.
type FileRowInfo struct {
	Path    string
	Row     int
	Added   int
	Removed int
}

// View is a diff laid out in a mode, ready to draw a row at a time.
type View struct {
	mode     Mode
	rows     []row
	hunks    []int // row index of each hunk header
	fileRows []FileRowInfo
	numW     int
	diff     *Diff
	paths    []string
	removed  bool // File mode shows a deleted file

	// Cursor is the highlighted row, or -1 for none.
	Cursor int
	// SelStart and SelEnd define an inclusive visual selection range (-1 = none).
	SelStart int
	SelEnd   int
	// Done marks reviewed hunks of a single-file view, by hunk index.
	Done []bool
}

// TextAt returns the text of row i (the new side when a split row has both)
// and its line number in the new file (old file for removed lines).
func (v *View) TextAt(i int) (text string, line int) {
	if i < 0 || i >= len(v.rows) {
		return "", 0
	}
	r := v.rows[i]
	if r.kind != rowLine {
		return r.text, 0
	}
	l := r.left
	if r.right != nil {
		l = r.right
	}
	if l.Kind == Del {
		return l.Text, l.Old
	}
	return l.Text, l.New
}

// CodeAt is the text of row i as it is in the file, tabs included; ok is
// false on a header.
func (v *View) CodeAt(i int) (text string, ok bool) {
	if i < 0 || i >= len(v.rows) || v.rows[i].kind != rowLine {
		return "", false
	}
	if r := v.rows[i]; r.right != nil {
		return r.right.raw, true
	}
	return v.rows[i].left.raw, true
}

// Mode is the layout actually used (File for whole new or deleted files).
func (v *View) Mode() Mode { return v.mode }

// FileDiff is one file of a multi-file patch.
type FileDiff struct {
	Path string
	Diff *Diff
}

// ParseFiles splits a plain multi-file patch (git show, stash show, a range
// diff) into files.
func ParseFiles(raw string) []FileDiff {
	var out []FileDiff
	var cur []string
	flush := func() {
		if len(cur) == 0 {
			return
		}
		text := strings.Join(cur, "\n")
		out = append(out, FileDiff{Path: patchPath(cur), Diff: Parse(text)})
		cur = nil
	}
	for _, l := range strings.Split(raw, "\n") {
		if strings.HasPrefix(l, "diff --git ") {
			flush()
		}
		cur = append(cur, l)
	}
	flush()
	if len(out) > 0 && len(out[0].Diff.Hunks) == 0 && len(out[0].Diff.Meta) == 0 {
		out = out[1:] // text before the first file
	}
	return out
}

func patchPath(lines []string) string {
	minus := ""
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "+++ b/"):
			return strings.TrimPrefix(l, "+++ b/")
		case strings.HasPrefix(l, "--- a/"):
			minus = strings.TrimPrefix(l, "--- a/")
		case strings.HasPrefix(l, "@@"):
			if minus != "" {
				return minus
			}
		}
	}
	if minus != "" {
		return minus
	}
	if len(lines) > 0 {
		if f := strings.Fields(lines[0]); len(f) >= 4 {
			return strings.TrimPrefix(f[3], "b/")
		}
	}
	return ""
}

// LayoutFiles lays out several files with a header row each, after optional
// header lines (a commit's subject first, then its details).
func LayoutFiles(files []FileDiff, mode Mode, header []string) *View {
	v := &View{mode: mode, Cursor: -1, SelStart: -1, SelEnd: -1, numW: 3}
	for _, f := range files {
		v.numW = max(v.numW, len(strconv.Itoa(f.Diff.MaxLine)))
		v.paths = append(v.paths, f.Path)
	}
	for i, h := range header {
		k := rowMeta
		if i == 0 {
			k = rowTitle
		}
		v.rows = append(v.rows, row{kind: k, text: h})
	}
	if len(header) > 0 {
		v.rows = append(v.rows, row{kind: rowMeta})
	}
	for fi, f := range files {
		v.fileRows = append(v.fileRows, FileRowInfo{
			Path:    f.Path,
			Row:     len(v.rows),
			Added:   f.Diff.Added,
			Removed: f.Diff.Removed,
		})
		v.rows = append(v.rows, row{kind: rowFile, file: fi,
			text: fmt.Sprintf("%s  +%d −%d", f.Path, f.Diff.Added, f.Diff.Removed)})
		sub := f.Diff.layout(mode, false)
		first := len(v.hunks)
		for _, h := range sub.hunks {
			v.hunks = append(v.hunks, h+len(v.rows))
		}
		for _, r := range sub.rows {
			r.file = fi
			r.hunk += first
			v.rows = append(v.rows, r)
		}
	}
	return v
}

// Paths returns the files of a multi-file view.
func (v *View) Paths() []string { return v.paths }

// FileRows returns each file header row in a multi-file diff view.
func (v *View) FileRows() []FileRowInfo { return v.fileRows }

// NextFileRow returns the row index of the next (dir > 0) or previous (dir < 0)
// file header relative to cur, or -1 if none.
func (v *View) NextFileRow(cur, dir int) int {
	if len(v.fileRows) == 0 {
		return -1
	}
	if dir > 0 {
		for _, f := range v.fileRows {
			if f.Row > cur {
				return f.Row
			}
		}
		return -1
	}
	for i := len(v.fileRows) - 1; i >= 0; i-- {
		if v.fileRows[i].Row < cur {
			return v.fileRows[i].Row
		}
	}
	return -1
}

// FileAt returns the file shown at row i of a multi-file view ("" for a
// single-file view).
func (v *View) FileAt(i int) string {
	if i < 0 || i >= len(v.rows) || len(v.paths) == 0 {
		return ""
	}
	return v.paths[v.rows[i].file]
}

// Layout lays the diff out inline or side by side.
func (d *Diff) Layout(mode Mode) *View { return d.layout(mode, true) }

func (d *Diff) layout(mode Mode, allowFile bool) *View {
	v := &View{mode: mode, diff: d, numW: max(3, len(strconv.Itoa(d.MaxLine))), Cursor: -1, SelStart: -1, SelEnd: -1}
	for _, m := range d.Meta {
		v.rows = append(v.rows, row{kind: rowMeta, text: m})
	}
	if added, removed := d.Whole(); allowFile && (added || removed) {
		v.mode = File
		v.removed = removed
		v.rows = v.rows[:0] // "new file mode" lines add nothing here
		for i := range d.Hunks[0].Lines {
			v.rows = append(v.rows, row{kind: rowLine, left: &d.Hunks[0].Lines[i]})
		}
		return v
	}
	for hi := range d.Hunks {
		h := &d.Hunks[hi]
		v.hunks = append(v.hunks, len(v.rows))
		v.rows = append(v.rows, row{kind: rowHunk, hunk: hi, text: h.Title()})
		if mode == Inline {
			for i := range h.Lines {
				v.rows = append(v.rows, row{kind: rowLine, left: &h.Lines[i], hunk: hi})
			}
			continue
		}
		for i := 0; i < len(h.Lines); {
			l := &h.Lines[i]
			if l.Kind == Context {
				v.rows = append(v.rows, row{kind: rowLine, left: l, right: l, hunk: hi})
				i++
				continue
			}
			var dels, adds []*Line
			for i < len(h.Lines) && h.Lines[i].Kind == Del {
				dels = append(dels, &h.Lines[i])
				i++
			}
			for i < len(h.Lines) && h.Lines[i].Kind == Add {
				adds = append(adds, &h.Lines[i])
				i++
			}
			for k := 0; k < max(len(dels), len(adds)); k++ {
				r := row{kind: rowLine, hunk: hi}
				if k < len(dels) {
					r.left = dels[k]
				}
				if k < len(adds) {
					r.right = adds[k]
				}
				v.rows = append(v.rows, r)
			}
		}
	}
	return v
}

// Len is the number of rows.
func (v *View) Len() int { return len(v.rows) }

// Hunks returns the row index of each hunk header.
func (v *View) Hunks() []int { return v.hunks }

// HunkAt returns the index of the hunk shown at row i (counting across files).
func (v *View) HunkAt(i int) int {
	k := 0
	for j, h := range v.hunks {
		if h <= i {
			k = j
		}
	}
	return k
}

// LineAt returns the new-file line number at or after row i, for opening an
// editor where the user is looking.
func (v *View) LineAt(i int) int {
	for ; i >= 0 && i < len(v.rows); i++ {
		r := v.rows[i]
		for _, l := range []*Line{r.right, r.left} {
			if l != nil && l.New > 0 {
				return l.New
			}
		}
	}
	return 1
}

// ---- colours ----

// rgb is "no colour" (the terminal's own) when ok is false.
var cDefault = rgb{}

var (
	cGutter, cAddBg, cDelBg, cAddEmph, cDelEmph, cAddMark, cDelMark rgb
	cHunkFg, cHunkBg, cEmptyBg, cMetaFg, cSplitBar, cFileBg         rgb
	cFileFg, cCursor, cCursorFg, cCursorLn, cTitle, cDone           rgb
)

func init() { UseTheme() }

// UseTheme takes the diff colours from the active theme.
func UseTheme() {
	hex := func(h string) rgb {
		r, g, b := theme.RGB(h)
		return rgb{r, g, b, true}
	}
	p := theme.P()
	cGutter, cAddBg, cDelBg = hex(p.Gutter), hex(p.AddBg), hex(p.DelBg)
	cAddEmph, cDelEmph = hex(p.AddEmph), hex(p.DelEmph)
	cAddMark, cDelMark = hex(p.Green), hex(p.Red)
	cHunkFg, cHunkBg = hex(p.HunkFg), hex(p.HunkBg)
	cEmptyBg, cMetaFg, cSplitBar = hex(p.Empty), hex(p.Meta), hex(p.Border)
	cFileBg, cFileFg = hex(p.FileBg), hex(p.FileFg)
	cCursor, cCursorFg, cCursorLn = hex(p.SelBg), hex(p.SelFg), hex(p.CursorLine)
	cTitle, cDone = hex(p.Text), hex(p.Green)
}

// lift sets a line background apart for the cursor row: brighter on dark
// themes, deeper on light ones.
func lift(c rgb) rgb {
	if !c.ok {
		return cCursorLn
	}
	d := 22
	if !theme.P().Dark {
		d = -18
	}
	up := func(v uint8) uint8 { return uint8(max(0, min(255, int(v)+d))) }
	return rgb{up(c.r), up(c.g), up(c.b), true}
}

func fg(c rgb) string {
	if !c.ok {
		return "\x1b[39m"
	}
	return fmt.Sprintf("\x1b[38;2;%d;%d;%dm", c.r, c.g, c.b)
}

func bg(c rgb) string {
	if !c.ok {
		return "\x1b[49m"
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", c.r, c.g, c.b)
}

const reset = "\x1b[0m"

// Render draws row i into exactly width columns, scrolled xoff columns right.
func (v *View) Render(i, width, xoff int) string {
	if i < 0 || i >= len(v.rows) || width <= 0 {
		return strings.Repeat(" ", max(0, width))
	}
	r := v.rows[i]
	sel := i == v.Cursor
	if !sel && v.SelStart >= 0 {
		lo, hi := v.SelStart, v.SelEnd
		if lo > hi {
			lo, hi = hi, lo
		}
		sel = i >= lo && i <= hi
	}
	switch r.kind {
	case rowTitle:
		b, f := cDefault, cTitle
		if sel {
			b, f = cCursor, cCursorFg
		}
		return bg(b) + "\x1b[1m" + fg(f) + cell(" "+r.text, width) + reset
	case rowFile:
		b, f := cFileBg, cFileFg
		if sel {
			b, f = cCursor, cCursorFg
		}
		return bg(b) + "\x1b[1m" + fg(f) + cell(" ▸ "+r.text, width) + reset
	case rowHunk, rowMeta:
		b, f := cHunkBg, cHunkFg
		if r.kind == rowMeta {
			b, f = cDefault, cMetaFg
		}
		if sel {
			b, f = cCursor, cCursorFg
		}
		if r.kind == rowHunk && r.hunk < len(v.Done) && v.Done[r.hunk] {
			const mark = " ✓ reviewed "
			w := runewidth.StringWidth(mark)
			if width > w+8 {
				df := cDone
				if sel {
					df = cCursorFg
				}
				return bg(b) + fg(f) + cell(" "+r.text, width-w) + fg(df) + mark + reset
			}
		}
		return bg(b) + fg(f) + cell(" "+r.text, width) + reset
	}
	switch v.mode {
	case Inline:
		return v.side(r.left, width, xoff, true, sel)
	case File:
		return v.file(r.left, width, xoff, sel)
	}
	lw := (width - 2) / 2
	rw := width - 2 - lw
	return v.side(r.left, lw, xoff, false, sel) + fg(cSplitBar) + "│ " + reset + v.side(r.right, rw, xoff, false, sel)
}

// file draws a line of a whole new or deleted file: number, a coloured bar,
// and the highlighted text on the normal background.
func (v *View) file(l *Line, width, xoff int, sel bool) string {
	n, bar := l.New, cAddMark
	if v.removed {
		n, bar = l.Old, cDelMark
	}
	gutter := fmt.Sprintf("%*d ", v.numW, n)
	gw := v.numW + 3
	gBg, gFg, lineBg := cDefault, cGutter, cDefault
	if sel {
		gBg, gFg, lineBg = cCursor, cCursorFg, cCursorLn
	}
	if width <= gw {
		return bg(gBg) + fg(gFg) + cell(gutter, width) + reset
	}
	return bg(gBg) + fg(gFg) + gutter + bg(lineBg) + fg(bar) + "▎ " + content(l, lineBg, lineBg, xoff, width-gw) + reset
}

// side draws one line with its gutter: both line numbers inline, one in split.
func (v *View) side(l *Line, width, xoff int, inline, sel bool) string {
	gw := v.numW + 1
	if inline {
		gw = 2*v.numW + 2
	}
	if l == nil {
		b := cEmptyBg
		if sel {
			b = cCursorLn
		}
		return bg(b) + strings.Repeat(" ", max(0, width)) + reset
	}
	lineBg, emphBg, mark, markFg := cDefault, cDefault, " ", cGutter
	switch l.Kind {
	case Add:
		lineBg, emphBg, mark, markFg = cAddBg, cAddEmph, "+", cAddMark
	case Del:
		lineBg, emphBg, mark, markFg = cDelBg, cDelEmph, "-", cDelMark
	}
	num := func(n int) string {
		if n == 0 {
			return strings.Repeat(" ", v.numW)
		}
		return fmt.Sprintf("%*d", v.numW, n)
	}
	var gutter string
	switch {
	case inline:
		gutter = num(l.Old) + " " + num(l.New) + " "
	case l.Kind == Del:
		gutter = num(l.Old) + " "
	default:
		gutter = num(l.New) + " "
	}
	gBg, gFg := lineBg, cGutter
	if sel {
		gBg, gFg = cCursor, cCursorFg
		lineBg, emphBg = lift(lineBg), lift(emphBg)
	}
	if width <= gw+1 {
		return bg(gBg) + fg(gFg) + cell(gutter, width) + reset
	}
	var b strings.Builder
	b.WriteString(bg(gBg) + fg(gFg) + gutter + bg(lineBg) + fg(markFg) + mark)
	b.WriteString(content(l, lineBg, emphBg, xoff, width-gw-1))
	b.WriteString(reset)
	return b.String()
}

// content draws a line's text with syntax colours and change marks, skipping
// xoff columns and filling exactly w columns.
func content(l *Line, lineBg, emphBg rgb, xoff, w int) string {
	spans := l.spans
	if spans == nil {
		spans = []span{{text: l.Text}}
	}
	var b strings.Builder
	col, pos := 0, 0
	curFg, curBg, curBold := rgb{r: 1}, rgb{r: 1}, false
	set := func(f, k rgb, bold bool) {
		if bold != curBold {
			if bold {
				b.WriteString("\x1b[1m")
			} else {
				b.WriteString("\x1b[22m")
			}
			curBold = bold
		}
		if f != curFg {
			b.WriteString(fg(f))
			curFg = f
		}
		if k != curBg {
			b.WriteString(bg(k))
			curBg = k
		}
	}
	ei := 0
	inEmph := func(p int) bool {
		for ei < len(l.emph) && l.emph[ei][1] <= p {
			ei++
		}
		return ei < len(l.emph) && l.emph[ei][0] <= p
	}
	done := false
	for _, sp := range spans {
		if done {
			break
		}
		for _, ch := range sp.text {
			cw := runewidth.RuneWidth(ch)
			k := lineBg
			if inEmph(pos) {
				k = emphBg
			}
			pos += len(string(ch))
			if col+cw <= xoff {
				col += cw
				continue
			}
			if col < xoff { // a wide rune cut by the scroll edge
				col += cw
				set(cDefault, k, false)
				b.WriteString(strings.Repeat(" ", col-xoff))
				continue
			}
			if col-xoff+cw > w {
				done = true
				break
			}
			set(sp.fg, k, sp.bold)
			b.WriteRune(ch)
			col += cw
		}
	}
	if used := max(0, col-xoff); used < w {
		set(cDefault, lineBg, false)
		b.WriteString(strings.Repeat(" ", w-used))
	}
	if curBold {
		b.WriteString("\x1b[22m")
	}
	return b.String()
}

// cell truncates or pads plain text to exactly w columns.
func cell(s string, w int) string {
	s = runewidth.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-runewidth.StringWidth(s)))
}

// KindAt returns the kind of the line at row i (Context for non-line rows);
// for split rows, the new side's kind when present.
func (v *View) KindAt(i int) Kind {
	if i < 0 || i >= len(v.rows) || v.rows[i].kind != rowLine {
		return Context
	}
	r := v.rows[i]
	if r.right != nil {
		return r.right.Kind
	}
	return r.left.Kind
}

// Snippet returns the code in rows lo..hi, without headers, and the lines it
// spans in the new file (in the old one when it only removes). When the rows
// hold changes, patch is true and each line starts with "+", "-" or a space;
// a whole new file is returned as plain code.
func (v *View) Snippet(lo, hi int) (text string, first, last int, patch bool) {
	var lines []*Line
	var adds []*Line // the right side of a run of changes, written after its left side
	flush := func() {
		lines = append(lines, adds...)
		adds = nil
	}
	for i := max(0, lo); i <= hi && i < len(v.rows); i++ {
		r := v.rows[i]
		if r.kind != rowLine {
			flush()
			continue
		}
		l := r.left
		if l == nil {
			l = r.right
		}
		switch l.Kind {
		case Context:
			flush()
			lines = append(lines, l)
		case Add:
			adds = append(adds, l)
		default:
			lines = append(lines, l)
			if r.right != nil && r.right != l {
				adds = append(adds, r.right)
			}
		}
	}
	flush()

	oldFirst, oldLast := 0, 0
	for _, l := range lines {
		if l.Kind == Del || (l.Kind == Add && v.mode != File) {
			patch = true
		}
		if l.New > 0 {
			if first == 0 {
				first = l.New
			}
			last = l.New
		}
		if l.Old > 0 {
			if oldFirst == 0 {
				oldFirst = l.Old
			}
			oldLast = l.Old
		}
	}
	if first == 0 {
		first, last = oldFirst, oldLast
	}
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.raw
		if patch {
			out[i] = map[Kind]string{Context: " ", Add: "+", Del: "-"}[l.Kind] + l.raw
		}
	}
	return strings.Join(out, "\n"), first, last, patch
}

// Selection returns the lines shown in rows lo..hi of a single-file view as
// hunk index -> line indexes, for staging just those lines.
func (v *View) Selection(lo, hi int) map[int]map[int]bool {
	out := map[int]map[int]bool{}
	if v.diff == nil {
		return out
	}
	for i := max(0, lo); i <= hi && i < len(v.rows); i++ {
		r := v.rows[i]
		if r.kind != rowLine || r.hunk >= len(v.diff.Hunks) {
			continue
		}
		ls := v.diff.Hunks[r.hunk].Lines
		for k := range ls {
			if ls[k].Kind != Context && (&ls[k] == r.left || &ls[k] == r.right) {
				if out[r.hunk] == nil {
					out[r.hunk] = map[int]bool{}
				}
				out[r.hunk][k] = true
			}
		}
	}
	return out
}

// Find returns the row nearest to near showing the given line text and kind,
// or -1. It puts the cursor back after a diff is reloaded.
func (v *View) Find(text string, k Kind, near int) int {
	best := -1
	for i := range v.rows {
		if t, _ := v.TextAt(i); t != text || v.KindAt(i) != k {
			continue
		}
		if best < 0 || abs(i-near) < abs(best-near) {
			best = i
		}
	}
	return best
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Where RowFor puts what has no row of its own.
const (
	Above    = -1 // before the first row
	NotShown = -2
)

// movedBy is how far from its old line number a line is still recognized.
const movedBy = 50

// RowFor finds the row of a line of path, by its text first since edits move
// lines: the row nearest to line (in the old file when old) that reads code.
// Line 0 without code is the file itself. A line that a single-file view leaves
// out goes where it would be; a view of several files doesn't show it.
func (v *View) RowFor(path string, line int, old bool, code string) int {
	first, end, top := 0, len(v.rows), Above
	if len(v.paths) > 0 {
		first = -1
		for i, f := range v.fileRows {
			if f.Path != path {
				continue
			}
			first, top = f.Row, f.Row
			if i+1 < len(v.fileRows) {
				end = v.fileRows[i+1].Row
			}
			break
		}
		if first < 0 {
			return NotShown
		}
	}
	code = strings.TrimSpace(code)
	if line == 0 && code == "" {
		return top
	}
	same, at, before := NotShown, NotShown, top
	best := 0
	for i := first; i < end; i++ {
		r := v.rows[i]
		if r.kind != rowLine {
			continue
		}
		for _, l := range []*Line{r.left, r.right} {
			if l == nil {
				continue
			}
			n := l.New
			if old {
				n = l.Old
			}
			if n == 0 {
				continue
			}
			d := abs(n - line)
			if code != "" && strings.TrimSpace(l.raw) == code && (d <= movedBy || line == 0) && (same < 0 || d < best) {
				same, best = i, d
			}
			if n == line {
				at = i
			}
			if n < line {
				before = i
			}
		}
	}
	switch {
	case same >= 0:
		return same
	case len(v.paths) > 0 && (code != "" || at < 0):
		return NotShown // another version of the file
	case at >= 0:
		return at
	}
	return before
}

// HunkRows is the first and last line of the hunk whose header is row i.
func (v *View) HunkRows(i int) (first, last int, ok bool) {
	if i < 0 || i >= len(v.rows) || v.rows[i].kind != rowHunk {
		return 0, 0, false
	}
	last = i
	for last+1 < len(v.rows) && v.rows[last+1].kind == rowLine {
		last++
	}
	return i + 1, last, last > i
}
