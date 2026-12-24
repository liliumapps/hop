// Package preview renders files for hop's terminal preview pane with
// type-specific renderers (Glamour for Markdown, Chroma for code, structured
// views for JSON/JSONL/CSV/logs, half-block images, archives, PDF, SQLite,
// binary info/hex, and custom shell rules).
package preview

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/theme"
)

// MaxTextBytes caps how much of a text file is read into the previewer.
const MaxTextBytes = 2 << 20 // 2 MiB

// Rule is a user-configured external preview command ([[preview]] in config.toml).
type Rule struct {
	Match string
	Run   string
}

// Options control how a file is rendered.
type Options struct {
	Width  int
	Height int
	Raw    bool // bypass rich renderers and show raw text / hex
	Wrap   bool // soft-wrap long lines in code/text mode
	Rules  []Rule
}

// Line is one display row of a rendered Document.
type Line struct {
	Rendered string // ANSI-styled line content
	Plain    string // ANSI-stripped text for search and copy
	LineNo   int    // 1-based source file line number (0 for rendered/decorative rows)
}

// OutlineItem is a jumpable heading, section, or symbol inside a Document.
type OutlineItem struct {
	Title  string
	Depth  int // 0 = top level
	Row    int // 0-based index into Document.Lines
	LineNo int // 1-based source line number (0 if unavailable)
}

// Link is a local file reference detected in a rendered Markdown line.
type Link struct {
	Row    int
	Text   string
	Target string // relative path (without #L line anchor)
	Line   int    // optional 1-based target line number
}

// Document is the rendered preview of one file.
type Document struct {
	Path         string // relative slash-separated path
	AbsPath      string
	Kind         string // human label, e.g. "Markdown", "Go", "JSON", "CSV", "PNG"
	Meta         string // concise info for header/status, e.g. "142 lines · 4.2 KB"
	Lines        []Line
	Outline      []OutlineItem
	Links        []Link
	Rendered     bool // true when produced by a rich (non-raw) renderer
	CanToggleRaw bool // true when toggling raw mode gives a different view
	Truncated    bool
	NumWidth     int // gutter width for line numbers (0 when no line numbers)
	ModTime      time.Time
	Size         int64
	Lang         string // language tag for fenced AI code snippets (e.g. "go", "md")
}

// Render builds a preview Document for the file at absPath.
func Render(ctx context.Context, absPath, relPath string, opts Options) (*Document, error) {
	if opts.Width < 20 {
		opts.Width = 80
	}
	if opts.Height < 5 {
		opts.Height = 30
	}
	fi, err := os.Stat(absPath)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, fmt.Errorf("%s is a directory", relPath)
	}

	if relPath == "" {
		relPath = filepath.Base(absPath)
	}
	relPath = filepath.ToSlash(relPath)

	// 1. User-defined [[preview]] rules run first unless raw mode was requested.
	if !opts.Raw {
		for _, rule := range opts.Rules {
			if matchPreviewRule(rule.Match, relPath) {
				if doc, err := renderExternal(ctx, absPath, relPath, fi, rule, opts); err == nil {
					return doc, nil
				}
			}
		}
	}

	ext := strings.ToLower(path.Ext(relPath))
	base := strings.ToLower(path.Base(relPath))

	// 2. Specialized binary/container formats before generic binary sniffing.
	if !opts.Raw {
		switch {
		case isImageExt(ext):
			if doc, err := renderImage(absPath, relPath, fi, opts); err == nil {
				return doc, nil
			}
		case isArchiveName(base):
			if doc, err := renderArchive(absPath, relPath, fi); err == nil {
				return doc, nil
			}
		case ext == ".pdf":
			if doc, err := renderPDF(ctx, absPath, relPath, fi, opts); err == nil {
				return doc, nil
			}
		case ext == ".db" || ext == ".sqlite" || ext == ".sqlite3":
			if doc, err := renderSQLite(ctx, absPath, relPath, fi, opts); err == nil {
				return doc, nil
			}
		}
	}

	// 3. Read up to MaxTextBytes.
	data, truncated, err := readCapped(absPath, MaxTextBytes)
	if err != nil {
		return nil, err
	}

	// 4. Binary files get a clean metadata card + hex/ASCII dump (never raw garbage).
	if isBinary(data) {
		return renderBinary(absPath, relPath, fi, data, opts.Raw), nil
	}

	// 5. Empty text file.
	if len(data) == 0 {
		return &Document{
			Path:    relPath,
			AbsPath: absPath,
			Kind:    "Empty",
			Meta:    "0 bytes",
			Lines:   []Line{{Rendered: theme.Fg(theme.P().Dim) + "(empty file)\x1b[0m", Plain: "(empty file)"}},
			ModTime: fi.ModTime(),
			Size:    fi.Size(),
		}, nil
	}

	// 6. Specialized text renderers (unless Raw mode is requested).
	if !opts.Raw {
		switch ext {
		case ".md", ".markdown", ".mdx":
			return renderMarkdown(absPath, relPath, fi, data, truncated, opts)
		case ".json", ".jsonc":
			if doc, ok := renderJSON(absPath, relPath, fi, data, truncated, opts); ok {
				return doc, nil
			}
		case ".jsonl", ".ndjson":
			if doc, ok := renderJSONL(absPath, relPath, fi, data, truncated, opts); ok {
				return doc, nil
			}
		case ".csv", ".tsv":
			if doc, ok := renderTable(absPath, relPath, fi, data, truncated, ext == ".tsv"); ok {
				return doc, nil
			}
		case ".log":
			return renderLog(absPath, relPath, fi, data, truncated, opts), nil
		}
	}

	// 7. Code & plain text with Chroma syntax highlighting.
	doc := renderCode(absPath, relPath, fi, data, truncated, opts)
	if opts.Raw && (ext == ".md" || ext == ".markdown" || ext == ".mdx" ||
		ext == ".json" || ext == ".jsonc" || ext == ".jsonl" || ext == ".ndjson" ||
		ext == ".csv" || ext == ".tsv" || ext == ".log") {
		doc.CanToggleRaw = true
	}
	return doc, nil
}

func readCapped(absPath string, limit int64) (data []byte, truncated bool, err error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	buf := make([]byte, limit+1)
	n := 0
	for n < len(buf) {
		k, err := f.Read(buf[n:])
		n += k
		if err != nil {
			break
		}
	}
	if int64(n) > limit {
		return buf[:limit], true, nil
	}
	return buf[:n], false, nil
}

// isBinary uses Git's heuristic: NUL byte in the first 8 KiB, or invalid UTF-8
// with a high ratio of control bytes.
func isBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return true
	}
	if utf8.Valid(sample) {
		return false
	}
	// Tolerate a truncated multi-byte rune at the very end of the 8 KiB sample.
	if len(sample) > 4 && utf8.Valid(sample[:len(sample)-4]) {
		return false
	}
	ctrl := 0
	for _, b := range sample {
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			ctrl++
		}
	}
	return ctrl*10 > len(sample)
}

func matchPreviewRule(pattern, relPath string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	if strings.Contains(pattern, "/") {
		ok, _ := path.Match(pattern, relPath)
		return ok
	}
	ok, _ := path.Match(pattern, path.Base(relPath))
	return ok
}

func renderExternal(ctx context.Context, absPath, relPath string, fi os.FileInfo, rule Rule, opts Options) (*Document, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	quoted := "'" + strings.ReplaceAll(absPath, "'", `'\''`) + "'"
	cmdline := rule.Run
	cmdline = strings.ReplaceAll(cmdline, "{file}", quoted)
	cmdline = strings.ReplaceAll(cmdline, "{width}", strconv.Itoa(opts.Width))
	cmdline = strings.ReplaceAll(cmdline, "{height}", strconv.Itoa(opts.Height))

	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	cmd.Dir = filepath.Dir(absPath)
	cmd.Env = append(os.Environ(),
		"HOP_PREVIEW_FILE="+absPath,
		"HOP_PREVIEW_WIDTH="+strconv.Itoa(opts.Width),
		"HOP_PREVIEW_HEIGHT="+strconv.Itoa(opts.Height),
		"COLUMNS="+strconv.Itoa(opts.Width),
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	rawLines := strings.Split(strings.TrimRight(strings.ReplaceAll(out.String(), "\r\n", "\n"), "\n"), "\n")
	lines := make([]Line, len(rawLines))
	for i, l := range rawLines {
		l = strings.ReplaceAll(l, "\t", "    ")
		lines[i] = Line{Rendered: l, Plain: ansi.Strip(l)}
	}
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "Custom",
		Meta:         fmt.Sprintf("%s · custom preview", FormatSize(fi.Size())),
		Lines:        lines,
		Rendered:     true,
		CanToggleRaw: true,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
	}, nil
}

// Len returns the number of display rows.
func (d *Document) Len() int {
	if d == nil {
		return 0
	}
	return len(d.Lines)
}

// TextAt returns the plain text and 1-based source line number (0 if none) of row i.
func (d *Document) TextAt(i int) (text string, line int) {
	if d == nil || i < 0 || i >= len(d.Lines) {
		return "", 0
	}
	return d.Lines[i].Plain, d.Lines[i].LineNo
}

// LineAt returns the nearest valid 1-based source line number at or around row i.
func (d *Document) LineAt(i int) int {
	if d == nil || len(d.Lines) == 0 {
		return 1
	}
	i = max(0, min(i, len(d.Lines)-1))
	for j := i; j < len(d.Lines); j++ {
		if d.Lines[j].LineNo > 0 {
			return d.Lines[j].LineNo
		}
	}
	for j := i - 1; j >= 0; j-- {
		if d.Lines[j].LineNo > 0 {
			return d.Lines[j].LineNo
		}
	}
	return 1
}

// RowForLine returns the first display row whose source LineNo >= line.
func (d *Document) RowForLine(line int) int {
	if d == nil || len(d.Lines) == 0 {
		return 0
	}
	for i, l := range d.Lines {
		if l.LineNo >= line {
			return i
		}
	}
	return max(0, len(d.Lines)-1)
}

// RowFor finds the display row of a source line, by its text first since edits
// move lines: the nearest row to line that reads code. It is -1, above the
// document, when there is no such place.
func (d *Document) RowFor(line int, code string) int {
	code = strings.TrimSpace(code)
	same, at, best := -1, -1, 0
	for i, l := range d.Lines {
		if l.LineNo > 0 && l.LineNo <= line {
			at = i
		}
		dist := 0
		if l.LineNo > 0 && line > 0 {
			dist = max(l.LineNo-line, line-l.LineNo)
		}
		text := strings.TrimSpace(l.Plain)
		reads := text == code || (text != "" && d.wrapped(i+1) && strings.HasPrefix(code, text))
		if code != "" && reads && dist <= 50 && (same < 0 || dist < best) {
			same, best = i, dist
		}
	}
	if same < 0 {
		same = at
	}
	for same >= 0 && d.wrapped(same+1) {
		same++
	}
	return same
}

// wrapped is whether row i continues the source line above it.
func (d *Document) wrapped(i int) bool {
	return d.NumWidth > 0 && i > 0 && i < len(d.Lines) && d.Lines[i].LineNo == 0
}

// SourceRows widens rows lo..hi to whole source lines.
func (d *Document) SourceRows(lo, hi int) (first, last int) {
	for d.wrapped(lo) {
		lo--
	}
	for d.wrapped(hi + 1) {
		hi++
	}
	return lo, hi
}

// LinkAt returns the local link associated with row i, if any.
func (d *Document) LinkAt(i int) (Link, bool) {
	if d == nil {
		return Link{}, false
	}
	for _, lk := range d.Links {
		if lk.Row == i {
			return lk, true
		}
	}
	return Link{}, false
}

// Search returns 0-based row indices matching query (smart-case substring).
func (d *Document) Search(query string) []int {
	if d == nil || query == "" {
		return nil
	}
	lower := query == strings.ToLower(query)
	needle := query
	if lower {
		needle = strings.ToLower(query)
	}
	var hits []int
	for i, l := range d.Lines {
		hay := l.Plain
		if lower {
			hay = strings.ToLower(hay)
		}
		if strings.Contains(hay, needle) {
			hits = append(hits, i)
		}
	}
	return hits
}

// FormatRangeRef returns "path:line" or "path:start-end" for rows [lo..hi].
func (d *Document) FormatRangeRef(lo, hi int) string {
	if d == nil {
		return ""
	}
	if lo > hi {
		lo, hi = hi, lo
	}
	startLine, endLine := 0, 0
	for i := max(0, lo); i <= min(hi, len(d.Lines)-1); i++ {
		if n := d.Lines[i].LineNo; n > 0 {
			if startLine == 0 {
				startLine = n
			}
			endLine = n
		}
	}
	switch startLine {
	case 0:
		return d.Path
	case endLine:
		return fmt.Sprintf("%s:%d", d.Path, startLine)
	default:
		return fmt.Sprintf("%s:%d-%d", d.Path, startLine, endLine)
	}
}

// RangeText joins the plain text of rows [lo..hi].
func (d *Document) RangeText(lo, hi int) string {
	if d == nil || len(d.Lines) == 0 {
		return ""
	}
	if lo > hi {
		lo, hi = hi, lo
	}
	lo = max(0, lo)
	hi = min(hi, len(d.Lines)-1)
	out := make([]string, 0, hi-lo+1)
	for i := lo; i <= hi; i++ {
		out = append(out, d.Lines[i].Plain)
	}
	return strings.Join(out, "\n")
}

// FormatSnippet returns a fenced Markdown code block with file path & line range,
// ready to paste into an AI agent prompt.
func (d *Document) FormatSnippet(lo, hi int) string {
	if d == nil {
		return ""
	}
	ref := d.FormatRangeRef(lo, hi)
	body := d.RangeText(lo, hi)
	fence := "```"
	if strings.Contains(body, "```") {
		fence = "~~~~"
	}
	lang := d.Lang
	return fmt.Sprintf("`%s`\n%s%s\n%s\n%s", ref, fence, lang, body, fence)
}

// RenderState controls per-frame row rendering (cursor, visual selection, search highlight).
type RenderState struct {
	Cursor    int // -1 when pane unfocused
	SelStart  int // -1 when visual selection inactive
	SelEnd    int
	Search    string
	SearchHit bool
}

// RenderRow draws row i into exactly width columns, horizontally scrolled by xoff.
func (d *Document) RenderRow(i, width, xoff int, st RenderState) string {
	if d == nil || i < 0 || i >= len(d.Lines) || width <= 0 {
		return strings.Repeat(" ", max(0, width))
	}
	l := d.Lines[i]
	isCursor := st.Cursor >= 0 && i == st.Cursor
	inSel := false
	if st.SelStart >= 0 {
		lo, hi := st.SelStart, st.SelEnd
		if lo > hi {
			lo, hi = hi, lo
		}
		inSel = i >= lo && i <= hi
	}

	p := theme.P()
	var b strings.Builder
	var contentW int

	if d.NumWidth > 0 {
		gw := d.NumWidth + 2
		numStr := strings.Repeat(" ", d.NumWidth)
		if l.LineNo > 0 {
			numStr = fmt.Sprintf("%*d", d.NumWidth, l.LineNo)
		}
		switch {
		case isCursor:
			b.WriteString(theme.Bg(p.SelBg) + theme.Fg(p.SelFg) + numStr + " \x1b[0m ")
		case inSel:
			b.WriteString(theme.Bg(p.RangeGutterBg) + theme.Fg(p.RangeGutter) + numStr + " \x1b[0m ")
		case st.SearchHit:
			b.WriteString(theme.Bg(p.HitGutterBg) + theme.Fg(p.HitGutterFg) + numStr + " \x1b[0m ")
		default:
			b.WriteString(theme.Fg(p.Gutter) + numStr + " \x1b[0m ")
		}
		contentW = max(1, width-gw)
	} else {
		// Rendered documents (Markdown, CSV, Images) use a subtle 2-col left bar.
		switch {
		case isCursor:
			b.WriteString(theme.Fg(theme.P().Accent) + "▌ \x1b[0m")
		case inSel:
			b.WriteString(theme.Fg(p.AccentDeep) + "▎ \x1b[0m")
		case st.SearchHit:
			b.WriteString(theme.Fg(theme.P().Yellow) + "● \x1b[0m")
		default:
			b.WriteString("  ")
		}
		contentW = max(1, width-2)
	}

	text := l.Rendered
	if st.Search != "" && st.SearchHit {
		text = highlightMatch(l.Plain, st.Search)
	}
	cut := ansi.Cut(text, xoff, xoff+contentW)
	w := ansi.StringWidth(cut)
	pad := max(0, contentW-w)

	switch {
	case isCursor:
		// Give cursor lines a clean subtle tinted background in both code and rendered docs.
		b.WriteString(theme.Bg(p.CursorLine) + replaceReset(cut, theme.Reset+theme.Bg(p.CursorLine)) + strings.Repeat(" ", pad) + "\x1b[0m")
	case inSel:
		b.WriteString(theme.Bg(p.RangeLine) + replaceReset(cut, theme.Reset+theme.Bg(p.RangeLine)) + strings.Repeat(" ", pad) + "\x1b[0m")
	default:
		b.WriteString(cut + "\x1b[0m" + strings.Repeat(" ", pad))
	}
	return b.String()
}

func replaceReset(s, with string) string {
	return strings.ReplaceAll(s, "\x1b[0m", with)
}

func highlightMatch(plain, query string) string {
	if query == "" {
		return plain
	}
	smartLower := query == strings.ToLower(query)
	hay := plain
	needle := query
	if smartLower {
		hay = strings.ToLower(plain)
		needle = strings.ToLower(query)
	}
	var b strings.Builder
	i := 0
	for {
		idx := strings.Index(hay[i:], needle)
		if idx < 0 {
			b.WriteString(plain[i:])
			break
		}
		b.WriteString(plain[i : i+idx])
		end := i + idx + len(query)
		if end > len(plain) {
			end = len(plain)
		}
		b.WriteString(theme.Bg(theme.P().HitBg) + theme.Fg(theme.P().HitFg) + "\x1b[1m")
		b.WriteString(plain[i+idx : end])
		b.WriteString("\x1b[0m")
		i = end
		if i >= len(hay) {
			break
		}
	}
	return b.String()
}

// FormatSize renders a byte size nicely ("420 B", "4.2 KB", "1.8 MB").
func FormatSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
	}
}
