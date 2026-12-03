package diffview

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

const sample = `diff --git a/x.go b/x.go
index 1..2 100644
--- a/x.go
+++ b/x.go
@@ -10,6 +10,7 @@ func A() {
 	a := 1
 	b := 2
-	return a + b
+	sum := a + b
+	return sum * 2
 }
 
 // end
@@ -40 +41 @@
-x
+y
\ No newline at end of file
`

func TestParse(t *testing.T) {
	d := Parse(sample)
	if len(d.Hunks) != 2 || d.Added != 3 || d.Removed != 2 {
		t.Fatalf("hunks %d +%d -%d", len(d.Hunks), d.Added, d.Removed)
	}
	h := d.Hunks[0]
	if l := h.Lines[0]; l.Kind != Context || l.Old != 10 || l.New != 10 || l.Text != "    a := 1" {
		t.Errorf("context line = %+v", l)
	}
	if l := h.Lines[2]; l.Kind != Del || l.Old != 12 || l.New != 0 {
		t.Errorf("removed line = %+v", l)
	}
	if l := h.Lines[4]; l.Kind != Add || l.New != 13 {
		t.Errorf("added line = %+v", l)
	}
	if l := d.Hunks[1].Lines[1]; l.Kind != Add || l.New != 41 {
		t.Errorf("single-line hunk = %+v", l)
	}
	if m := Parse("Binary files /dev/null and b/x.png differ\n"); len(m.Meta) != 1 || len(m.Hunks) != 0 {
		t.Errorf("binary = %+v", m)
	}
}

func TestWordDiff(t *testing.T) {
	a, b := wordDiff("return a + b", "return a - b")
	if len(a) != 1 || "return a + b"[a[0][0]:a[0][1]] != "+" || len(b) != 1 || "return a - b"[b[0][0]:b[0][1]] != "-" {
		t.Errorf("marks = %v %v", a, b)
	}
	if a, b := wordDiff("completely different", "nothing alike here at all"); a != nil || b != nil {
		t.Errorf("rewrites should not be marked: %v %v", a, b)
	}
}

func TestLayouts(t *testing.T) {
	d := Parse(sample)
	d.Highlight("x.go")
	in := d.Layout(Inline)
	if in.Len() != 2+8+2 {
		t.Errorf("inline rows = %d", in.Len())
	}
	sp := d.Layout(Split)
	// Hunk 1: 2 context, 1 del paired with 2 adds -> 2 rows, 3 context; hunk 2: 1 pair.
	if sp.Len() != 2+2+2+3+1 {
		t.Errorf("split rows = %d", sp.Len())
	}
	if hs := sp.Hunks(); len(hs) != 2 || hs[0] != 0 {
		t.Errorf("hunks = %v", hs)
	}
	if got := in.LineAt(3); got != 12 && got != 13 {
		t.Errorf("line at row 3 = %d", got)
	}
	for _, v := range []*View{in, sp} {
		for i := 0; i < v.Len(); i++ {
			for _, w := range []int{20, 61, 120} {
				out := v.Render(i, w, 0)
				if got := runewidth.StringWidth(ansi.Strip(out)); got != w {
					t.Fatalf("mode %d row %d width %d: rendered %d cols: %q", v.mode, i, w, got, ansi.Strip(out))
				}
			}
		}
	}
	row := ansi.Strip(in.Render(3, 60, 0))
	if !strings.Contains(row, "12") || !strings.Contains(row, "-    return a + b") {
		t.Errorf("inline removed row = %q", row)
	}
	pair := ansi.Strip(sp.Render(3, 80, 0))
	if !strings.Contains(pair, "return a + b") || !strings.Contains(pair, "sum := a + b") || !strings.Contains(pair, "│") {
		t.Errorf("split pair = %q", pair)
	}
	// Horizontal scroll drops the leading columns.
	if s := ansi.Strip(in.Render(3, 60, 4)); strings.Contains(s, "-    return") || !strings.Contains(s, "-return") {
		t.Errorf("scrolled = %q", s)
	}
	// Syntax colours are applied for Go.
	if !strings.Contains(in.Render(3, 60, 0), "\x1b[38;2;") {
		t.Error("expected syntax colours")
	}
}

func TestWholeFile(t *testing.T) {
	d := Parse("diff --git a/n.go b/n.go\nnew file mode 100644\n--- /dev/null\n+++ b/n.go\n@@ -0,0 +1,3 @@\n+package n\n+\n+func N() {}\n")
	if a, r := d.Whole(); !a || r {
		t.Fatalf("whole = %v %v", a, r)
	}
	d.Highlight("n.go")
	for _, mode := range []Mode{Inline, Split} {
		v := d.Layout(mode)
		if v.Mode() != File || v.Len() != 3 {
			t.Fatalf("mode %d: got mode %d len %d", mode, v.Mode(), v.Len())
		}
		row := ansi.Strip(v.Render(0, 40, 0))
		if !strings.Contains(row, "  1 ▎ package n") || strings.Contains(row, "+") || runewidth.StringWidth(row) != 40 {
			t.Errorf("file row = %q", row)
		}
	}
	del := Parse("--- a/x\n+++ /dev/null\n@@ -1,2 +0,0 @@\n-a\n-b\n")
	if a, r := del.Whole(); a || !r {
		t.Errorf("deleted whole = %v %v", a, r)
	}
	if a, r := Parse(sample).Whole(); a || r {
		t.Error("a normal diff is not a whole file")
	}
}

func TestParseFiles(t *testing.T) {
	raw := sample + "diff --git a/old.txt b/old.txt\ndeleted file mode 100644\n--- a/old.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-bye\n"
	files := ParseFiles(raw)
	if len(files) != 2 || files[0].Path != "x.go" || files[1].Path != "old.txt" {
		t.Fatalf("files = %+v", files)
	}
	v := LayoutFiles(files, Inline, []string{"Fix things", "Ann · 2 days ago"})
	if v.FileAt(0) != "x.go" || v.Len() < 10 || len(v.Hunks()) != 3 {
		t.Fatalf("len %d hunks %v", v.Len(), v.Hunks())
	}
	if got := ansi.Strip(v.Render(0, 30, 0)); !strings.HasPrefix(got, " Fix things") {
		t.Errorf("title row = %q", got)
	}
	if got := ansi.Strip(v.Render(3, 40, 0)); !strings.Contains(got, "▸ x.go  +3 −2") {
		t.Errorf("file row = %q", got)
	}
	last := v.Len() - 1
	if v.FileAt(last) != "old.txt" || v.HunkAt(last) != 2 {
		t.Errorf("last row file %q hunk %d", v.FileAt(last), v.HunkAt(last))
	}
}
