package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func menuNames(m *model) string {
	var out []string
	for _, c := range m.pal.all {
		out = append(out, c.name)
	}
	return strings.Join(out, "\n")
}

func TestOpenTheFileFromADiff(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter")
	m.moveCursor(rowOf(t, m, "second edit"))
	press(m, "enter")
	if m.mode != modeFiles || m.pv.relPath != "big.txt" || !m.fs.focusPreview || m.pv.doc.LineAt(m.pv.cur) != 51 {
		t.Fatalf("enter in a diff: mode %v file %q line %d", m.mode, m.pv.relPath, m.pv.doc.LineAt(m.pv.cur))
	}
	press(m, "1")
	if r, _ := m.currentRow(); m.mode != modeChanges || r.file.Path != "big.txt" {
		t.Errorf("1 goes back to the same file, got %+v", r.file)
	}

	// A commit's diff works the same, and says so when the file is gone.
	press(m, "3")
	for i, r := range m.rows {
		if r.sec == secHistory && r.commit.Subject == "big" {
			m.ccur = i
		}
	}
	drive(m, m.selectionChanged())
	press(m, "enter")
	m.moveCursor(rowOf(t, m, "line Ab"))
	press(m, "enter")
	if m.mode != modeFiles || m.pv.relPath != "big.txt" {
		t.Fatalf("from the log: mode %v file %q", m.mode, m.pv.relPath)
	}
	press(m, "3", "enter")
	if err := os.Remove(filepath.Join(repo, "big.txt")); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < m.dv.Len(); i++ {
		if m.dv.FileAt(i) == "big.txt" {
			m.moveCursor(i)
		}
	}
	press(m, "enter")
	if m.mode != modeLog || !strings.Contains(m.flash, "isn't on disk") {
		t.Errorf("a missing file: mode %v flash %q", m.mode, m.flash)
	}
}

func TestFileMenu(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter", "o")
	if !m.pal.open || m.pal.title != "big.txt" {
		t.Fatalf("o opens a menu for the file, got %q", m.pal.title)
	}
	got := menuNames(m)
	for _, want := range []string{"Open in Files at this line", "Edit file at this line", "Open in the default app", "Show in file manager", "File history  big.txt", "Copy relative path", "Open repo folder"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "Delete") {
		t.Error("files are deleted from Files only")
	}
	press(m, "esc")
	drive(m, m.openFiles(repo, true, "big.txt", 0, true))
	press(m, "o")
	if got := menuNames(m); !strings.Contains(got, "Rename") || strings.Contains(got, "Open in Files") {
		t.Errorf("in Files:\n%s", got)
	}
}
