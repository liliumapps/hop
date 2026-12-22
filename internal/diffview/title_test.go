package diffview

import "testing"

func TestHunkTitleNamesTheChangedFunction(t *testing.T) {
	h := Hunk{Header: "@@ -22,4 +30,4 @@ func before() {", Lines: []Line{
		{Kind: Context, Old: 22, New: 30, Text: ""},
		{Kind: Context, Old: 23, New: 31, Text: "func total() int {"},
		{Kind: Del, Old: 24, Text: "	return 1"},
		{Kind: Add, New: 32, Text: "	return 2"},
	}}
	if got := h.Title(); got != "func total() int · line 32" {
		t.Errorf("title = %q", got)
	}
	h.Lines[1].Text = "	x := 1"
	if got := h.Title(); got != "func before() · line 32" {
		t.Errorf("title = %q", got)
	}
}
