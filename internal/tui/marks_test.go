package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/review"
)

func gitOut(t *testing.T, repo string, args ...string) string {
	t.Helper()
	return strings.TrimRight(gitIn(t, repo, args...), "\n")
}

func body(t *testing.T, repo, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repo, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// choose runs the open picker's row that contains text.
func choose(t *testing.T, m *model, text string) {
	t.Helper()
	if !m.pal.open {
		t.Fatalf("no picker is open for %q: %s", text, m.flash)
	}
	for i, c := range m.pal.shown {
		if strings.Contains(c.name, text) {
			m.pal.cur = i
			press(m, "enter")
			return
		}
	}
	t.Fatalf("%q is not in %q: %+v", text, m.pal.title, m.pal.shown)
}

func names(cs []command) (out []string) {
	for _, c := range cs {
		out = append(out, c.name)
	}
	return out
}

func reload(m *model) { drive(m, m.refreshNow(true)) }

func TestSelectSeveralFiles(t *testing.T) {
	m, repo := reviewModel(t) // a.txt and big.txt changed
	write(t, repo, "new.log", "log\n")
	write(t, repo, "x/other.txt", "o\n")
	reload(m)
	selectFile(t, m, "a.txt")
	press(m, "V", "V")
	if len(m.marked()) != 2 || m.rows[m.ccur].file.Path != "new.log" {
		t.Fatalf("V selects and moves on: %+v at %q", m.marked(), m.rows[m.ccur].file.Path)
	}
	if v := screenText(m); strings.Count(v, "● M") != 2 || !strings.Contains(v, "space stage 2 files") {
		t.Errorf("the list shows what is selected:\n%s", v)
	}
	press(m, "esc")
	if len(m.marks) != 0 || m.mode != modeChanges {
		t.Fatal("esc clears the selection first")
	}

	selectFile(t, m, "a.txt")
	press(m, "V", "V", "space")
	if got := gitOut(t, repo, "diff", "--cached", "--name-only"); got != "a.txt\nbig.txt" {
		t.Fatalf("staged %q", got)
	}
	if len(m.marks) != 0 {
		t.Error("files that moved to Staged are no longer selected")
	}
	for i, r := range m.rows {
		if r.isFile() && r.sec == secStaged {
			m.ccur = i
			drive(m, m.selectionChanged())
			break
		}
	}
	press(m, "V", "V", "D")
	if m.prompt.active || !strings.Contains(m.flash, "nothing to discard") {
		t.Errorf("D on staged files does nothing: %q", m.flash)
	}
	press(m, "u")
	if got := gitOut(t, repo, "diff", "--cached", "--name-only"); got != "" {
		t.Fatalf("still staged: %q", got)
	}

	// A file that changed after it was selected is left out.
	selectFile(t, m, "a.txt")
	press(m, "V", "V")
	write(t, repo, "a.txt", "an agent was here\n")
	press(m, "s")
	if got := gitOut(t, repo, "diff", "--cached", "--name-only"); got != "big.txt" {
		t.Errorf("staged %q", got)
	}
	gitIn(t, repo, "reset", "-q")
	reload(m)

	// Discard, and one z for all of it.
	selectFile(t, m, "big.txt")
	press(m, "V", "V", "D")
	if !strings.Contains(m.prompt.title, "Discard changes in 1 file and delete 1 untracked? z undoes it.") {
		t.Fatalf("question = %q", m.prompt.title)
	}
	press(m, "y")
	if got := gitOut(t, repo, "status", "--porcelain", "-uall"); got != " M a.txt\n?? x/other.txt" {
		t.Fatalf("after discarding: %q", got)
	}
	press(m, "z")
	if got := gitOut(t, repo, "status", "--porcelain", "-uall"); !strings.Contains(got, "big.txt") || !strings.Contains(got, "new.log") {
		t.Errorf("after undo: %q", got)
	}

	// x marks them all, and again none.
	selectFile(t, m, "big.txt")
	press(m, "V", "V", "x")
	if !m.fileReviewed(repo, "big.txt") || !m.fileReviewed(repo, "new.log") || m.fileReviewed(repo, "a.txt") {
		t.Error("the selected files are reviewed")
	}
}

func TestCommentOnSeveralFiles(t *testing.T) {
	m, _ := reviewModel(t)
	selectFile(t, m, "a.txt")
	press(m, "V", "V", "A")
	typeText(m, "add tests")
	press(m, "enter")
	ns := m.rev.Notes()
	if len(ns) != 2 || ns[0].Note != "add tests" || ns[1].Note != "add tests" || len(m.marks) != 0 {
		t.Fatalf("notes = %+v", ns)
	}
	md := formatNotes(append(ns, review.Note{Repo: ns[0].Repo, Ref: "z", Path: "z", Note: "else"}))
	if !strings.Contains(md, "`big.txt`") || !strings.Contains(md, "`, `") || strings.Count(md, "add tests") != 1 || !strings.Contains(md, "### 2. `z`") {
		t.Errorf("one comment is one item:\n%s", md)
	}
}

func TestMoveBetweenComments(t *testing.T) {
	m, _ := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter")
	for _, l := range []string{"first edit", "second edit"} {
		m.moveCursor(rowOf(t, m, l))
		press(m, "A", "enter")
	}
	at := func() string { s, _ := m.cursorText(); return s }
	press(m, "(")
	if at() != "first edit" {
		t.Fatalf("at %q", at())
	}
	press(m, "(")
	if !strings.Contains(m.flash, "no more comments") {
		t.Errorf("flash = %q", m.flash)
	}

	// From another file, and back.
	press(m, "esc")
	selectFile(t, m, "a.txt")
	press(m, ")")
	if m.rows[m.ccur].file.Path != "big.txt" || !m.focusDiff || at() != "first edit" {
		t.Fatalf("on %q at %q", m.rows[m.ccur].file.Path, at())
	}
	press(m, ")")
	if at() != "second edit" {
		t.Errorf("at %q", at())
	}
	press(m, "X")
	if len(m.rev.Notes()) != 1 {
		t.Error("X deletes the one it went to")
	}

	// In Files.
	press(m, "2")
	drive(m, m.selectFileInTree("a.txt", 1, false))
	press(m, ")")
	if m.mode != modeFiles || m.pv.relPath != "big.txt" || !m.fs.focusPreview || m.pv.doc.LineAt(m.pv.cur) != 5 {
		t.Errorf("Files shows %q line %d", m.pv.relPath, m.pv.doc.LineAt(m.pv.cur))
	}
}

func TestIgnoreUntracked(t *testing.T) {
	m, repo := reviewModel(t)
	write(t, repo, "out/logs/run.log", "x")
	reload(m)
	selectFile(t, m, "a.txt")
	press(m, "i")
	if m.pal.open {
		t.Fatal("tracked files cannot be ignored")
	}
	selectFile(t, m, "out/logs/run.log")
	press(m, "i")
	if got := names(m.pal.shown); !slices.Equal(got, []string{"/out/logs/run.log", "/out/logs/", "/out/", "*.log"}) {
		t.Fatalf("choices = %q", got)
	}
	choose(t, m, "*.log")
	if body(t, repo, ".gitignore") != "*.log\n" {
		t.Errorf(".gitignore = %q", body(t, repo, ".gitignore"))
	}
	for _, r := range m.rows {
		if strings.HasSuffix(r.file.Path, ".log") {
			t.Error("it should leave the list")
		}
	}
}

func conflictModel(t *testing.T) (m *model, repo string) {
	t.Helper()
	m, repo = reviewModel(t)
	gitIn(t, repo, "commit", "-qam", "edits")
	gitIn(t, repo, "switch", "-qc", "topic", "HEAD~1")
	lines := numbered(60)
	lines[4], lines[50] = "topic one", "topic two"
	write(t, repo, "big.txt", strings.Join(lines, "\n")+"\n")
	write(t, repo, "a.txt", "topic\n")
	gitIn(t, repo, "commit", "-qam", "topic")
	gitIn(t, repo, "switch", "-q", "main")
	if out, err := exec.Command("git", "-C", repo, "-c", "user.email=t@t", "-c", "user.name=t", "merge", "topic").CombinedOutput(); err == nil {
		t.Fatalf("no conflict: %s", out)
	}
	m.selKey, m.ccur = "", 0
	reload(m)
	return m, repo
}

func TestResolveConflicts(t *testing.T) {
	m, repo := conflictModel(t)
	selectFile(t, m, "a.txt")
	press(m, "n")
	if s, _ := m.cursorText(); s != "<<<<<<< HEAD" || !m.focusDiff {
		t.Fatalf("n goes to the conflict, got %q\n%s", s, screenText(m))
	}
	if !strings.Contains(screenText(m), "t take a side") {
		t.Errorf("hints:\n%s", screenText(m))
	}
	press(m, "n", "n")
	if m.rows[m.ccur].file.Path != "big.txt" {
		t.Fatalf("n goes on to the next file, on %q", m.rows[m.ccur].file.Path)
	}
	if line := m.dv.LineAt(m.dcur); line < 40 {
		t.Fatalf("on the second conflict, at line %d", line)
	}
	press(m, "t")
	if got := names(m.pal.shown); len(got) != 5 || got[0] != "Keep ours  (main)" || got[1] != "Keep theirs  (topic)" {
		t.Fatalf("choices = %q", got)
	}
	choose(t, m, "theirs")
	text := body(t, repo, "big.txt")
	if !strings.Contains(text, "topic two") || strings.Contains(text, "second edit") || len(git.FileConflicts(repo, "big.txt")) != 1 {
		t.Fatalf("one conflict is resolved:\n%s", text)
	}
	press(m, "z")
	if len(git.FileConflicts(repo, "big.txt")) != 2 {
		t.Error("z brings the conflict back")
	}

	// Staging a file with conflicts asks first.
	press(m, "space")
	if !m.prompt.active || !strings.Contains(m.prompt.title, "still has conflicts") {
		t.Fatalf("prompt = %+v", m.prompt.title)
	}
	press(m, "n")

	// The whole file, from the list.
	press(m, "esc", "t")
	if len(m.pal.shown) != 2 {
		t.Fatalf("choices = %q", names(m.pal.shown))
	}
	choose(t, m, "ours")
	if s := body(t, repo, "big.txt"); !strings.Contains(s, "second edit") || strings.Contains(s, "topic") {
		t.Errorf("ours:\n%s", s)
	}
	press(m, "space")
	if m.prompt.active {
		t.Error("nothing to ask now")
	}
	if got := gitOut(t, repo, "ls-files", "-u"); strings.Contains(got, "big.txt") {
		t.Errorf("space marks it as resolved: %s", got)
	}
}

func TestSideNamesInRebase(t *testing.T) {
	ours, theirs := sideNames("rebase", "HEAD", git.Conflict{Ours: "HEAD", Theirs: "ab12 fix"})
	if ours != "Keep ours  (what you rebase onto)" || theirs != "Keep theirs  (your commit ab12 fix)" {
		t.Errorf("%q %q", ours, theirs)
	}
}

func openLog(t *testing.T, m *model, subject string) {
	t.Helper()
	press(m, "3")
	for i, r := range m.rows {
		if r.commit.Subject == subject {
			m.ccur = i
			drive(m, m.selectionChanged())
			return
		}
	}
	t.Fatalf("%q is not in the log", subject)
}

func TestCommitMenu(t *testing.T) {
	m, repo := reviewModel(t)
	gitIn(t, repo, "config", "user.email", "t@t")
	gitIn(t, repo, "config", "user.name", "t")
	gitIn(t, repo, "commit", "-qam", "edits")
	reload(m)
	openLog(t, m, "big")

	// Restore, and undo from here.
	press(m, "o")
	if !strings.Contains(m.pal.title, "big") {
		t.Fatalf("title = %q", m.pal.title)
	}
	choose(t, m, "Restore big.txt")
	if !strings.Contains(m.prompt.title, "z undoes it") {
		t.Fatalf("prompt = %q", m.prompt.title)
	}
	press(m, "y")
	if strings.Contains(body(t, repo, "big.txt"), "first edit") {
		t.Fatal("the old version is back")
	}
	press(m, "z")
	if !strings.Contains(body(t, repo, "big.txt"), "first edit") {
		t.Error("z undoes it in Log too")
	}

	// Staged files join an older commit.
	write(t, repo, "extra.txt", "x\n")
	gitIn(t, repo, "add", "extra.txt")
	reload(m)
	openLog(t, m, "big")
	press(m, "o")
	choose(t, m, "Add 1 staged file")
	choose(t, m, "Make a fixup")
	if got := gitOut(t, repo, "log", "-1", "--format=%s"); got != "fixup! big" {
		t.Fatalf("head = %q (%s)", got, m.flash)
	}
	openLog(t, m, "big")
	press(m, "o")
	choose(t, m, "Fold 1 fixup commit")
	press(m, "y")
	if got := gitOut(t, repo, "log", "--format=%s"); got != "edits\nbig\ninit" {
		t.Errorf("log = %q", got)
	}
	if got := gitOut(t, repo, "show", "--name-only", "--format=", "HEAD~1"); !strings.Contains(got, "extra.txt") {
		t.Errorf("big has %q", got)
	}

	// Cherry-pick, both ways.
	gitIn(t, repo, "branch", "topic", "HEAD~2")
	m.gitInfo(repo).branches = nil
	reload(m)
	openLog(t, m, "big")
	press(m, "o")
	choose(t, m, "onto another branch")
	choose(t, m, "topic")
	press(m, "y")
	if got := gitOut(t, repo, "log", "--format=%s", "topic"); got != "big\ninit" || gitOut(t, repo, "branch", "--show-current") != "topic" {
		t.Fatalf("topic = %q (%s)", got, m.flash)
	}
	runPalette(t, m, "cherry-pick from")
	choose(t, m, "main")
	if got := names(m.pal.shown); !slices.Equal(got, []string{"edits"}) {
		t.Fatalf("only what topic lacks: %q", got)
	}
	choose(t, m, "edits")
	if got := gitOut(t, repo, "log", "-1", "--format=%s"); got != "edits" {
		t.Errorf("head = %q", got)
	}
}

func TestPaletteOpensShort(t *testing.T) {
	m, _ := reviewModel(t)
	m.openPalette()
	short := len(m.pal.shown)
	if short > 50 || m.pal.more < 30 || !strings.Contains(screenText(m), "type to search") {
		t.Errorf("opens with %d, %d more:\n%s", short, m.pal.more, screenText(m))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("rename branch")})
	if len(m.pal.shown) == 0 || !strings.HasPrefix(m.pal.shown[0].name, "Rename branch") {
		t.Errorf("typing finds the rest: %q", names(m.pal.shown))
	}
	for id := range minorActions {
		if !slices.ContainsFunc(registry, func(a action) bool { return a.id == id }) {
			t.Errorf("no action %q", id)
		}
	}
}
