package preview

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	gstyles "github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/liliumapps/hop/internal/theme"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func uintPtr(u uint) *uint    { return &u }

// liliumGlamourStyle builds a Glamour stylesheet in the active theme's colours.
func liliumGlamourStyle() gansi.StyleConfig {
	st := gstyles.DraculaStyleConfig
	if !theme.P().Dark {
		st = gstyles.LightStyleConfig
	}
	st.Document.Color = nil // the terminal's own text colour
	st.Document.Margin = uintPtr(1)
	st.Document.BlockPrefix = ""
	st.Document.BlockSuffix = ""

	st.Heading.Color = strPtr(theme.P().Accent)
	st.Heading.Bold = boolPtr(true)

	st.H1 = gansi.StyleBlock{
		StylePrimitive: gansi.StylePrimitive{
			Prefix:    "# ",
			Color:     strPtr(theme.P().Text),
			Bold:      boolPtr(true),
			Underline: boolPtr(true),
		},
	}
	st.H2.Prefix = "## "
	st.H2.Color = strPtr(theme.P().Accent)
	st.H3.Prefix = "### "
	st.H3.Color = strPtr(theme.P().Cyan)
	st.H4.Prefix = "#### "
	st.H4.Color = strPtr(theme.P().Accent)

	st.BlockQuote.Indent = uintPtr(1)
	st.BlockQuote.IndentToken = strPtr("│ ")
	st.BlockQuote.Color = strPtr(theme.P().Quote)

	st.Link.Color = strPtr(theme.P().Cyan)
	st.Link.Underline = boolPtr(true)
	st.LinkText.Color = strPtr(theme.P().Accent)
	st.LinkText.Bold = boolPtr(true)

	st.Task = gansi.StyleTask{
		Ticked:   "[✓] ",
		Unticked: "[ ] ",
	}
	st.HorizontalRule = gansi.StylePrimitive{
		Color:  strPtr(theme.P().Border),
		Format: "\n────────────────────────────────────────\n",
	}
	st.Code.Color = strPtr(theme.P().CodeFg)
	st.Code.BackgroundColor = strPtr(theme.P().CodeBg)
	st.Code.Prefix = " "
	st.Code.Suffix = " "
	st.CodeBlock.Margin = uintPtr(1)
	return st
}

var (
	reMDHeading = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	reMDLink    = regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`)
)

func renderMarkdown(absPath, relPath string, fi os.FileInfo, data []byte, truncated bool, opts Options) (*Document, error) {
	wrapW := max(24, opts.Width-4)
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(liliumGlamourStyle()),
		glamour.WithWordWrap(wrapW),
		glamour.WithEmoji(),
		glamour.WithTableWrap(true),
		glamour.WithColorProfile(termenv.TrueColor),
	)
	if err != nil {
		return renderCode(absPath, relPath, fi, data, truncated, opts), nil
	}

	src := strings.ReplaceAll(string(data), "\r\n", "\n")
	rendered, err := r.Render(src)
	if err != nil {
		return renderCode(absPath, relPath, fi, data, truncated, opts), nil
	}

	rendered = strings.Trim(rendered, "\n")
	rawOut := strings.Split(rendered, "\n")
	lines := make([]Line, len(rawOut))
	for i, l := range rawOut {
		lines[i] = Line{
			Rendered: l,
			Plain:    ansi.Strip(l),
		}
	}
	if truncated {
		lines = append(lines, Line{
			Rendered: theme.Fg(theme.P().Yellow) + "… file truncated at 2 MB …\x1b[0m",
			Plain:    "… file truncated at 2 MB …",
		})
	}

	srcLines := strings.Split(src, "\n")
	outline, links := extractMarkdownMeta(srcLines, lines)

	meta := fmt.Sprintf("%d lines · %s · rendered", len(srcLines), FormatSize(fi.Size()))
	if truncated {
		meta += " · truncated"
	}
	return &Document{
		Path:         relPath,
		AbsPath:      absPath,
		Kind:         "Markdown",
		Meta:         meta,
		Lines:        lines,
		Outline:      outline,
		Links:        links,
		Rendered:     true,
		CanToggleRaw: true,
		Truncated:    truncated,
		ModTime:      fi.ModTime(),
		Size:         fi.Size(),
		Lang:         "markdown",
	}, nil
}

// RenderExcerpt renders a compact Glamour excerpt for the Places list README preview.
func RenderExcerpt(md string, width, maxLines int) []string {
	if strings.TrimSpace(md) == "" || width < 20 || maxLines <= 0 {
		return nil
	}
	// Cap input so huge READMEs render in a few milliseconds.
	if len(md) > 4096 {
		md = md[:4096]
	}
	st := liliumGlamourStyle()
	st.Document.Margin = uintPtr(0)
	st.H1.BackgroundColor = nil
	st.H1.Color = strPtr(theme.P().Accent)
	st.H1.Prefix = ""
	st.H1.Suffix = ""
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(st),
		glamour.WithWordWrap(max(20, width-2)),
		glamour.WithEmoji(),
		glamour.WithTableWrap(true),
		glamour.WithColorProfile(termenv.TrueColor),
	)
	if err != nil {
		return nil
	}
	out, err := r.Render(strings.ReplaceAll(md, "\r\n", "\n"))
	if err != nil {
		return nil
	}
	var res []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if len(res) == 0 && strings.TrimSpace(ansi.Strip(l)) == "" {
			continue
		}
		res = append(res, l)
		if len(res) >= maxLines {
			break
		}
	}
	return res
}

type rawHeading struct {
	title  string
	depth  int
	lineNo int
}

type rawLink struct {
	text   string
	target string
	line   int
}

func extractMarkdownMeta(srcLines []string, rendered []Line) ([]OutlineItem, []Link) {
	var headings []rawHeading
	var rawLinks []rawLink
	inCode := false
	for idx, l := range srcLines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		if m := reMDHeading.FindStringSubmatch(t); m != nil {
			headings = append(headings, rawHeading{
				title:  stripInlineMD(m[2]),
				depth:  len(m[1]) - 1,
				lineNo: idx + 1,
			})
		}
		for _, lm := range reMDLink.FindAllStringSubmatch(l, -1) {
			tgt, line := parseLocalTarget(lm[2])
			if tgt != "" {
				rawLinks = append(rawLinks, rawLink{text: lm[1], target: tgt, line: line})
			}
		}
	}

	// Match headings to rendered row indices in document order.
	var outline []OutlineItem
	searchFrom := 0
	for _, h := range headings {
		row := findRenderedText(rendered, h.title, searchFrom)
		if row >= 0 {
			searchFrom = row + 1
		} else {
			row = searchFrom
		}
		outline = append(outline, OutlineItem{
			Title:  h.title,
			Depth:  h.depth,
			Row:    row,
			LineNo: h.lineNo,
		})
	}

	// Match local links to rendered rows so pressing enter follows them.
	var links []Link
	linkFrom := 0
	for _, lk := range rawLinks {
		row := findRenderedText(rendered, lk.target, linkFrom)
		if row < 0 {
			row = findRenderedText(rendered, lk.text, linkFrom)
		}
		if row >= 0 {
			linkFrom = row
			links = append(links, Link{
				Row:    row,
				Text:   lk.text,
				Target: lk.target,
				Line:   lk.line,
			})
		}
	}
	return outline, links
}

func findRenderedText(lines []Line, needle string, from int) int {
	needle = strings.ToLower(strings.TrimSpace(needle))
	if needle == "" {
		return -1
	}
	for i := from; i < len(lines); i++ {
		if strings.Contains(strings.ToLower(lines[i].Plain), needle) {
			return i
		}
	}
	return -1
}

func stripInlineMD(s string) string {
	s = reMDLink.ReplaceAllString(s, "$1")
	s = strings.NewReplacer("`", "", "**", "", "__", "", "*", "").Replace(s)
	return strings.TrimSpace(s)
}

func parseLocalTarget(raw string) (target string, line int) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "#") ||
		strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") ||
		strings.HasPrefix(raw, "mailto:") {
		return "", 0
	}
	raw = strings.TrimPrefix(raw, "file://")
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		frag := raw[i+1:]
		raw = raw[:i]
		frag = strings.TrimPrefix(strings.TrimPrefix(frag, "L"), "l")
		if dash := strings.IndexAny(frag, "-,"); dash >= 0 {
			frag = frag[:dash]
		}
		if n, err := strconv.Atoi(frag); err == nil && n > 0 {
			line = n
		}
	}
	// Also support path:line syntax common in agent docs.
	if line == 0 {
		if i := strings.LastIndexByte(raw, ':'); i > 0 {
			if n, err := strconv.Atoi(raw[i+1:]); err == nil && n > 0 {
				line = n
				raw = raw[:i]
			}
		}
	}
	return raw, line
}
