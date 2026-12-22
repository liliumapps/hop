package diffview

import "testing"

func TestSnippetMarksChangesInEveryLayout(t *testing.T) {
	d := Parse(`diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -3,4 +3,4 @@ func total() int {
 	x := 1
-	y := 2
-	z := 3
+	y := 4
+	z := 5
 	return x
`)
	want := " \tx := 1\n-\ty := 2\n-\tz := 3\n+\ty := 4\n+\tz := 5\n \treturn x"
	for _, mode := range []Mode{Inline, Split} {
		v := d.Layout(mode)
		text, first, last, patch := v.Snippet(0, v.Len()-1)
		if text != want || first != 3 || last != 6 || !patch {
			t.Errorf("mode %v: %d-%d patch=%v\n%s", mode, first, last, patch, text)
		}
		if text, _, _, _ := v.Snippet(0, 0); text != "" {
			t.Errorf("mode %v: the hunk header is not code: %q", mode, text)
		}
	}
}

func TestSnippetOfANewFileIsPlainCode(t *testing.T) {
	v := Parse(`diff --git a/a.go b/a.go
new file mode 100644
--- /dev/null
+++ b/a.go
@@ -0,0 +1,2 @@
+package a
+var x = 1
`).Layout(Inline)
	text, first, last, patch := v.Snippet(0, v.Len()-1)
	if text != "package a\nvar x = 1" || first != 1 || last != 2 || patch {
		t.Errorf("%d-%d patch=%v %q", first, last, patch, text)
	}
}
