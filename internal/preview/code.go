package preview

import (
	"fmt"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

const maxHighlightLines = 10000

var chromaStyle = styles.Get("dracula")

func renderCode(absPath, relPath string, fi os.FileInfo, data []byte, truncated bool, opts Options) *Document {
	src := strings.ReplaceAll(string(data), "\r\n", "\n")
	src = strings.TrimSuffix(src, "\n")
	rawLines := strings.Split(src, "\n")

	lexer := lexers.Match(path.Base(relPath))
	if lexer == nil {
		lexer = lexers.Analyse(src)
	}

	kind := "Text"
	lang := strings.TrimPrefix(strings.ToLower(path.Ext(relPath)), ".")
	if lexer != nil {
		cfg := lexer.Config()
		kind = cfg.Name
		if len(cfg.Aliases) > 0 {
			lang = cfg.Aliases[0]
		}
	}

	var colored []string
	if lexer != nil && len(rawLines) <= maxHighlightLines {
		colored = highlightLines(chroma.Coalesce(lexer), rawLines)
	} else {
		colored = make([]string, len(rawLines))
		for i, l := range rawLines {
			colored[i] = strings.ReplaceAll(l, "\t", "    ")
		}
	}

	numW := max(3, len(strconv.Itoa(len(rawLines))))
	wrapW := max(20, opts.Width-numW-2)

	var lines []Line
	for i, rl := range rawLines {
		plain := strings.ReplaceAll(rl, "\t", "    ")
		styled := colored[i]
		if !opts.Wrap || ansi.StringWidth(styled) <= wrapW {
			lines = append(lines, Line{
				Rendered: styled,
				Plain:    plain,
				LineNo:   i + 1,
			})
			continue
		}
		// Soft-wrap long lines cleanly while keeping LineNo on the first segment.
		wrappedStyled := wrapANSI(styled, wrapW)
		wrappedPlain := wrapPlain(plain, wrapW)
		for wi, ws := range wrappedStyled {
			wp := ""
			if wi < len(wrappedPlain) {
				wp = wrappedPlain[wi]
			} else {
				wp = ansi.Strip(ws)
			}
			ln := 0
			if wi == 0 {
				ln = i + 1
			}
			lines = append(lines, Line{
				Rendered: ws,
				Plain:    wp,
				LineNo:   ln,
			})
		}
	}

	if truncated {
		lines = append(lines, Line{
			Rendered: "\x1b[38;5;221m… file truncated at 2 MB …\x1b[0m",
			Plain:    "… file truncated at 2 MB …",
		})
	}

	outline := extractCodeOutline(relPath, lines)

	meta := fmt.Sprintf("%d lines · %s", len(rawLines), FormatSize(fi.Size()))
	if opts.Wrap {
		meta += " · wrap"
	}
	if truncated {
		meta += " · truncated"
	}

	return &Document{
		Path:      relPath,
		AbsPath:   absPath,
		Kind:      kind,
		Meta:      meta,
		Lines:     lines,
		Outline:   outline,
		Truncated: truncated,
		NumWidth:  numW,
		ModTime:   fi.ModTime(),
		Size:      fi.Size(),
		Lang:      lang,
	}
}

func highlightLines(lexer chroma.Lexer, rawLines []string) []string {
	out := make([]string, len(rawLines))
	if len(rawLines) == 0 {
		return out
	}
	text := strings.Join(rawLines, "\n") + "\n"
	it, err := lexer.Tokenise(nil, text)
	if err != nil {
		for i, l := range rawLines {
			out[i] = strings.ReplaceAll(l, "\t", "    ")
		}
		return out
	}
	builders := make([]strings.Builder, len(rawLines))
	li := 0
	for tok := it(); tok != chroma.EOF; tok = it() {
		e := chromaStyle.Get(tok.Type)
		prefix := tokenANSI(e)
		parts := strings.Split(tok.Value, "\n")
		for pi, part := range parts {
			if pi > 0 {
				li++
			}
			if li >= len(builders) {
				goto done
			}
			if part == "" {
				continue
			}
			part = strings.ReplaceAll(part, "\t", "    ")
			if prefix != "" {
				builders[li].WriteString(prefix)
				builders[li].WriteString(part)
				builders[li].WriteString("\x1b[0m")
			} else {
				builders[li].WriteString(part)
			}
		}
	}
done:
	for i := range builders {
		out[i] = builders[i].String()
	}
	return out
}

func tokenANSI(e chroma.StyleEntry) string {
	var b strings.Builder
	if e.Bold == chroma.Yes {
		b.WriteString("\x1b[1m")
	}
	if e.Italic == chroma.Yes {
		b.WriteString("\x1b[3m")
	}
	if e.Colour.IsSet() {
		fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm", e.Colour.Red(), e.Colour.Green(), e.Colour.Blue())
	}
	return b.String()
}

func wrapANSI(s string, w int) []string {
	total := ansi.StringWidth(s)
	if total <= w || w <= 0 {
		return []string{s}
	}
	var out []string
	for off := 0; off < total; off += w {
		out = append(out, ansi.Cut(s, off, off+w)+"\x1b[0m")
	}
	return out
}

func wrapPlain(s string, w int) []string {
	if len(s) == 0 || w <= 0 {
		return []string{s}
	}
	r := []rune(s)
	var out []string
	for off := 0; off < len(r); off += w {
		end := min(len(r), off+w)
		out = append(out, string(r[off:end]))
	}
	return out
}

var (
	reGoSym   = regexp.MustCompile(`^(?:func\s+(?:\([^)]+\)\s*)?(\w+)|type\s+(\w+)\s+(?:struct|interface))`)
	reJSSym   = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:async\s+)?(?:function\s+(\w+)|class\s+(\w+)|interface\s+(\w+)|type\s+(\w+)\s*=|const\s+(\w+)\s*=\s*(?:async\s*)?\()`)
	rePySym   = regexp.MustCompile(`^(\s*)(?:async\s+)?(?:def|class)\s+(\w+)`)
	reRustSym = regexp.MustCompile(`^(?:pub(?:\([^)]+\))?\s+)?(?:async\s+)?(?:fn|struct|enum|trait|impl)\s+([A-Za-z0-9_<>:]+)`)
	reTOMLSec = regexp.MustCompile(`^\s*(\[\[?[^\]]+\]\]?)\s*$`)
	reYAMLKey = regexp.MustCompile(`^([A-Za-z0-9_.-]+):(?:\s|$)`)
)

func extractCodeOutline(relPath string, lines []Line) []OutlineItem {
	ext := strings.ToLower(path.Ext(relPath))
	var out []OutlineItem
	for i, l := range lines {
		if l.LineNo == 0 {
			continue
		}
		p := l.Plain
		switch ext {
		case ".md", ".markdown", ".mdx":
			if m := reMDHeading.FindStringSubmatch(strings.TrimSpace(p)); m != nil {
				out = append(out, OutlineItem{Title: stripInlineMD(m[2]), Depth: len(m[1]) - 1, Row: i, LineNo: l.LineNo})
			}
		case ".go":
			if m := reGoSym.FindStringSubmatch(p); m != nil {
				name := m[1]
				if name == "" {
					name = "type " + m[2]
				}
				out = append(out, OutlineItem{Title: name, Row: i, LineNo: l.LineNo})
			}
		case ".js", ".jsx", ".ts", ".tsx", ".mjs", ".cjs":
			if m := reJSSym.FindStringSubmatch(strings.TrimSpace(p)); m != nil {
				for _, g := range m[1:] {
					if g != "" {
						out = append(out, OutlineItem{Title: g, Row: i, LineNo: l.LineNo})
						break
					}
				}
			}
		case ".py":
			if m := rePySym.FindStringSubmatch(p); m != nil {
				depth := len(m[1]) / 4
				out = append(out, OutlineItem{Title: m[2], Depth: depth, Row: i, LineNo: l.LineNo})
			}
		case ".rs":
			if m := reRustSym.FindStringSubmatch(strings.TrimSpace(p)); m != nil {
				out = append(out, OutlineItem{Title: m[1], Row: i, LineNo: l.LineNo})
			}
		case ".toml":
			if m := reTOMLSec.FindStringSubmatch(p); m != nil {
				out = append(out, OutlineItem{Title: m[1], Row: i, LineNo: l.LineNo})
			}
		case ".yaml", ".yml":
			if m := reYAMLKey.FindStringSubmatch(p); m != nil {
				out = append(out, OutlineItem{Title: m[1], Row: i, LineNo: l.LineNo})
			}
		}
	}
	return out
}
