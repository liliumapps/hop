package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/state"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func write(t *testing.T, dir, name, text string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func numbered(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "line " + string(rune('A'+i/26)) + string(rune('a'+i%26))
	}
	return out
}

// reviewModel opens Changes on a repo with a two-hunk file and a one-line file.
func reviewModel(t *testing.T) (m *model, repo string) {
	t.Helper()
	repo = gitRepo(t)
	if r, err := filepath.EvalSymlinks(repo); err == nil {
		repo = r
	}
	lines := numbered(60)
	write(t, repo, "big.txt", strings.Join(lines, "\n")+"\n")
	gitIn(t, repo, "add", "big.txt")
	gitIn(t, repo, "commit", "-q", "-m", "big")
	lines[4], lines[50] = "first edit", "second edit"
	write(t, repo, "big.txt", strings.Join(lines, "\n")+"\n")
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m = newModel(Env{Index: ix, Usage: place.Usage{}, SnapDir: t.TempDir(), WideAt: 200})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)
	drive(m, m.openChanges(repo))
	return m, repo
}

func press(m *model, keys ...string) {
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "space":
			msg = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "ctrl+t":
			msg = tea.KeyMsg{Type: tea.KeyCtrlT}
		}
		_, cmd := m.Update(msg)
		drive(m, cmd)
	}
}

func selectFile(t *testing.T, m *model, name string) {
	t.Helper()
	for i, r := range m.rows {
		if r.isFile() && r.file.Path == name {
			m.ccur = i
			drive(m, m.selectionChanged())
			return
		}
	}
	t.Fatalf("%s is not in the sidebar", name)
}

func screenText(m *model) string { return ansi.Strip(m.View()) }

func TestDiffFollowsTheFileAndKeepsThePlace(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "big.txt")
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 12})
	press(m, "enter", "n", "n")
	text, _ := m.cursorText()
	if text == "" || m.dv.HunkAt(m.dcur) != 1 {
		t.Fatalf("cursor should be in the second hunk: %q hunk %d", text, m.dv.HunkAt(m.dcur))
	}
	screenRow := m.dcur - m.dscroll

	// Another edit above the cursor, with the status staying "M".
	b, _ := os.ReadFile(filepath.Join(repo, "big.txt"))
	write(t, repo, "big.txt", strings.Replace(string(b), "line Ba\n", "an agent edit\nand one more\n", 1))
	drive(m, m.refreshNow(false))
	if !strings.Contains(m.raw, "an agent edit") {
		t.Fatal("the diff should pick up the new edit")
	}
	if now, _ := m.cursorText(); now != text || m.dcur-m.dscroll != screenRow {
		t.Errorf("cursor moved from %q (row %d) to %q (row %d)", text, screenRow, now, m.dcur-m.dscroll)
	}
	if !strings.Contains(m.flash, "changed on disk") {
		t.Errorf("flash = %q", m.flash)
	}
	seq := m.dscroll
	drive(m, m.refreshNow(false)) // nothing changed: nothing moves
	if m.dscroll != seq {
		t.Error("an unchanged diff must not scroll")
	}
}

func TestStagingRefusesWhatWasNotSeen(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "a.txt")
	write(t, repo, "a.txt", "sneaky\n")
	press(m, "space")
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 0 {
		t.Fatal("a file that changed after it was shown must not be staged")
	}
	if !m.resultFailed || !strings.Contains(m.resultText, "changed after you saw it") {
		t.Errorf("result = %q", m.resultText)
	}
	if !strings.Contains(screenText(m), "+sneaky") {
		t.Error("the diff should show the new contents")
	}
	press(m, "space")
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 1 {
		t.Error("staging what is on screen should work")
	}
}

func TestReviewMarks(t *testing.T) {
	m, repo := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter", "x")
	if !m.dv.Done[0] || m.dv.Done[1] || m.dv.HunkAt(m.dcur) != 1 {
		t.Fatalf("x should mark the hunk and go to the next: done=%v at %d", m.dv.Done, m.dv.HunkAt(m.dcur))
	}
	press(m, "x")
	if !m.fileReviewed(repo, "big.txt") {
		t.Fatal("a file is reviewed once all its hunks are")
	}
	if r, _ := m.currentRow(); r.file.Path != "a.txt" {
		t.Errorf("should move on to the next file, at %q", r.file.Path)
	}
	if v := screenText(m); !strings.Contains(v, "1/2 reviewed") {
		t.Errorf("progress missing:\n%s", v)
	}
	press(m, "x") // one hunk, so the whole file
	if v := screenText(m); !strings.Contains(v, "2/2 reviewed") {
		t.Errorf("all reviewed:\n%s", v)
	}
	// Editing a reviewed file makes it unreviewed; the untouched hunk stays done.
	b, _ := os.ReadFile(filepath.Join(repo, "big.txt"))
	write(t, repo, "big.txt", strings.Replace(string(b), "second edit", "third edit", 1))
	selectFile(t, m, "big.txt")
	drive(m, m.refreshNow(false))
	if m.fileReviewed(repo, "big.txt") {
		t.Error("an edited file needs another review")
	}
	if !m.dv.Done[0] || m.dv.Done[1] {
		t.Errorf("only the edited hunk should be open: %v", m.dv.Done)
	}
}

func TestSinceLastLook(t *testing.T) {
	m, repo := reviewModel(t)
	for _, r := range m.rows {
		if r.since {
			t.Fatal("the first look has nothing to compare with")
		}
	}
	write(t, repo, "new.txt", "fresh\n")
	m.state(repo).since.next = time.Time{}
	drive(m, m.refreshNow(false))
	press(m, "L")
	if r, _ := m.currentRow(); !r.since || r.count != 1 {
		t.Fatalf("L should select what is new: %+v", r)
	}
	v := screenText(m)
	if !strings.Contains(v, "+fresh") && !strings.Contains(v, "fresh") || strings.Contains(v, "first edit") {
		t.Errorf("only the new file belongs here:\n%s", v)
	}
	press(m, "M")
	for _, r := range m.rows {
		if r.since {
			t.Error("M should clear it")
		}
	}
	// Committing work that was seen adds nothing new.
	gitIn(t, repo, "add", "-A")
	gitIn(t, repo, "commit", "-q", "-m", "all")
	m.state(repo).since.next = time.Time{}
	drive(m, m.refreshNow(false))
	if n := m.state(repo).since.n; n != 0 {
		t.Errorf("a commit alone is not a change: %d", n)
	}
}

func TestDiscardAndUndo(t *testing.T) {
	m, repo := reviewModel(t)
	read := func() string { b, _ := os.ReadFile(filepath.Join(repo, "big.txt")); return string(b) }
	before := read()
	selectFile(t, m, "big.txt")
	press(m, "D")
	if !m.prompt.confirm {
		t.Fatal("discarding asks first")
	}
	press(m, "y")
	if strings.Contains(read(), "first edit") {
		t.Fatal("not discarded")
	}
	if !strings.Contains(m.resultText, "z undoes it") {
		t.Errorf("result = %q", m.resultText)
	}
	press(m, "z")
	if read() != before {
		t.Fatalf("undo should bring the file back; result %q", m.resultText)
	}
	press(m, "z")
	if read() != before {
		t.Error("a second undo must change nothing")
	}
}

func TestStageSelectedLines(t *testing.T) {
	m, repo := reviewModel(t)
	lines := numbered(60)
	lines[4] = "first edit\nextra one\nextra two"
	write(t, repo, "big.txt", strings.Join(lines, "\n")+"\n")
	drive(m, m.refreshNow(false))
	selectFile(t, m, "big.txt")
	press(m, "enter")
	for i := 0; i < m.dv.Len(); i++ {
		if s, _ := m.dv.TextAt(i); s == "extra one" {
			m.moveCursor(i)
		}
	}
	press(m, "V", "s")
	got := gitIn(t, repo, "diff", "--cached")
	if !strings.Contains(got, "+extra one") || strings.Contains(got, "first edit") || strings.Contains(got, "extra two") {
		t.Fatalf("only the selected line should be staged:\n%s", got)
	}
}

func TestCommitKeyAndSidebarStats(t *testing.T) {
	m, repo := reviewModel(t)
	v := screenText(m)
	for _, want := range []string{"+2 −2", "+3 −3", "0/2 reviewed"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	selectFile(t, m, "a.txt")
	press(m, "space")
	m.resultText = "" // the job's result covers the keys for a moment
	if v := screenText(m); !strings.Contains(v, "c commit 1 staged") {
		t.Errorf("footer should offer the commit:\n%s", v)
	}
	press(m, "c")
	typeText(m, "from the key")
	press(m, "enter")
	if got := gitIn(t, repo, "log", "-1", "--format=%s"); strings.TrimSpace(got) != "from the key" {
		t.Errorf("commit = %q", got)
	}
}

func TestCleanChangesScreen(t *testing.T) {
	m, repo := reviewModel(t)
	gitIn(t, repo, "commit", "-qam", "all done")
	drive(m, m.refreshRepo(repo))
	v := screenText(m)
	for _, want := range []string{"Working tree clean", "LAST COMMIT", "all done", "NEXT", "B switch branch"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
}

func TestWorktreeDashboard(t *testing.T) {
	m, repo := reviewModel(t)
	dest := repo + "-agent"
	t.Cleanup(func() { os.RemoveAll(dest) })
	gitIn(t, repo, "worktree", "add", "-q", "-b", "agent/one", dest)
	write(t, dest, "made.txt", "by an agent\n")
	gitIn(t, dest, "add", ".")
	gitIn(t, dest, "commit", "-q", "-m", "agent commit")
	write(t, dest, "more.txt", "still working\n")
	press(m, "esc", "ctrl+t")
	v := screenText(m)
	for _, want := range []string{"Worktrees", "agent/one", "+1 commit", "+1 commit  1 ", "2 worktrees", "more.txt", "agent commit"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q:\n%s", want, v)
		}
	}
	press(m, "d")
	if m.prompt.active || !strings.Contains(m.flash, "uncommitted") {
		t.Errorf("a worktree with work in it stays: %q", m.flash)
	}
	press(m, "enter")
	if m.mode != modeChanges || m.repo != dest || m.trees.open {
		t.Fatalf("enter should review the worktree: %s", m.repo)
	}
	gitIn(t, dest, "add", "-A")
	gitIn(t, dest, "commit", "-q", "-m", "done")
	press(m, "W", "d")
	if !m.prompt.active {
		t.Fatalf("d should ask: %q", m.flash)
	}
	press(m, "y")
	if _, err := os.Stat(dest); err == nil {
		t.Error("worktree not removed")
	}
}

func TestPlacesGroupsAndFlash(t *testing.T) {
	ps := []place.Place{
		{Path: "/w/app", Name: "app", Kind: place.Group},
		{Path: "/w/app/api", Name: "api", Kind: place.Repo, Parent: "/w/app"},
		{Path: "/w/app/web", Name: "web", Kind: place.Repo, Parent: "/w/app"},
		{Path: "/w/app/web/pkg", Name: "web/pkg", Kind: place.Unit, Parent: "/w/app/web"},
	}
	m := newModel(Env{Index: place.NewIndex(ps, 1, nil), Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 20})
	m.Update(statusMsg{dir: "/w/app/api", st: git.Status{Branch: "main"}})
	m.Update(statusMsg{dir: "/w/app/web", st: git.Status{Branch: "feat", Touched: time.Now(), Files: []git.File{{Path: "x", X: '.', Y: 'M'}}}})
	v := screenText(m)
	if strings.Contains(v, "pkg") {
		t.Errorf("packages stay hidden until searched:\n%s", v)
	}
	if len(m.items) != 1 || !strings.Contains(v, "app") || !strings.Contains(v, "1 changed") || !strings.Contains(v, "2 repos") {
		t.Errorf("a workspace is one row:\n%s", v)
	}
	press(m, "tab")
	if v := screenText(m); len(m.items) != 1 || !strings.Contains(v, "● web") || !strings.Contains(v, "1 repo with changes") {
		t.Errorf("tab lists the changed repos themselves:\n%s", v)
	}
	press(m, "tab")
	typeText(m, "pkg")
	if v := screenText(m); !strings.Contains(v, "web/pkg") || !strings.Contains(v, "1 match") {
		t.Errorf("searching finds packages in a flat list:\n%s", v)
	}

	// A message leaves on its own; an older timer does not clear a newer one.
	m.flash = ""
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m.asked = true
	m.Update(indexMsg{m.ix})
	if m.flash != "found 4 places" {
		t.Fatalf("flash = %q", m.flash)
	}
	m.Update(flashClear{m.flashSeq - 1})
	if m.flash == "" {
		t.Error("an old timer cleared a new message")
	}
	m.Update(flashClear{m.flashSeq})
	if m.flash != "" {
		t.Error("the message should time out")
	}
	m.Update(indexMsg{m.ix})
	if m.flash != "" {
		t.Error("a background scan says nothing")
	}
}

func TestRecentSearches(t *testing.T) {
	m, repo := reviewModel(t)
	m.st = state.New()
	press(m, "4")
	typeText(m, "first edit")
	press(m, "enter")
	if len(m.sr.matches) != 1 {
		t.Fatalf("matches = %d", len(m.sr.matches))
	}
	m.sr = newSearchState()
	press(m, "1", "4")
	if v := screenText(m); !strings.Contains(v, "RECENT") || !strings.Contains(v, "first edit") {
		t.Fatalf("recent searches missing:\n%s", v)
	}
	press(m, "down", "enter")
	if m.sr.input.Value() != "first edit" || len(m.sr.matches) != 1 {
		t.Errorf("recent search not run: %q, %d", m.sr.input.Value(), len(m.sr.matches))
	}
	_ = repo
}

func TestScreensFitEverySize(t *testing.T) {
	m, _ := reviewModel(t)
	check := func(what string) {
		t.Helper()
		for _, sz := range [][2]int{{40, 10}, {80, 24}, {100, 30}, {220, 50}} {
			m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
			ls := strings.Split(screenText(m), "\n")
			if len(ls) != sz[1] {
				t.Errorf("%s at %v: %d lines", what, sz, len(ls))
			}
			for i, l := range ls {
				if visibleWidth(l) > sz[0] {
					t.Errorf("%s at %v: line %d is %d wide: %q", what, sz, i, visibleWidth(l), l)
				}
			}
		}
	}
	check("changes")
	press(m, "?")
	check("help")
	press(m, "esc", ":")
	check("palette")
	press(m, "esc", "W")
	check("worktrees")
	press(m, "esc", "3")
	check("log")
	press(m, "2")
	check("files")
	press(m, "4")
	check("search")
	press(m, "esc")
	check("places")
	press(m, "?")
	check("places help")
}

func TestPromptShowsTheHunkAsADiff(t *testing.T) {
	m, _ := reviewModel(t)
	selectFile(t, m, "big.txt")
	press(m, "enter")
	m.moveCursor(m.dv.Hunks()[0])
	it, ok := m.noteHere()
	if !ok || it.Lang != "diff" || it.Ref != "big.txt:2-8" {
		t.Fatalf("ok=%v lang=%q ref=%q", ok, it.Lang, it.Ref)
	}
	if !strings.HasPrefix(it.Body, " line Ab\n") || !strings.Contains(it.Body, "-line Ae\n+first edit\n") {
		t.Errorf("body:\n%s", it.Body)
	}
}

func TestWorkspaceRows(t *testing.T) {
	ps := []place.Place{
		{Path: "/w/ws", Name: "ws", Kind: place.Group},
		{Path: "/w/lib", Name: "lib", Kind: place.Repo},
		{Path: "/w/old", Name: "old", Kind: place.Repo},
	}
	for _, n := range []string{"fresh", "stale", "pulled", "broken", "clean"} {
		ps = append(ps, place.Place{Path: "/w/ws/src/" + n, Name: n, Kind: place.Repo, Parent: "/w/ws"})
	}
	usage := place.Usage{"/w/lib": {Count: 9, Last: 5}, "/w/ws/src/stale/deep": {Count: 1, Last: 8}, "/w/ws/src/pulled": {Count: 1, Last: 7}}
	m := newModel(Env{Index: place.NewIndex(ps, 1, nil), Usage: usage})
	m.Update(tea.WindowSizeMsg{Width: 180, Height: 30})
	day := 24 * time.Hour
	edited := func(ago time.Duration, conflict bool) git.Status {
		return git.Status{Branch: "mainline", Touched: time.Now().Add(-ago), Files: []git.File{{Path: "x", X: '.', Y: 'M', Conflict: conflict}}}
	}
	m.state("/w/ws/src/pulled").newUp = 2
	for dir, st := range map[string]git.Status{
		"/w/lib":           {Branch: "main"},
		"/w/ws/src/fresh":  edited(day, false),
		"/w/ws/src/stale":  edited(30*day, false),
		"/w/ws/src/pulled": {Branch: "topic", Behind: 2, Touched: time.Now().Add(-60 * day)},
		"/w/ws/src/broken": edited(3*day, true),
		"/w/ws/src/clean":  {Branch: "mainline"},
	} {
		m.Update(statusMsg{dir: dir, st: st})
	}
	list := func() string { return ansi.Strip(strings.Join(m.listBody(90, 28), "\n")) }
	inOrder := func(v string, wants ...string) {
		t.Helper()
		at := -1
		for _, want := range wants {
			i := strings.Index(v[at+1:], want)
			if i < 0 {
				t.Fatalf("%q missing or out of order:\n%s", want, v)
			}
			at += 1 + i
		}
	}
	// Last used first, counting any repo in a workspace; then by name.
	inOrder(list(), "ws", "1 conflict", "5 repos", "lib", "old")
	if len(m.items) != 3 {
		t.Errorf("rows:\n%s", list())
	}
	m.pins = place.Pins{"/w/ws/src/clean"}
	m.rebuild()
	inOrder(list(), "★clean", "ws", "ws", "lib")
	m.pins = nil
	m.enterScope(m.items[1])
	v := list()
	inOrder(v, "stale", "pulled", "broken", "clean", "fresh")
	if strings.Contains(v, "mainline") || !strings.Contains(v, "topic") {
		t.Errorf("only unusual branches show:\n%s", v)
	}
}

func TestSpaceAroundThingsAndClicks(t *testing.T) {
	m, _ := reviewModel(t)
	click := func(x, y int) {
		_, cmd := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		drive(m, cmd)
	}
	// find is where text is on the terminal.
	find := func(text string) (x, y int) {
		t.Helper()
		for y, l := range strings.Split(screenText(m), "\n") {
			if i := strings.Index(l, text); i >= 0 {
				return ansi.StringWidth(l[:i]), y
			}
		}
		t.Fatalf("%q is not on screen:\n%s", text, screenText(m))
		return 0, 0
	}
	for _, sz := range [][2]int{{100, 30}, {150, 30}, {100, 40}, {150, 40}} {
		m.Update(tea.WindowSizeMsg{Width: sz[0], Height: sz[1]})
		press(m, "g", "g")
		for _, name := range []string{"a.txt", "big.txt"} {
			x, y := find("M " + name)
			click(x+2, y)
			if r, _ := m.currentRow(); r.file.Path != name {
				t.Errorf("%v: clicking %s selected %q", sz, name, r.file.Path)
			}
		}
		x, y := find("first edit")
		click(x, y)
		if text, _ := m.cursorText(); !m.focusDiff || text != "first edit" {
			t.Errorf("%v: clicking a diff line put the cursor on %q", sz, text)
		}
		m.focusDiff = false
	}
	second := func() string { return strings.TrimSpace(strings.Split(screenText(m), "\n")[2]) }
	if l := second(); l != "│" {
		t.Errorf("a large window has space under the top rule, not %q", l)
	}
	m.env.Compact = true
	m.Update(tea.WindowSizeMsg{Width: 150, Height: 40})
	if l := second(); !strings.Contains(l, "CHANGES") {
		t.Errorf("compact starts right under the top rule, not with %q", l)
	}
}

func TestChangeLines(t *testing.T) {
	var files []git.File
	for _, p := range []string{"docs/a.png", "docs/b.png", "go.sum", "src/main.go", "z.go"} {
		files = append(files, git.File{Path: p, X: '.', Y: 'M'})
	}
	stats := git.Stats{Unstaged: map[string]git.LineStat{"src/main.go": {Added: 3, Removed: 1}}}
	got := ansi.Strip(strings.Join(changeLines(files, stats, 60, 10), "\n"))
	at := -1
	for _, want := range []string{"M src/main.go", "+3 −1", "M z.go", "M docs/", "2 images", "M go.sum"} {
		i := strings.Index(got, want)
		if i <= at {
			t.Fatalf("%q missing or out of order:\n%s", want, got)
		}
		at = i
	}
	if got := ansi.Strip(strings.Join(changeLines(files, stats, 60, 2), "\n")); !strings.Contains(got, "… 4 more") {
		t.Errorf("the files left out are counted:\n%s", got)
	}
}
