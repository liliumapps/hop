package tui

import (
	"context"
	"errors"
	"fmt"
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
)

func gitRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	run("add", "a.txt")
	run("commit", "-q", "-m", "init")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644)
	return dir
}

// drive runs cmd and feeds resulting messages back, like the runtime would.
func drive(m *model, cmd tea.Cmd) {
	for depth := 0; cmd != nil && depth < 20; depth++ {
		msg := cmd()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				drive(m, c)
			}
			return
		}
		if msg == nil {
			return
		}
		switch msg.(type) {
		case spinTick, resultClear, blameTick:
			return // timers: not needed to reach the next state
		}
		_, cmd = m.Update(msg)
	}
}

func TestListAndChanges(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{
		{Path: repo, Name: "demo", Kind: place.Repo},
		{Path: "/nowhere/other", Name: "other", Kind: place.Repo},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{repo: {Count: 1, Last: 1}}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	drive(m, cmd)

	view := ansi.Strip(m.View())
	lines := strings.Split(view, "\n")
	if len(lines) != maxRows+2 {
		t.Errorf("list should be %d lines, got %d:\n%s", maxRows+2, len(lines), view)
	}
	if !strings.Contains(lines[0], "›") {
		t.Errorf("input should be the first line:\n%s", view)
	}
	// Visited place is the best match, on the first row under the input.
	if !strings.Contains(lines[1], "demo") || !strings.Contains(lines[1], "main ●1") {
		t.Errorf("best match should be on top:\n%s", view)
	}
	if p, _ := m.selected(); p.Path != repo {
		t.Fatalf("selection = %q", p.Path)
	}

	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	drive(m, cmd)
	view = ansi.Strip(m.View())
	for _, want := range []string{"CHANGES  1", "M a.txt", "+two", "+1 −1", "hunk 1/1"} {
		if !strings.Contains(view, want) {
			t.Errorf("changes view missing %q:\n%s", want, view)
		}
	}

	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	drive(m, cmd)
	if !strings.Contains(ansi.Strip(m.View()), "STAGED  1") {
		t.Errorf("space should stage:\n%s", ansi.Strip(m.View()))
	}
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 1 {
		t.Errorf("index not staged: %d", s)
	}

	_, _ = m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.result != repo || cmd == nil {
		t.Errorf("enter should choose the repo, got %q", m.result)
	}
}

func TestCapAndContext(t *testing.T) {
	var ps []place.Place
	for i := 0; i < 30; i++ {
		ps = append(ps, place.Place{Path: fmt.Sprintf("/far/r%02d", i), Name: fmt.Sprintf("r%02d", i), Kind: place.Repo})
	}
	ps = append(ps,
		place.Place{Path: "/near", Name: "near", Kind: place.Group},
		place.Place{Path: "/near/here", Name: "here", Kind: place.Repo, Parent: "/near"},
		place.Place{Path: "/near/sib", Name: "sib", Kind: place.Repo, Parent: "/near"},
	)
	ix := place.NewIndex(ps, 1, nil)
	here, _ := ix.Get("/near/here")
	m := newModel(Env{Index: ix, Usage: place.Usage{"/far/r17": {Count: 2, Last: time.Now().Unix()}}, Current: &here})
	if len(m.items) != maxRows || m.total != len(ps) {
		t.Fatalf("items %d total %d", len(m.items), m.total)
	}
	var got []string
	for _, p := range m.items[:4] {
		got = append(got, p.Path)
	}
	want := "/near/here /near /near/sib /far/r17"
	if strings.Join(got, " ") != want {
		t.Errorf("order = %v, want %s", got, want)
	}
}

func TestFilter(t *testing.T) {
	ix := place.NewIndex([]place.Place{
		{Path: "/a/lumen", Name: "lumen", Kind: place.Repo},
		{Path: "/a/kit", Name: "kit", Kind: place.Repo},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Query: "kit"})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 10})
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "kit") || strings.Contains(view, "lumen") {
		t.Errorf("filtered view:\n%s", view)
	}
}

func TestFullScreenPreview(t *testing.T) {
	repo := gitRepo(t)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Demo\n\nA small demo repo for tests.\n"), 0o644)
	ix := place.NewIndex([]place.Place{
		{Path: repo, Name: "demo", Kind: place.Repo},
		{Path: "/nowhere/other", Name: "other", Kind: place.Repo},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{repo: {Count: 1, Last: 1}}, Full: true})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)
	drive(m, m.previewCmd())
	view := ansi.Strip(m.View())
	lines := strings.Split(view, "\n")
	if len(lines) != 30 {
		t.Errorf("full screen should fill the terminal: %d lines", len(lines))
	}
	for _, want := range []string{"demo", "repo", "main", "Changes (2)", "M a.txt", "Recent commits", "init", "README", "A small demo repo"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}
	// Click the second row, then double-click it to go.
	m.Update(tea.MouseMsg{X: 3, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.cur != 1 {
		t.Fatalf("click should select row 2, cur = %d", m.cur)
	}
	_, cmd = m.Update(tea.MouseMsg{X: 3, Y: 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.result != "/nowhere/other" || cmd == nil {
		t.Errorf("double-click should choose, got %q", m.result)
	}
	// Narrow terminals drop the preview.
	m2 := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true})
	m2.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	if strings.Contains(ansi.Strip(m2.View()), "│") {
		t.Error("no preview divider expected at 80 columns")
	}
}

func TestPalette(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if !m.pal.open {
		t.Fatal("/ should open the palette with an empty filter")
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"Commands", "Go to demo", "Show changes", "Rescan for repos", "^r", "Quit"} {
		if !strings.Contains(view, want) {
			t.Errorf("palette missing %q:\n%s", want, view)
		}
	}
	// Filter and run "Show changes".
	for _, r := range "chang" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if len(m.pal.shown) == 0 || m.pal.shown[0].name != "Show changes" {
		t.Fatalf("filtered = %+v", m.pal.shown)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.pal.open || m.repo != repo {
		t.Fatalf("enter should run the command: open=%v repo=%q", m.pal.open, m.repo)
	}
	// In the changes view: stage all through the palette.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	for _, r := range "stage all" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 1 {
		t.Errorf("stage all staged %d files, want 1", s)
	}
	// With a filter typed, / is part of the query.
	m2 := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, Query: "src"})
	m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if m2.pal.open || m2.input.Value() != "src/" {
		t.Errorf("/ should type into a non-empty filter: open=%v value=%q", m2.pal.open, m2.input.Value())
	}
}

func TestNewFileTakesOverDiff(t *testing.T) {
	repo := gitRepo(t)
	os.WriteFile(filepath.Join(repo, "new.go"), []byte("package x\n\nfunc New() {}\n"), 0o644)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, WideAt: 60})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 20})
	drive(m, cmd)
	drive(m, m.openChanges(repo))
	for i := 0; i < 5 && (m.ccur >= len(m.rows) || m.rows[m.ccur].file.Path != "new.go"); i++ {
		drive(m, m.selectFile(1))
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "new file · 3 lines") || !strings.Contains(view, "▎ func New() {}") || strings.Contains(view, "+func") {
		t.Errorf("new file should show as a file:\n%s", view)
	}
}

func TestDiffCursor(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, WideAt: 500})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	drive(m, cmd)
	drive(m, m.openChanges(repo))
	m.Update(tea.KeyMsg{Type: tea.KeyTab}) // focus the diff
	if !m.focusDiff || m.dcur != 0 {
		t.Fatalf("focus=%v cur=%d", m.focusDiff, m.dcur)
	}
	// Rows: hunk header, -one, +two.
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if text, n := m.cursorText(); text != "two" || n != 1 {
		t.Errorf("cursor on %q line %d, want \"two\" 1", text, n)
	}
	if m.editLine() != 1 {
		t.Errorf("edit line = %d", m.editLine())
	}
	if !strings.Contains(m.View(), "\x1b[48;2;67;33;168m") {
		t.Error("cursor row should be highlighted")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown}) // stays on the last row
	if m.dcur != 2 {
		t.Errorf("cursor should stop at the last row, got %d", m.dcur)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab}) // back to files: no cursor drawn
	if strings.Contains(m.View(), "\x1b[48;2;67;33;168m") {
		t.Error("cursor hidden when the file list has focus")
	}
}

func TestFolderScope(t *testing.T) {
	ix := place.NewIndex([]place.Place{
		{Path: "/w", Name: "w", Kind: place.Group},
		{Path: "/w/lumen", Name: "lumen", Kind: place.Group, Parent: "/w"},
		{Path: "/w/lumen/Desk", Name: "Desk", Kind: place.Repo, Parent: "/w/lumen"},
		{Path: "/w/lumen/Files", Name: "Files", Kind: place.Repo, Parent: "/w/lumen"},
		{Path: "/w/kit", Name: "kit", Kind: place.Repo, Parent: "/w"},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, Query: "lumen"})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	if p, _ := m.selected(); p.Path != "/w/lumen" {
		t.Fatalf("selected %q", p.Path)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	var got []string
	for _, p := range m.items {
		got = append(got, p.Path)
	}
	if strings.Join(got, " ") != "/w/lumen/Desk /w/lumen/Files" || m.input.Value() != "" {
		t.Fatalf("inside lumen: %v query %q", got, m.input.Value())
	}
	if !strings.Contains(ansi.Strip(m.View()), "lumen › ") {
		t.Errorf("breadcrumb missing:\n%s", ansi.Strip(m.View()))
	}
	m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if p, _ := m.selected(); len(m.scopes) != 0 || m.input.Value() != "lumen" || p.Path != "/w/lumen" {
		t.Errorf("back: scopes %d query %q selected %q", len(m.scopes), m.input.Value(), p.Path)
	}
}

func typeText(m *model, s string) {
	for _, r := range s {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func runPalette(t *testing.T, m *model, query string) {
	t.Helper()
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if !m.pal.open {
		t.Fatal("palette did not open")
	}
	typeText(m, query)
	if len(m.pal.shown) == 0 {
		t.Fatalf("no command for %q", query)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
}

func TestGitSidebarAndCommands(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, WideAt: 500})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)
	drive(m, m.openChanges(repo))
	view := ansi.Strip(m.View())
	for _, want := range []string{"CHANGES  1", "HISTORY", "compare with base", "init", "M a.txt", "unstaged", "never fetched"} {
		if !strings.Contains(view, want) {
			t.Errorf("git view missing %q:\n%s", want, view)
		}
	}

	// Category search: "stage" lists Stage commands first.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	typeText(m, "stage")
	if c := m.pal.shown[0]; c.cat != "Stage" {
		t.Errorf("first for 'stage' = %s %s", c.cat, c.name)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Stage the hunk under the cursor, then commit through the prompt.
	runPalette(t, m, "stage hunk")
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 1 {
		t.Fatalf("hunk not staged: %d", s)
	}
	runPalette(t, m, "commit staged")
	if !m.prompt.active {
		t.Fatal("commit should ask for a message")
	}
	typeText(m, "Second commit")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if !strings.Contains(m.resultText, "committed") {
		t.Errorf("result = %q", m.resultText)
	}
	log, _ := git.Log(t.Context(), repo, 5, "")
	if len(log) != 2 || log[0].Subject != "Second commit" {
		t.Fatalf("log = %+v", log)
	}

	// The new commit is in History; selecting it shows its diff.
	for i, r := range m.rows {
		if r.sec == secHistory && r.commit.Subject == "Second commit" {
			m.ccur = i
		}
	}
	drive(m, m.selectionChanged())
	view = ansi.Strip(m.View())
	for _, want := range []string{"Second commit", "▸ a.txt", "+two"} {
		if !strings.Contains(view, want) {
			t.Errorf("commit view missing %q:\n%s", want, view)
		}
	}

	// Stash a change and see it listed.
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("three\n"), 0o644)
	drive(m, m.refreshRepo(repo))
	runPalette(t, m, "stash changes")
	typeText(m, "wip")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if !strings.Contains(ansi.Strip(m.View()), "STASHES  1") {
		t.Errorf("stash not listed:\n%s", ansi.Strip(m.View()))
	}

	// Dangerous commands confirm first.
	runPalette(t, m, "undo last")
	if !m.prompt.active || !m.prompt.confirm {
		t.Fatal("undo should confirm")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if log, _ := git.Log(t.Context(), repo, 5, ""); len(log) != 2 {
		t.Error("cancelled undo should keep the commit")
	}
}

func TestWorkspaceDashboard(t *testing.T) {
	ws := t.TempDir()
	mk := func(name string, dirty bool) string {
		dir := filepath.Join(ws, "src", name)
		os.MkdirAll(dir, 0o755)
		run := func(args ...string) {
			cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		run("init", "-q", "-b", "mainline")
		os.WriteFile(filepath.Join(dir, "f.txt"), []byte("1\n"), 0o644)
		run("add", ".")
		run("commit", "-q", "-m", "start "+name)
		if dirty {
			os.WriteFile(filepath.Join(dir, "f.txt"), []byte("2\n"), 0o644)
		}
		return dir
	}
	a, b, c := mk("Alpha", true), mk("Beta", false), mk("Gamma", true)
	ix := place.NewIndex([]place.Place{
		{Path: ws, Name: "WS", Kind: place.Group},
		{Path: filepath.Join(ws, "src"), Name: "src", Kind: place.Group, Parent: ws},
		{Path: a, Name: "Alpha", Kind: place.Repo, Parent: filepath.Join(ws, "src")},
		{Path: b, Name: "Beta", Kind: place.Repo, Parent: filepath.Join(ws, "src")},
		{Path: c, Name: "Gamma", Kind: place.Repo, Parent: filepath.Join(ws, "src")},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 150, Height: 24})
	drive(m, cmd)
	for i, p := range m.items {
		if p.Path == ws {
			m.cur = i
		}
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	drive(m, cmd)
	drive(m, m.badgeCmds())
	drive(m, m.previewCmd())
	view := ansi.Strip(m.View())
	for _, want := range []string{"REPO", "BRANCH", "STATE", "src/Alpha", "mainline", "✓", "●1", "2 of 3 repos need attention", "Needs attention", "mainline ×3", "Recent activity", "start Gamma"} {
		if !strings.Contains(view, want) {
			t.Errorf("dashboard missing %q:\n%s", want, view)
		}
	}
	// Changes across repos: one view, grouped by repo.
	runPalette(t, m, "changes across")
	if len(m.repos) != 2 {
		t.Fatalf("multi view repos = %v", m.repos)
	}
	view = ansi.Strip(m.View())
	for _, want := range []string{"WS › all changes", "Alpha  mainline", "Gamma  mainline", "M f.txt"} {
		if !strings.Contains(view, want) {
			t.Errorf("multi view missing %q:\n%s", want, view)
		}
	}
	// Staging acts on the selected file's repo.
	for i, r := range m.rows {
		if r.isFile() && r.repo == c {
			m.ccur = i
		}
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	drive(m, cmd)
	if s, _, _, _ := git.GetStatus(t.Context(), c).Counts(); s != 1 {
		t.Errorf("Gamma should have 1 staged file, got %d", s)
	}
	if s, _, _, _ := git.GetStatus(t.Context(), a).Counts(); s != 0 {
		t.Errorf("Alpha should be untouched, got %d staged", s)
	}
}

func TestStartScoped(t *testing.T) {
	ix := place.NewIndex([]place.Place{
		{Path: "/w", Name: "w", Kind: place.Group},
		{Path: "/w/lumen", Name: "lumen", Kind: place.Group, Parent: "/w"},
		{Path: "/w/lumen/Desk", Name: "Desk", Kind: place.Repo, Parent: "/w/lumen"},
		{Path: "/w/kit", Name: "kit", Kind: place.Repo, Parent: "/w"},
		{Path: "/x/far", Name: "far", Kind: place.Repo},
	}, 1, nil)
	sc, _ := ix.Get("/w")
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, Scope: &sc})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	for _, p := range m.items {
		if !place.Within(p.Path, "/w") || p.Path == "/w" {
			t.Errorf("scoped list shows %s", p.Path)
		}
	}
	// Open lumen, come back, and stay in /w.
	for i, p := range m.items {
		if p.Path == "/w/lumen" {
			m.cur = i
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if s, _ := m.scope(); s.Path != "/w/lumen" {
		t.Fatalf("scope = %s", s.Path)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	if s, ok := m.scope(); !ok || s.Path != "/w" {
		t.Errorf("← must not leave the starting folder, scope = %+v", s)
	}
	if strings.Contains(ansi.Strip(m.View()), "← back") {
		t.Error("no ← back hint at the starting folder")
	}
}

func TestJobsInStatusLine(t *testing.T) {
	ws := t.TempDir()
	var repos []place.Place
	for _, n := range []string{"A", "B", "C"} {
		dir := filepath.Join(ws, n)
		os.MkdirAll(dir, 0o755)
		exec.Command("git", "-C", dir, "init", "-q").Run()
		repos = append(repos, place.Place{Path: dir, Name: n, Kind: place.Repo, Parent: ws})
	}
	ix := place.NewIndex(append(repos, place.Place{Path: ws, Name: "WS", Kind: place.Group}), 1, nil)
	sc, _ := ix.Get(ws)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, Scope: &sc})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 20})

	release := make(chan struct{})
	cmd := m.forAll(ws, "Pulling", "pulled", false, func(_ context.Context, r string) error {
		<-release
		if filepath.Base(r) == "C" {
			return errors.New("not possible to fast-forward")
		}
		return nil
	})
	// While running: spinner, label, and progress in the status line.
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "Pulling 3 repos in") || !strings.Contains(view, "0/3") {
		t.Fatalf("running job not shown:\n%s", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown}) // keys do not clear it
	if !strings.Contains(ansi.Strip(m.View()), "Pulling 3 repos") {
		t.Error("a key press hid the running job")
	}
	close(release)
	drive(m, cmd)
	view = ansi.Strip(m.View())
	if len(m.jobs) != 0 || !strings.Contains(view, "pulled 2 · 1 failed (C: not possible to fast-forward)") {
		t.Errorf("result not shown:\n%s", view)
	}
}

func init() { resultFor = time.Millisecond }

func TestConfirmVisibleInList(t *testing.T) {
	ws := t.TempDir()
	dir := filepath.Join(ws, "A")
	os.MkdirAll(dir, 0o755)
	exec.Command("git", "-C", dir, "init", "-q").Run()
	ix := place.NewIndex([]place.Place{
		{Path: ws, Name: "WS", Kind: place.Group},
		{Path: dir, Name: "A", Kind: place.Repo, Parent: ws},
	}, 1, nil)
	sc, _ := ix.Get(ws)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, Scope: &sc})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 20})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	typeText(m, "pull all")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "Pull every clean repo in WS") || !strings.Contains(view, "y/N") {
		t.Fatalf("confirmation not drawn in the list:\n%s", view)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if len(m.jobs) != 1 || !strings.Contains(ansi.Strip(m.View()), "Pulling 1 repo in") {
		t.Fatalf("job not shown after confirming:\n%s", ansi.Strip(m.View()))
	}
	drive(m, cmd)
	if !strings.Contains(ansi.Strip(m.View()), "1 failed") { // no remote to pull from
		t.Errorf("result not shown:\n%s", ansi.Strip(m.View()))
	}
}

func TestEscStepsBack(t *testing.T) {
	ix := place.NewIndex([]place.Place{
		{Path: "/w", Name: "w", Kind: place.Group},
		{Path: "/w/lumen", Name: "lumen", Kind: place.Group, Parent: "/w"},
		{Path: "/w/lumen/Desk", Name: "Desk", Kind: place.Repo, Parent: "/w/lumen"},
	}, 1, nil)
	esc := tea.KeyMsg{Type: tea.KeyEsc}
	for _, keepOpen := range []bool{false, true} {
		m := newModel(Env{Index: ix, Usage: place.Usage{}, Full: true, KeepOpen: keepOpen})
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
		for i, p := range m.items {
			if p.Path == "/w/lumen" {
				m.cur = i
			}
		}
		m.Update(tea.KeyMsg{Type: tea.KeyRight}) // open lumen
		m.Update(tea.KeyMsg{Type: tea.KeyTab})   // changed only
		typeText(m, "de")                        // search
		if !strings.Contains(ansi.Strip(m.View()), "esc clear") {
			t.Errorf("hint should say esc clear:\n%s", ansi.Strip(m.View()))
		}
		m.Update(esc)
		if m.input.Value() != "" || !m.dirtyOnly || len(m.scopes) != 1 {
			t.Fatalf("1st esc clears the search only")
		}
		m.Update(esc)
		if m.dirtyOnly || len(m.scopes) != 1 {
			t.Fatalf("2nd esc turns off changed-only")
		}
		m.Update(esc)
		if len(m.scopes) != 0 {
			t.Fatalf("3rd esc leaves the folder")
		}
		_, cmd := m.Update(esc)
		quit := m.quitting && cmd != nil
		if keepOpen == quit {
			t.Errorf("keepOpen=%v: last esc quit=%v", keepOpen, quit)
		}
		if keepOpen {
			if v := ansi.Strip(m.View()); !strings.Contains(v, "ctrl+c quits") && !strings.Contains(v, "^c quit") {
				t.Errorf("keep-open hint missing:\n%s", ansi.Strip(m.View()))
			}
			m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
			if !m.quitting {
				t.Error("ctrl+c must quit in keep-open mode")
			}
		}
	}
}
