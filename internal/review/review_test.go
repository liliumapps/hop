package review

import (
	"path/filepath"
	"testing"
)

func TestMarksNotesAndUndoPersist(t *testing.T) {
	p := filepath.Join(t.TempDir(), "review.json")
	a, _ := Open(p)
	b, _ := Open(p) // a second hop
	if err := a.MarkFile("/r", "x.go", "v1", []string{"h1", "h2"}); err != nil {
		t.Fatal(err)
	}
	if err := b.AddNote(Note{Repo: "/r", Ref: "x.go:1", Body: "code"}); err != nil {
		t.Fatal(err)
	}
	c, err := Open(p)
	if err != nil || !c.FileDone("/r", "x.go", "v1") || len(c.Notes()) != 1 {
		t.Fatalf("two sessions should not overwrite each other: %v %+v", err, c.d)
	}
	if c.FileDone("/r", "x.go", "v2") {
		t.Error("a changed file is not reviewed")
	}
	if !c.HunkDone("/r", "x.go", "h2") {
		t.Error("its unchanged hunks still are")
	}
	_ = c.Unmark("/r", "x.go", []string{"h2"})
	if c.HunkDone("/r", "x.go", "h2") || !c.HunkDone("/r", "x.go", "h1") || c.FileDone("/r", "x.go", "v1") {
		t.Errorf("unmarking one hunk: %+v", c.Repo("/r").Marks["x.go"])
	}
	_ = c.PushUndo("/r", Undo{What: "one", Before: "1", After: "2"})
	_ = c.PushUndo("/r", Undo{What: "two", Before: "3", After: "4"})
	u, _ := c.LastUndo("/r")
	_ = c.DropUndo("/r", u)
	if u.What != "two" {
		t.Errorf("newest first, got %q", u.What)
	}
	if u, ok := c.LastUndo("/r"); !ok || u.What != "one" {
		t.Errorf("then the one before, got %+v", u)
	}
	_ = c.RemoveNotes(c.Notes())
	if d, _ := Open(p); len(d.Notes()) != 0 {
		t.Error("notes should be gone")
	}
}

func TestNotePlace(t *testing.T) {
	for _, c := range []struct {
		n    Note
		path string
		line int
	}{
		{Note{Ref: "a/b.go:3-9"}, "a/b.go", 9}, // saved by an older hop
		{Note{Ref: "a/b.go:4"}, "a/b.go", 4},
		{Note{Ref: "a/b.go"}, "a/b.go", 0},
		{Note{Ref: "odd:name"}, "odd:name", 0},
		{Note{Ref: "x:1", Path: "x", Line: 2}, "x", 2},
	} {
		if p, l := c.n.Place(); p != c.path || l != c.line {
			t.Errorf("%+v: %q %d", c.n, p, l)
		}
	}
}
