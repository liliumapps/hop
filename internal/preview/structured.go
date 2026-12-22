package preview

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/mattn/go-runewidth"

	"github.com/liliumapps/hop/internal/theme"
)

const (
	maxJSONLRecords = 250
	maxCSVRows      = 500
	maxCSVColWidth  = 42
)

// renderJSON pretty-prints JSON (even minified) with syntax highlighting and top-level key outline.
func renderJSON(absPath, relPath string, fi os.FileInfo, data []byte, truncated bool, _ Options) (*Document, bool) {
	if truncated {
		return nil, false
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return nil, false
	}

	var pretty bytes.Buffer
	if err := json.Indent(&pretty, trimmed, "", "  "); err != nil {
		return nil, false
	}

	summary := jsonSummary(trimmed)
	rawLines := strings.Split(pretty.String(), "\n")
	lexer := lexers.Get("json")
	var colored []string
	if lexer != nil && len(rawLines) <= maxHighlightLines {
		colored = highlightLines(chroma.Coalesce(lexer), rawLines)
	} else {
		colored = rawLines
	}

	lines := make([]Line, len(rawLines))
	var outline []OutlineItem
	for i, rl := range rawLines {
		lines[i] = Line{Rendered: colored[i], Plain: rl, LineNo: i + 1}
		// Top-level object keys sit at 2-space indent.
		if strings.HasPrefix(rl, `  "`) {
			if end := strings.Index(rl[3:], `":`); end > 0 {
				outline = append(outline, OutlineItem{Title: rl[3 : 3+end], Row: i, LineNo: i + 1})
			}
		}
	}

	meta := fmt.Sprintf("%s · %d lines · %s", summary, len(rawLines), FormatSize(fi.Size()))
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "JSON",
		Meta:         meta,
		Lines:        lines,
		Outline:      outline,
		Rendered:     true,
		CanToggleRaw: true,
		NumWidth:     max(3, len(strconv.Itoa(len(rawLines)))),
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
		Lang:         "json",
	}, true
}

func jsonSummary(trimmed []byte) string {
	switch trimmed[0] {
	case '{':
		var m map[string]json.RawMessage
		if json.Unmarshal(trimmed, &m) == nil {
			return fmt.Sprintf("object (%d keys)", len(m))
		}
	case '[':
		var a []json.RawMessage
		if json.Unmarshal(trimmed, &a) == nil {
			return fmt.Sprintf("array (%d items)", len(a))
		}
	}
	return "value"
}

// renderJSONL renders newline-delimited JSON as structured, numbered blocks.
func renderJSONL(absPath, relPath string, fi os.FileInfo, data []byte, truncated bool, _ Options) (*Document, bool) {
	rawLines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(data), "\r\n", "\n")), "\n")
	if len(rawLines) == 0 {
		return nil, false
	}
	lexer := lexers.Get("json")
	if lexer != nil {
		lexer = chroma.Coalesce(lexer)
	}

	var lines []Line
	var outline []OutlineItem
	validCount := 0
	total := len(rawLines)
	shown := 0

	for idx, rl := range rawLines {
		t := strings.TrimSpace(rl)
		if t == "" {
			continue
		}
		if shown >= maxJSONLRecords {
			break
		}
		shown++
		header := fmt.Sprintf("── #%d (line %d) ──────────────────────────────", shown, idx+1)
		outline = append(outline, OutlineItem{
			Title:  fmt.Sprintf("#%d", shown),
			Row:    len(lines),
			LineNo: idx + 1,
		})
		lines = append(lines, Line{
			Rendered: theme.Fg(theme.P().Accent) + "\x1b[1m" + header + "\x1b[0m",
			Plain:    header,
			LineNo:   idx + 1,
		})

		var pretty bytes.Buffer
		if json.Indent(&pretty, []byte(t), "", "  ") == nil {
			validCount++
			plines := strings.Split(pretty.String(), "\n")
			var col []string
			if lexer != nil {
				col = highlightLines(lexer, plines)
			} else {
				col = plines
			}
			for pi, pl := range plines {
				lines = append(lines, Line{
					Rendered: col[pi],
					Plain:    pl,
					LineNo:   idx + 1,
				})
			}
		} else {
			lines = append(lines, Line{
				Rendered: theme.Fg(theme.P().Red) + t + "\x1b[0m",
				Plain:    t,
				LineNo:   idx + 1,
			})
		}
		lines = append(lines, Line{})
	}

	if validCount == 0 {
		return nil, false
	}
	if total > shown {
		note := fmt.Sprintf("… showing first %d of %d records (press m for raw) …", shown, total)
		lines = append(lines, Line{Rendered: theme.Fg(theme.P().Yellow) + note + "\x1b[0m", Plain: note})
	}

	meta := fmt.Sprintf("%d records · %s", total, FormatSize(fi.Size()))
	if truncated {
		meta += " · truncated"
	}
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "JSONL",
		Meta:         meta,
		Lines:        lines,
		Outline:      outline,
		Rendered:     true,
		CanToggleRaw: true,
		Truncated:    truncated,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
		Lang:         "json",
	}, true
}

// renderTable renders CSV or TSV as an aligned Unicode box-drawing table.
func renderTable(absPath, relPath string, fi os.FileInfo, data []byte, truncated, tsv bool) (*Document, bool) {
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	if tsv {
		r.Comma = '\t'
	}

	var records [][]string
	totalRows := 0
	for {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if len(records) == 0 {
				return nil, false
			}
			break
		}
		totalRows++
		if len(records) < maxCSVRows+1 { // header + maxCSVRows data rows
			records = append(records, rec)
		}
	}
	if len(records) == 0 {
		return nil, false
	}

	cols := 0
	for _, rec := range records {
		cols = max(cols, len(rec))
	}
	if cols == 0 {
		return nil, false
	}

	widths := make([]int, cols)
	numeric := make([]bool, cols)
	for c := range numeric {
		numeric[c] = len(records) > 1
	}
	for ri, rec := range records {
		for c := 0; c < len(rec); c++ {
			cell := sanitizeCell(rec[c])
			w := runewidth.StringWidth(cell)
			if w > maxCSVColWidth {
				w = maxCSVColWidth
			}
			if w > widths[c] {
				widths[c] = w
			}
			if ri > 0 && cell != "" && !isNumber(cell) {
				numeric[c] = false
			}
		}
	}
	for c := range widths {
		widths[c] = max(widths[c], 3)
	}

	border := func(left, mid, right, fill string) Line {
		var b strings.Builder
		b.WriteString(left)
		for c, w := range widths {
			if c > 0 {
				b.WriteString(mid)
			}
			b.WriteString(strings.Repeat(fill, w+2))
		}
		b.WriteString(right)
		s := b.String()
		return Line{Rendered: theme.Fg(theme.P().Border) + s + "\x1b[0m", Plain: s}
	}

	var lines []Line
	lines = append(lines, border("┌", "┬", "┐", "─"))
	for ri, rec := range records {
		var styled, plain strings.Builder
		styled.WriteString(theme.Fg(theme.P().Border) + "│\x1b[0m")
		plain.WriteString("│")
		for c := 0; c < cols; c++ {
			val := ""
			if c < len(rec) {
				val = sanitizeCell(rec[c])
			}
			cell := fitCell(val, widths[c], ri > 0 && numeric[c])
			plain.WriteString(" " + cell + " │")
			switch {
			case ri == 0:
				styled.WriteString(" \x1b[1m" + theme.Fg(theme.P().Accent) + cell + "\x1b[0m " + theme.Fg(theme.P().Border) + "│\x1b[0m")
			case numeric[c]:
				styled.WriteString(" " + theme.Fg(theme.P().Cyan) + cell + "\x1b[0m " + theme.Fg(theme.P().Border) + "│\x1b[0m")
			default:
				styled.WriteString(" " + cell + " " + theme.Fg(theme.P().Border) + "│\x1b[0m")
			}
		}
		lines = append(lines, Line{Rendered: styled.String(), Plain: plain.String(), LineNo: ri + 1})
		if ri == 0 {
			lines = append(lines, border("├", "┼", "┤", "─"))
		}
	}
	lines = append(lines, border("└", "┴", "┘", "─"))

	if totalRows > len(records) {
		note := fmt.Sprintf("… showing %d of %d rows (press m for raw) …", len(records)-1, totalRows-1)
		lines = append(lines, Line{Rendered: theme.Fg(theme.P().Yellow) + note + "\x1b[0m", Plain: note})
	}

	kind := "CSV"
	if tsv {
		kind = "TSV"
	}
	dataRows := max(0, totalRows-1)
	meta := fmt.Sprintf("%d rows × %d cols · %s", dataRows, cols, FormatSize(fi.Size()))
	if truncated {
		meta += " · truncated"
	}
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         kind,
		Meta:         meta,
		Lines:        lines,
		Rendered:     true,
		CanToggleRaw: true,
		Truncated:    truncated,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
		Lang:         strings.ToLower(kind),
	}, true
}

func sanitizeCell(s string) string {
	return strings.NewReplacer("\r", "", "\n", " ↵ ", "\t", " ").Replace(strings.TrimSpace(s))
}

func fitCell(s string, w int, rightAlign bool) string {
	s = runewidth.Truncate(s, w, "…")
	pad := max(0, w-runewidth.StringWidth(s))
	if rightAlign {
		return strings.Repeat(" ", pad) + s
	}
	return s + strings.Repeat(" ", pad)
}

func isNumber(s string) bool {
	s = strings.TrimPrefix(strings.TrimSuffix(s, "%"), "$")
	s = strings.ReplaceAll(s, ",", "")
	_, err := strconv.ParseFloat(s, 64)
	return err == nil
}

var (
	reLogTime  = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:?\d{2})?\b|\b\d{2}:\d{2}:\d{2}(?:\.\d+)?\b`)
	reLogError = regexp.MustCompile(`\b(ERROR|FATAL|PANIC|CRITICAL|ERR|FAIL(?:ED)?)\b`)
	reLogWarn  = regexp.MustCompile(`\b(WARN(?:ING)?)\b`)
	reLogInfo  = regexp.MustCompile(`\b(INFO|OK|SUCCESS)\b`)
	reLogDebug = regexp.MustCompile(`\b(DEBUG|TRACE)\b`)
	reLogKV    = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_.-]*)=`)
)

// renderLog applies semantic syntax highlighting to log files (timestamps, levels, key=value).
func renderLog(absPath, relPath string, fi os.FileInfo, data []byte, truncated bool, opts Options) *Document {
	src := strings.TrimSuffix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	rawLines := strings.Split(src, "\n")
	numW := max(3, len(strconv.Itoa(len(rawLines))))
	lines := make([]Line, 0, len(rawLines)+1)
	var outline []OutlineItem

	errCount, warnCount := 0, 0
	for i, rl := range rawLines {
		plain := strings.ReplaceAll(rl, "\t", "    ")
		styled := colorLogLine(plain)
		if reLogError.MatchString(plain) {
			errCount++
			if len(outline) < 100 {
				outline = append(outline, OutlineItem{
					Title:  "ERR  " + runewidth.Truncate(strings.TrimSpace(plain), 60, "…"),
					Row:    i,
					LineNo: i + 1,
				})
			}
		} else if reLogWarn.MatchString(plain) {
			warnCount++
		}
		lines = append(lines, Line{Rendered: styled, Plain: plain, LineNo: i + 1})
	}
	if truncated {
		lines = append(lines, Line{
			Rendered: theme.Fg(theme.P().Yellow) + "… file truncated at 2 MB …\x1b[0m",
			Plain:    "… file truncated at 2 MB …",
		})
	}

	meta := fmt.Sprintf("%d lines · %s", len(rawLines), FormatSize(fi.Size()))
	if errCount > 0 {
		meta += fmt.Sprintf(" · %d errors", errCount)
	}
	if warnCount > 0 {
		meta += fmt.Sprintf(" · %d warns", warnCount)
	}
	if opts.Wrap {
		meta += " · wrap"
	}

	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "Log",
		Meta:         meta,
		Lines:        lines,
		Outline:      outline,
		Rendered:     true,
		CanToggleRaw: true,
		Truncated:    truncated,
		NumWidth:     numW,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
		Lang:         "log",
	}
}

func colorLogLine(s string) string {
	s = reLogTime.ReplaceAllString(s, theme.Fg(theme.P().Cyan)+"$0\x1b[0m")
	s = reLogError.ReplaceAllString(s, "\x1b[1m"+theme.Fg(theme.P().Red)+"$1\x1b[0m")
	s = reLogWarn.ReplaceAllString(s, "\x1b[1m"+theme.Fg(theme.P().Yellow)+"$1\x1b[0m")
	s = reLogInfo.ReplaceAllString(s, theme.Fg(theme.P().Green)+"$1\x1b[0m")
	s = reLogDebug.ReplaceAllString(s, theme.Fg(theme.P().Dim)+"$1\x1b[0m")
	s = reLogKV.ReplaceAllString(s, theme.Fg(theme.P().Accent)+"$1\x1b[0m=")
	return s
}
