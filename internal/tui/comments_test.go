package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/review"
)

// under returns the next line with text below the first one containing s.
func under(t *testing.T, m *model, s string) string {
	t.Helper()
	ls := strings.Split(screenText(m), "\n")
	for i, l := range ls {
		if !strings.Contains(l, s) {
			continue
		}
		for _, next := range ls[i+1:] {
			if strings.Trim(next, " │") != "" {
				return next
			}
		}
	}
	t.Fatalf("%q is not on screen:\n%s", s, screenText(m))
	return ""
}

func rowOf(t *testing.T, m *model, text string) int {
	t.Helper()
	for i := 0; i < m.dv.Len(); i++ {
		if s, _ := m.dv.TextAt(i); s == text {
			return i
		}
	}
	t.Fatalf("%q is not in the diff", text)
	return 0
}

func TestCommentInlineInDiff(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter")
	m.moveCursor(rowOf(t, m, "first edit"))
	press(m, "A")
	if got := under(t, m, "first edit"); !strings.Contains(got, "Comment on line 5") {
		t.Fatalf("the box should open under the line, got %q", got)
	}
	typeText(m, "why this")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlJ})
	typeText(m, "and quickly")
	if v := screenText(m); !strings.Contains(v, "│  why this") || !strings.Contains(v, "│  and quickly") {
		t.Fatalf("typing shows in the box:\n%s", v)
	}
	press(m, "enter")
	ns := m.rev.Notes()
	if len(ns) != 1 || ns[0].Ref != "big.txt:5" || ns[0].Note != "why this\nand quickly" || ns[0].Body != "+first edit" {
		t.Fatalf("notes = %+v", ns)
	}
	if got := under(t, m, "first edit"); !strings.Contains(got, "Comment on line 5") || !strings.Contains(screenText(m), "A edit") {
		t.Errorf("a saved comment stays under its line:\n%s", screenText(m))
	}
	if md := formatNotes(ns); !strings.Contains(md, "> why this\n> and quickly\n\n```diff\n+first edit") {
		t.Errorf("prompt:\n%s", md)
	}

	// The file moves on; the comment follows its line.
	b, _ := os.ReadFile(filepath.Join(repo, "big.txt"))
	write(t, repo, "big.txt", "new top\n"+string(b))
	press(m, "r")
	drive(m, m.refreshNow(true))
	drive(m, m.requestDiff())
	if m.dv.LineAt(rowOf(t, m, "first edit")) != 6 {
		t.Fatal("the diff did not reload")
	}
	if got := under(t, m, "first edit"); !strings.Contains(got, "Comment on line 5") {
		t.Errorf("after an edit above: %q\n%s", got, screenText(m))
	}

	// A on it edits, and ctrl+x there deletes.
	m.moveCursor(rowOf(t, m, "first edit"))
	press(m, "A")
	typeText(m, "!")
	press(m, "enter")
	if ns := m.rev.Notes(); len(ns) != 1 || ns[0].Note != "why this\nand quickly!" {
		t.Fatalf("edited = %+v", ns)
	}
	press(m, "A")
	press(m, "esc")
	if len(m.rev.Notes()) != 1 {
		t.Error("esc keeps the comment")
	}
	press(m, "A")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlX})
	if len(m.rev.Notes()) != 0 || strings.Contains(screenText(m), "Comment on line") {
		t.Errorf("deleted: %+v\n%s", m.rev.Notes(), screenText(m))
	}
}

func TestCommentOnRemovedLineSelectionAndSplit(t *testing.T) {
	m, _ := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter")
	m.moveCursor(rowOf(t, m, "line Ae"))
	press(m, "A", "enter")
	n := m.rev.Notes()[0]
	if !n.Old || n.Line != 5 || !strings.Contains(under(t, m, "line Ae"), "removed line 5") {
		t.Fatalf("note = %+v\n%s", n, screenText(m))
	}
	m.moveCursor(rowOf(t, m, "line Ac"))
	press(m, "V", "down", "A")
	if !strings.Contains(under(t, m, "line Ad"), "Comment on lines 3-4") {
		t.Fatalf("under the last selected line:\n%s", screenText(m))
	}
	press(m, "enter")
	m.layout = layoutSplit
	m.relayout()
	if v := screenText(m); !strings.Contains(v, "removed line 5") || !strings.Contains(v, "lines 3-4") {
		t.Errorf("side by side:\n%s", v)
	}
}

func TestCommentOnWholeFile(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "A")
	typeText(m, "split it up")
	press(m, "enter")
	n := m.rev.Notes()[0]
	if n.Ref != "big.txt" || n.Body != "" || !strings.Contains(screenText(m), "Comment on this file") {
		t.Fatalf("note = %+v\n%s", n, screenText(m))
	}
	if md := formatNotes([]review.Note{n, n}); md != "### 1. `big.txt`\n> split it up\n\n\n### 2. `big.txt`\n> split it up\n" {
		t.Errorf("prompt = %q", md)
	}
	press(m, "A")
	if !m.comp.editing {
		t.Error("A in the list again edits it")
	}
	press(m, "esc")

	// Any file, changed or not, and one that isn't text.
	if err := os.WriteFile(filepath.Join(repo, "data.bin"), []byte{0, 1, 2, 0, 9}, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"big.txt", "data.bin"} {
		drive(m, m.openFiles(repo, true, f, 0, false))
		m.fs.focusPreview = false
		press(m, "A")
		if !m.comp.active || !strings.Contains(screenText(m), "Comment on this file") {
			t.Fatalf("%s in Files:\n%s", f, screenText(m))
		}
		press(m, "enter")
	}
	if ns := m.rev.Notes(); len(ns) != 2 || ns[1].Ref != "data.bin" {
		t.Errorf("notes = %+v", ns)
	}
}

func TestCommentInFilePreviewShowsInDiffToo(t *testing.T) {
	m, repo := reviewModel(t)
	drive(m, m.openFiles(repo, true, "big.txt", 0, false))
	m.fs.focusPreview = true
	m.pv.moveCursor(4, m.diffRows())
	press(m, "A")
	typeText(m, "from the file")
	press(m, "enter")
	if got := under(t, m, "first edit"); !strings.Contains(got, "Comment on line 5") {
		t.Fatalf("preview: %q\n%s", got, screenText(m))
	}
	// The last line, at the bottom: its box has to be on screen too.
	press(m, "G", "A")
	typeText(m, "the end")
	press(m, "enter")
	if v := screenText(m); !strings.Contains(v, "the end") {
		t.Errorf("last line:\n%s", v)
	}
	drive(m, m.openView(repo, true, "changes"))
	selectFile(t, m, "big.txt")
	if got := under(t, m, "first edit"); !strings.Contains(got, "Comment on line 5") {
		t.Errorf("diff: %q\n%s", got, screenText(m))
	}
}

func TestDraftSurvivesItsFileGoingAway(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter")
	m.moveCursor(rowOf(t, m, "first edit"))
	press(m, "A")
	typeText(m, "keep me")
	gitIn(t, repo, "checkout", "-q", "big.txt")
	drive(m, m.refreshNow(true))
	if v := screenText(m); !strings.Contains(v, "keep me") {
		t.Fatalf("the draft should stay visible:\n%s", v)
	}
	press(m, "enter")
	if ns := m.rev.Notes(); len(ns) != 1 || ns[0].Note != "keep me" {
		t.Errorf("notes = %+v", ns)
	}
}

func TestCardsMath(t *testing.T) {
	c := cards{lines: map[int][]string{aboveRows: make([]string, 3), 2: make([]string, 4), 9: make([]string, 3)}}
	if got := c.span(0, 10); got != 20 {
		t.Errorf("span = %d", got)
	}
	if got := c.maxScroll(10, 5); got != 8 { // row 8, row 9 and its box
		t.Errorf("maxScroll = %d", got)
	}
	if got := c.reveal(2, 0, 10, 6); got != 1 {
		t.Errorf("reveal = %d", got)
	}
	for y, want := range map[int]int{0: 1, 1: 2, 5: 2, 6: 3} {
		if got := c.rowAt(1, y, 10); got != want {
			t.Errorf("rowAt(%d) = %d, want %d", y, got, want)
		}
	}
	if got := c.lastVisible(1, 10, 3); got != 2 {
		t.Errorf("lastVisible = %d", got)
	}
	none := cards{}
	if none.maxScroll(10, 4) != 6 || none.maxScroll(3, 4) != 0 || none.reveal(9, 0, 10, 4) != 6 {
		t.Error("without boxes rows are lines")
	}
}

func TestDeleteCommentWithoutOpeningIt(t *testing.T) {
	m, _ := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "A") // on the whole file
	typeText(m, "whole")
	press(m, "enter", "enter")
	m.moveCursor(rowOf(t, m, "first edit"))
	press(m, "A")
	typeText(m, "line")
	press(m, "enter", "j", "X")
	if len(m.rev.Notes()) != 2 {
		t.Fatal("X on a line without a comment deletes nothing")
	}
	press(m, "k", "X")
	if ns := m.rev.Notes(); len(ns) != 1 || ns[0].Note != "whole" {
		t.Fatalf("X on the line: %+v", ns)
	}
	press(m, "tab", "X")
	if len(m.rev.Notes()) != 0 {
		t.Error("X in the file list deletes the comment on the file")
	}
}
