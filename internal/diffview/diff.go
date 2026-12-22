// Package diffview parses unified diffs and renders them inline or side by
// side, with syntax highlighting and word-level change marks.
package diffview

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Kind is a diff line's role.
type Kind uint8

const (
	Context Kind = iota
	Add
	Del
)

// Line is one line of a hunk.
type Line struct {
	Kind Kind
	Old  int // line number in the old file (0 for added lines)
	New  int // line number in the new file (0 for removed lines)
	Text string

	raw   string   // Text with its tabs kept, for copying
	spans []span   // syntax colours over Text
	emph  [][2]int // byte ranges that changed within a modified line
}

// Hunk is a run of changes with context.
type Hunk struct {
	Header string // "@@ -10,6 +12,7 @@ func name"
	Lines  []Line
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@ ?(.*)$`)

// declRe matches an unindented line that opens a function, type, or class.
var declRe = regexp.MustCompile(`^[A-Za-z_$].*(\{|\(|:)\s*$`)

// Title is the hunk header for people: the enclosing function, when git found
// one, and the first changed line.
func (h Hunk) Title() string {
	m := hunkRe.FindStringSubmatch(h.Header)
	if m == nil {
		return h.Header
	}
	line, fn := m[1], m[2]
	for i, l := range h.Lines {
		if l.Kind == Context {
			// git names the function above the hunk; the change may be in one
			// that starts inside it.
			if declRe.MatchString(l.Text) {
				fn = l.Text
			}
			continue
		}
		n := l.New
		if n == 0 { // a removal: where the next kept line now is
			n, _ = strconv.Atoi(m[1])
			for _, p := range h.Lines[:i] {
				if p.New > 0 {
					n = p.New + 1
				}
			}
		}
		line = strconv.Itoa(max(1, n))
		break
	}
	fn = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(fn), "{"))
	if fn == "" {
		return "line " + line
	}
	return fn + " · line " + line
}

// Key identifies a hunk by what it changes, not where, so a reviewed mark
// survives edits elsewhere in the file.
func (h Hunk) Key() string {
	sum := sha256.New()
	for _, l := range h.Lines {
		switch l.Kind {
		case Add:
			fmt.Fprintf(sum, "+%s\n", l.Text)
		case Del:
			fmt.Fprintf(sum, "-%s\n", l.Text)
		}
	}
	return hex.EncodeToString(sum.Sum(nil)[:10])
}

// Diff is one file's parsed diff.
type Diff struct {
	Hunks   []Hunk
	Meta    []string // lines that are not hunks: "Binary files differ", mode changes
	Added   int
	Removed int
	MaxLine int
}

// Parse reads a plain (uncoloured) unified diff of one file.
func Parse(raw string) *Diff {
	d := &Diff{}
	var h *Hunk
	oldN, newN := 0, 0
	for _, l := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		l = strings.TrimSuffix(l, "\r")
		switch {
		case strings.HasPrefix(l, "@@"):
			var a, b, c, e int
			n, _ := fmt.Sscanf(l, "@@ -%d,%d +%d,%d", &a, &b, &c, &e)
			if n < 3 {
				// Single-line ranges omit the count: "@@ -3 +3,2 @@".
				if _, err := fmt.Sscanf(l, "@@ -%d +%d", &a, &c); err != nil {
					fmt.Sscanf(l, "@@ -%d,%d +%d", &a, &b, &c)
				}
			}
			d.Hunks = append(d.Hunks, Hunk{Header: l})
			h = &d.Hunks[len(d.Hunks)-1]
			oldN, newN = a, c
		case h == nil:
			if isMeta(l) {
				d.Meta = append(d.Meta, l)
			}
		case strings.HasPrefix(l, `\`):
			// "\ No newline at end of file"
		case strings.HasPrefix(l, "+"):
			h.Lines = append(h.Lines, Line{Kind: Add, New: newN, Text: expandTabs(l[1:]), raw: l[1:]})
			newN++
			d.Added++
		case strings.HasPrefix(l, "-"):
			h.Lines = append(h.Lines, Line{Kind: Del, Old: oldN, Text: expandTabs(l[1:]), raw: l[1:]})
			oldN++
			d.Removed++
		default:
			text := strings.TrimPrefix(l, " ")
			h.Lines = append(h.Lines, Line{Kind: Context, Old: oldN, New: newN, Text: expandTabs(text), raw: text})
			oldN++
			newN++
		}
		d.MaxLine = max(d.MaxLine, oldN, newN)
	}
	return d
}

// Whole reports whether the diff is an entire file added (or removed): one
// hunk from line 0 with only added (or only removed) lines. Such diffs read
// better as the file itself.
func (d *Diff) Whole() (added, removed bool) {
	if len(d.Hunks) != 1 {
		return false, false
	}
	var a, b, c int
	fmt.Sscanf(d.Hunks[0].Header, "@@ -%d,%d +%d", &a, &b, &c)
	switch {
	case d.Removed == 0 && d.Added > 0 && strings.HasPrefix(d.Hunks[0].Header, "@@ -0,0 "):
		return true, false
	case d.Added == 0 && d.Removed > 0 && strings.Contains(d.Hunks[0].Header, " +0,0 @@"):
		return false, true
	}
	return false, false
}

func isMeta(l string) bool {
	for _, p := range []string{"diff --git", "index ", "--- ", "+++ "} {
		if strings.HasPrefix(l, p) {
			return false
		}
	}
	return strings.TrimSpace(l) != ""
}

func expandTabs(s string) string { return strings.ReplaceAll(s, "\t", "    ") }

// ---- word-level changes ----

var wordRe = regexp.MustCompile(`\w+|\s+|[^\w\s]`)

// markWords pairs each block of removed lines with the added lines after it
// and marks the words that differ, so small edits stand out.
func (d *Diff) markWords() {
	for hi := range d.Hunks {
		ls := d.Hunks[hi].Lines
		for i := 0; i < len(ls); {
			if ls[i].Kind != Del {
				i++
				continue
			}
			ds := i
			for i < len(ls) && ls[i].Kind == Del {
				i++
			}
			as := i
			for i < len(ls) && ls[i].Kind == Add {
				i++
			}
			for k := 0; k < min(as-ds, i-as); k++ {
				ls[ds+k].emph, ls[as+k].emph = wordDiff(ls[ds+k].Text, ls[as+k].Text)
			}
		}
	}
}

// wordDiff returns the changed byte ranges of a and b, or nil when the lines
// are too different (or too long) for word marks to help.
func wordDiff(a, b string) (marksA, marksB [][2]int) {
	ta, tb := wordRe.FindAllStringIndex(a, -1), wordRe.FindAllStringIndex(b, -1)
	if len(ta) == 0 || len(tb) == 0 || len(ta) > 300 || len(tb) > 300 {
		return nil, nil
	}
	// LCS over tokens.
	n, m := len(ta), len(tb)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[ta[i][0]:ta[i][1]] == b[tb[j][0]:tb[j][1]] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else {
				dp[i][j] = max(dp[i+1][j], dp[i][j+1])
			}
		}
	}
	keepA, keepB := make([]bool, n), make([]bool, m)
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case a[ta[i][0]:ta[i][1]] == b[tb[j][0]:tb[j][1]]:
			keepA[i], keepB[j] = true, true
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			i++
		default:
			j++
		}
	}
	// Mostly rewritten lines read better without marks. Count words only:
	// shared spaces say nothing about similarity.
	words := func(s string, toks [][]int, keep []bool) (kept, all int) {
		for i, t := range toks {
			if strings.TrimSpace(s[t[0]:t[1]]) == "" {
				continue
			}
			all++
			if keep[i] {
				kept++
			}
		}
		return
	}
	ka, wa := words(a, ta, keepA)
	_, wb := words(b, tb, keepB)
	if ka*2 < min(wa, wb) {
		return nil, nil
	}
	return ranges(ta, keepA), ranges(tb, keepB)
}

func ranges(toks [][]int, keep []bool) [][2]int {
	var out [][2]int
	for i, t := range toks {
		if keep[i] {
			continue
		}
		if len(out) > 0 && out[len(out)-1][1] == t[0] {
			out[len(out)-1][1] = t[1]
			continue
		}
		out = append(out, [2]int{t[0], t[1]})
	}
	return out
}
