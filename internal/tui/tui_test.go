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

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
)

func init() { flashFor = time.Millisecond }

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
		case spinTick, resultClear, blameTick, refreshTick, flashClear:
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
	m := newModel(Env{Compact: true, Index: ix, Usage: place.Usage{repo: {Count: 1, Last: 1}}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	drive(m, cmd)

	view := ansi.Strip(m.View())
	lines := strings.Split(view, "\n")
	if len(lines) != 40 {
		t.Errorf("the list fills the screen: want 40 lines, got %d:\n%s", len(lines), view)
	}
	if !strings.Contains(lines[0], "›") {
		t.Errorf("input should be the first line:\n%s", view)
	}
	// The last used repo leads.
	if !strings.Contains(lines[2], "demo           1 ") {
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
	if len(m.items) != 31 || m.total != 31 { // near stands for its two repos
		t.Fatalf("items %d total %d", len(m.items), m.total)
	}
	var got []string
	for _, p := range m.items[:3] {
		got = append(got, p.Path)
	}
	want := "/far/r17 /near /far/r00"
	if strings.Join(got, " ") != want {
		t.Errorf("order = %v, want %s", got, want)
	}
	if p, _ := m.selected(); p.Path != "/near" {
		t.Errorf("the workspace of the current place should be selected, got %s", p.Path)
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
	other := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", other).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	write(t, other, "new.txt", "new\n") // changed before demo, so listed after it
	repo := gitRepo(t)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Demo\n\nA small demo repo for tests.\n"), 0o644)
	ix := place.NewIndex([]place.Place{
		{Path: repo, Name: "demo", Kind: place.Repo},
		{Path: other, Name: "other", Kind: place.Repo},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{repo: {Count: 1, Last: 1}}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)
	drive(m, m.previewCmd())
	view := ansi.Strip(m.View())
	lines := strings.Split(view, "\n")
	if len(lines) != 30 {
		t.Errorf("full screen should fill the terminal: %d lines", len(lines))
	}
	for _, want := range []string{"demo", "repo", "main", "CHANGES  2", "M a.txt", "RECENT COMMITS", "init", "README", "A small demo repo"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}
	// Click the second row (under input and top rule), then double-click it to go.
	m.Update(tea.MouseMsg{X: 3, Y: 3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.cur != 1 {
		t.Fatalf("click should select row 2, cur = %d", m.cur)
	}
	_, cmd = m.Update(tea.MouseMsg{X: 3, Y: 3, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if m.result != other || cmd == nil {
		t.Errorf("double-click should choose, got %q", m.result)
	}
	// Narrow terminals drop the preview.
	m2 := newModel(Env{Index: ix, Usage: place.Usage{}})
	m2.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	if strings.Contains(ansi.Strip(m2.View()), "│") {
		t.Error("no preview divider expected at 80 columns")
	}
}

func TestPalette(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 44})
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
	// In the changes view: stage all through the palette (: or ctrl+k).
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(":")})
	for _, r := range "stage all" {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 1 {
		t.Errorf("stage all staged %d files, want 1", s)
	}
	// With a filter typed, / is part of the query.
	m2 := newModel(Env{Index: ix, Usage: place.Usage{}, Query: "src"})
	m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if m2.pal.open || m2.input.Value() != "src/" {
		t.Errorf("/ should type into a non-empty filter: open=%v value=%q", m2.pal.open, m2.input.Value())
	}
}

func TestNewFileTakesOverDiff(t *testing.T) {
	repo := gitRepo(t)
	os.WriteFile(filepath.Join(repo, "new.go"), []byte("package x\n\nfunc New() {}\n"), 0o644)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, WideAt: 60})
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
	m := newModel(Env{Index: ix, Usage: place.Usage{}, WideAt: 500})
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
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Query: "lumen"})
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
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlK})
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
	m := newModel(Env{Index: ix, Usage: place.Usage{}, WideAt: 500})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)
	drive(m, m.openChanges(repo))
	view := ansi.Strip(m.View())
	for _, want := range []string{"CHANGES  1", "M a.txt", "unstaged", "⎇ ", "3 Log"} {
		if !strings.Contains(view, want) {
			t.Errorf("git view missing %q:\n%s", want, view)
		}
	}
	// Clicking the bottom branch chip opens the popup with upstream & fetch details.
	if m.branchHit.id == "" {
		t.Fatal("expected clickable bottom branch chip hit bounds")
	}
	_, cmd = m.Update(tea.MouseMsg{X: m.branchHit.x0 + 1 + m.sp.x, Y: m.height - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drive(m, cmd)
	if !m.bp.open {
		t.Fatal("clicking bottom branch chip should open branch popup")
	}
	bpView := ansi.Strip(m.View())
	for _, want := range []string{"Branch · ", "Upstream", "never fetched", "Fetch", "Switch branch"} {
		if !strings.Contains(bpView, want) {
			t.Errorf("branch popup missing %q:\n%s", want, bpView)
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.bp.open {
		t.Fatal("esc should close branch popup")
	}
	// History & compare with base live cleanly in tab 3 (Log).
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	drive(m, cmd)
	logView := ansi.Strip(m.View())
	for _, want := range []string{"HISTORY", "compare with base", "init"} {
		if !strings.Contains(logView, want) {
			t.Errorf("log view missing %q:\n%s", want, logView)
		}
	}
	// Back to tab 1 (Changes).
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	drive(m, cmd)

	// Category search: "stage" lists Stage commands first.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(":")})
	typeText(m, "stage")
	if c := m.pal.shown[0]; c.cat != "Stage" {
		t.Errorf("first for 'stage' = %s %s", c.cat, c.name)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Stage the hunk under the cursor (the diff has focus), then commit through the prompt.
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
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

	// The new commit is in Log (tab 3); selecting it shows its diff.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	drive(m, cmd)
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

	// Switch back to Changes (tab 1), stash a change, and see it listed.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	drive(m, cmd)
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
		{Path: a, Name: "Alpha", Kind: place.Repo, Parent: ws},
		{Path: b, Name: "Beta", Kind: place.Repo, Parent: ws},
		{Path: c, Name: "Gamma", Kind: place.Repo, Parent: ws},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Current: &place.Place{Path: ws, Name: "WS", Kind: place.Group}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 150, Height: 24})
	drive(m, cmd)
	for i, p := range m.items {
		if p.Path == ws {
			m.cur = i
		}
	}
	drive(m, m.badgeCmds())
	drive(m, m.previewCmd())
	view := ansi.Strip(m.View())
	for _, want := range []string{"WS · here", "Alpha", "mainline", "●1", "2 changed", "3 repos", "NEEDS ATTENTION", "CLEAN", "mainline ×3", "RECENT ACTIVITY", "start Gamma"} {
		if !strings.Contains(view, want) {
			t.Errorf("dashboard missing %q:\n%s", want, view)
		}
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	drive(m, cmd)
	if v := ansi.Strip(m.View()); !strings.Contains(v, "2 of 3 repos need attention") {
		t.Errorf("the opened workspace is not summed up:\n%s", v)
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
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Scope: &sc})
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
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Scope: &sc})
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

func init() {
	resultFor = time.Millisecond
	refreshEvery = time.Millisecond
}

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
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Scope: &sc})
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
		m := newModel(Env{Index: ix, Usage: place.Usage{}, KeepOpen: keepOpen})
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

func TestHunkKeysAndEditedCommit(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, WideAt: 500})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)
	drive(m, m.openChanges(repo))
	m.Update(tea.KeyMsg{Type: tea.KeyTab}) // focus the diff
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	drive(m, cmd)
	if s, mo, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 1 || mo != 0 {
		t.Fatalf("s should stage the hunk: staged %d modified %d", s, mo)
	}
	// The commit message comes back from the editor with a body; comments dropped.
	f := filepath.Join(t.TempDir(), "msg")
	os.WriteFile(f, []byte("Title line\n\nBody line\n# a comment\n"), 0o644)
	drive(m, m.finishEdited(editedMsg{repo: repo, file: f}))
	out, _ := exec.Command("git", "-C", repo, "log", "-1", "--format=%B").Output()
	if strings.TrimSpace(string(out)) != "Title line\n\nBody line" {
		t.Errorf("commit message = %q", out)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Error("the message file should be removed")
	}
}

func TestStartupWarningAndRefresh(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Warn: "unknown setting in config.toml: keep_opn"})
	_, sizeCmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	initCmd := tea.Batch(sizeCmd, m.Init())
	if !strings.Contains(ansi.Strip(m.View()), "unknown setting in config.toml: keep_opn") {
		t.Errorf("warning not shown:\n%s", ansi.Strip(m.View()))
	}
	// A change made outside hop shows up on the next refresh.
	drive(m, initCmd)
	os.WriteFile(filepath.Join(repo, "new.txt"), []byte("x"), 0o644)
	drive(m, m.refreshNow(true))
	if rs := m.states[repo]; rs == nil || len(rs.st.Files) != 2 {
		t.Errorf("refresh did not pick up the new file: %+v", rs)
	}
}

func TestPinsCloneRestoreHelp(t *testing.T) {
	ws := t.TempDir()
	ix := place.NewIndex([]place.Place{
		{Path: ws, Name: "WS", Kind: place.Group},
		{Path: filepath.Join(ws, "near"), Name: "near", Kind: place.Repo, Parent: ws},
		{Path: "/far/away", Name: "away", Kind: place.Repo},
	}, 1, nil)
	pins := filepath.Join(t.TempDir(), "pins.json")
	sc, _ := ix.Get(ws)
	_ = sc

	// Pin a far place: it leads the list, with a heading.
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Cwd: ws, PinsPath: pins})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 20})
	away, _ := ix.Get("/far/away")
	m.togglePin(away)
	if m.items[0].Path != "/far/away" || !strings.Contains(ansi.Strip(m.View()), "★away") {
		t.Fatalf("pinned place should lead:\n%s", ansi.Strip(m.View()))
	}
	saved, _ := place.LoadPins(pins)
	if len(saved) != 1 || saved[0] != "/far/away" {
		t.Errorf("pins file = %v", saved)
	}

	// ? shows the keys for this screen; any key closes it.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	if v := ansi.Strip(m.View()); !strings.Contains(v, "Places") || !strings.Contains(v, "only repos with changes") {
		t.Errorf("help not shown:\n%s", v)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.helpOpen {
		t.Error("a key should close the help")
	}

	// Clone a local repo into the selected folder; hop indexes it and goes there.
	src := gitRepo(t)
	for i, p := range m.items {
		if p.Path == ws {
			m.cur = i
		}
	}
	m.clonePrompt()
	if !m.prompt.active || !strings.Contains(m.prompt.title, "Clone into") {
		t.Fatal("clone should ask for a URL")
	}
	typeText(m, src)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	dest := filepath.Join(ws, filepath.Base(src))
	if m.result != dest || !discoverIsRepo(dest) {
		t.Fatalf("clone result %q, repo exists %v", m.result, discoverIsRepo(dest))
	}
	if p, ok := m.ix.Get(dest); !ok || p.Parent != ws {
		t.Errorf("clone not indexed under WS: %+v", p)
	}

	// Reopen where we were: the opened folder and the selection come back.
	m2 := newModel(Env{Index: m.ix, Usage: place.Usage{}, Cwd: ws})
	m2.Update(tea.WindowSizeMsg{Width: 140, Height: 20})
	for i, p := range m2.items {
		if p.Path == ws {
			m2.cur = i
		}
	}
	m2.Update(tea.KeyMsg{Type: tea.KeyRight})
	for i, p := range m2.items {
		if p.Path == dest {
			m2.cur = i
		}
	}
	st := m2.CaptureState(ws, true)
	savedStart := st.Start(ws)
	if savedStart == nil || len(savedStart.Scopes) != 1 || savedStart.Scopes[0] != ws || savedStart.Selected != dest {
		t.Fatalf("saved start = %+v", savedStart)
	}
	m3 := newModel(Env{Index: m.ix, Usage: place.Usage{}, Cwd: ws, State: st, StartKey: ws})
	m3.Update(tea.WindowSizeMsg{Width: 140, Height: 20})
	drive(m3, m3.restoreStart(st.Start(ws)))
	if s, ok := m3.scope(); !ok || s.Path != ws {
		t.Errorf("scope not restored")
	}
	if p, _ := m3.selected(); p.Path != dest {
		t.Errorf("selection not restored: %s", p.Path)
	}
}

func discoverIsRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil
}

func TestDiscardAllCommandAsksFirst(t *testing.T) {
	repo := gitRepo(t) // a.txt modified
	os.WriteFile(filepath.Join(repo, "new.txt"), []byte("x"), 0o644)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	drive(m, cmd)
	drive(m, m.openChanges(repo))
	runPalette(t, m, "discard all unstaged changes and")
	if !m.prompt.confirm || !strings.Contains(m.prompt.title, "1 file") || !strings.Contains(m.prompt.title, "delete 1 untracked") {
		t.Fatalf("question = %q", m.prompt.title)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if len(git.GetStatus(t.Context(), repo).Files) != 2 {
		t.Fatal("cancel must change nothing")
	}
	runPalette(t, m, "discard all unstaged changes and")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	drive(m, cmd)
	if n := len(git.GetStatus(t.Context(), repo).Files); n != 0 {
		t.Errorf("after discarding, %d changes left", n)
	}
}

func TestRegistryEntriesAreComplete(t *testing.T) {
	for i, a := range registry {
		if a.cat == "" || a.name == nil || a.run == nil || a.on == 0 {
			t.Errorf("action %d (%s) is missing cat, name, run, or screen", i, a.cat)
		}
	}
}

func TestCustomCommands(t *testing.T) {
	repo := gitRepo(t)
	ws := filepath.Dir(repo)
	out := filepath.Join(t.TempDir(), "seen")
	ix := place.NewIndex([]place.Place{
		{Path: ws, Name: "WS", Kind: place.Group},
		{Path: repo, Name: "demo", Kind: place.Repo, Parent: ws},
	}, 1, nil)
	cmds := []config.Command{
		{Name: "Show branch", Category: "Branch", Run: `echo "on $HOP_BRANCH in $(basename "$HOP_REPO")"`},
		{Name: "Tag everything", Target: "each", Run: `echo "$HOP_REPO" >> ` + out},
		{Name: "Dangerous thing", Run: "true", Confirm: "Really do the dangerous thing?"},
	}
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Commands: cmds})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	drive(m, cmd)
	m.enterScope(m.items[0])
	drive(m, m.badgeCmds())

	// Listed under its category and found by it.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	typeText(m, "branch show")
	if len(m.pal.shown) == 0 || m.pal.shown[0].name != "Show branch" || m.pal.shown[0].cat != "Branch" {
		t.Fatalf("custom command not found: %+v", m.pal.shown)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.resultText != "on main in "+filepath.Base(repo) {
		t.Errorf("status line = %q", m.resultText)
	}

	// A confirm question comes first.
	runPalette(t, m, "dangerous")
	if !m.prompt.confirm || m.prompt.title != "Really do the dangerous thing?" {
		t.Errorf("confirm = %+v", m.prompt)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})

	// "each" runs in every repo of the selected folder.
	m.leaveScope()
	for i, p := range m.items {
		if p.Path == ws {
			m.cur = i
		}
	}
	runPalette(t, m, "tag everything")
	if b, _ := os.ReadFile(out); strings.TrimSpace(string(b)) != repo {
		t.Errorf("each ran in %q", b)
	}
}

func TestKeysAndPaletteShareOnePipeline(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	cmds := []config.Command{{Name: "Shout", Key: "^x", Run: "echo shouted"}}
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Commands: cmds})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	drive(m, cmd)
	drive(m, m.badgeCmds())

	// A custom command's key runs it in the list, like the palette would.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlX})
	drive(m, cmd)
	if m.resultText != "shouted" {
		t.Errorf("^x result = %q", m.resultText)
	}
	// Letters still type into the filter in the list.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	if m.input.Value() != "y" {
		t.Errorf("filter = %q", m.input.Value())
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// In the changes view, a built-in key (space) and the palette entry run the same action.
	drive(m, m.openChanges(repo))
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	drive(m, cmd)
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 1 {
		t.Fatalf("space should stage: %d", s)
	}
	runPalette(t, m, "unstage file")
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 0 {
		t.Errorf("palette unstage: %d staged", s)
	}
	// Keys run only where they apply: u on an unstaged file does nothing.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("u")})
	drive(m, cmd)
	if s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); s != 0 {
		t.Errorf("u must not stage: %d", s)
	}
}

func TestJSCommandThroughTUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	repo := gitRepo(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "greet.mjs"), []byte(`export default (hop) => {
  hop.command({ name: "Greet", category: "Fun", key: "^y", async run(ctx) {
    const who = await hop.ask("Who?", { initial: "" });
    if (!who) return;
    const how = await hop.pick("How?", ["warmly", { label: "loudly", value: "LOUDLY" }]);
    await hop.notify("hello " + who + " " + how + " on " + ctx.branch);
  }});
};`), 0o644)
	state := t.TempDir()
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, StartJS: func() (*plugins.Host, error) {
		return plugins.Start(node, dir, state, filepath.Join(state, "log"))
	}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	drive(m, cmd)
	drive(m, m.badgeCmds())
	msg := m.startJS()()
	_, cmd = m.Update(msg)
	t.Cleanup(func() { m.js.Close() })
	if m.js == nil {
		t.Fatalf("node did not start: %+v", msg)
	}
	listen := cmd // waits for calls from Node

	// The key runs it (the same pipeline as the palette).
	_, runCmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlY})
	done := make(chan tea.Msg, 1)
	go func() { done <- runCmd().(tea.BatchMsg)[1]() }() // the run itself
	step := func() {
		_, next := m.Update(listen())
		listen = next
	}
	step() // ask
	if !m.prompt.active || m.prompt.title != "Who?" {
		t.Fatalf("ask not shown: %+v", m.prompt)
	}
	typeText(m, "hop")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	step() // pick
	if !m.pal.open || len(m.pal.shown) != 2 {
		t.Fatalf("pick not shown")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	step() // notify
	m.Update(<-done)
	if m.resultText != "hello hop LOUDLY on main" {
		t.Errorf("result = %q", m.resultText)
	}
}

func TestAutoFetchRepeatsEveryInterval(t *testing.T) {
	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}, AutoFetch: time.Hour})
	repo := "/r"
	old := time.Now().Add(-2 * time.Hour)
	if m.maybeAutoFetch(repo, old) == nil {
		t.Fatal("stale repo should fetch")
	}
	if m.maybeAutoFetch(repo, old) != nil {
		t.Fatal("should not fetch again within the interval (in flight or failed)")
	}
	// An interval later the repo fetches again in the same session.
	m.autoFetched[repo] = time.Now().Add(-61 * time.Minute)
	if m.maybeAutoFetch(repo, old) == nil {
		t.Fatal("should fetch again after the interval")
	}
	m.autoFetched[repo] = time.Time{}
	if m.maybeAutoFetch(repo, time.Now().Add(-time.Minute)) != nil {
		t.Fatal("recently fetched repo should not fetch")
	}
	m.autoFetched[repo] = time.Time{}
	m.state(repo).busy = "pull"
	if m.maybeAutoFetch(repo, old) != nil {
		t.Fatal("busy repo should not fetch")
	}
	m.env.AutoFetch = 0
	m.state(repo).busy = ""
	if m.maybeAutoFetch(repo, old) != nil {
		t.Fatal("auto_fetch off should never fetch")
	}
}

func TestDeletedReposLeaveTheList(t *testing.T) {
	kept, ws := gitRepo(t), t.TempDir()
	src := filepath.Join(ws, "src")
	one, two := filepath.Join(src, "one"), filepath.Join(src, "two")
	for _, r := range []string{one, two} {
		if err := os.MkdirAll(r, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("git", "init", "-q", r).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
	}
	ix := place.NewIndex([]place.Place{
		{Path: kept, Name: "kept", Kind: place.Repo},
		{Path: src, Name: "src", Kind: place.Group},
		{Path: one, Name: "one", Kind: place.Repo, Parent: src},
		{Path: filepath.Join(one, "pkg"), Name: "one/pkg", Kind: place.Unit, Parent: one},
		{Path: two, Name: "two", Kind: place.Repo, Parent: src},
	}, 1, nil)
	var saved *place.Index
	m := newModel(Env{Index: ix, Usage: place.Usage{}, SaveIndex: func(ix *place.Index) { saved = ix }})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	drive(m, cmd)
	if saved != nil || len(m.ix.Places) != 5 {
		t.Fatalf("existing repos must stay: %v", m.ix.Places)
	}

	os.RemoveAll(one)
	drive(m, m.refreshNow(false))
	if saved == nil || len(saved.Places) != 3 {
		t.Fatalf("one and its package should go, its folder stay: %+v", saved)
	}
	os.RemoveAll(ws)
	drive(m, m.refreshNow(false))
	if len(saved.Places) != 1 || saved.Places[0].Path != kept {
		t.Fatalf("the emptied folder should go too: %+v", saved.Places)
	}
	if v := ansi.Strip(m.View()); strings.Contains(v, "git error") || !strings.Contains(v, "kept") {
		t.Errorf("list:\n%s", v)
	}

	// A scan that began before the delete brings them back only briefly.
	_, cmd = m.Update(indexMsg{ix})
	drive(m, cmd)
	if len(m.ix.Places) != 1 {
		t.Errorf("stale scan: %+v", m.ix.Places)
	}
}

func TestDeleteFolder(t *testing.T) {
	kept, ws := gitRepo(t), t.TempDir()
	one := filepath.Join(ws, "one")
	if out, err := exec.Command("git", "init", "-q", one).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	write(t, one, "new.txt", "unsaved\n")
	ix := place.NewIndex([]place.Place{
		{Path: kept, Name: "kept", Kind: place.Repo},
		{Path: ws, Name: "ws", Kind: place.Group},
		{Path: one, Name: "one", Kind: place.Repo, Parent: ws},
	}, 1, nil)
	var trashed []string
	fail := errors.New("no permission")
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Trash: func(dir string) error {
		trashed = append(trashed, dir)
		if fail != nil {
			return fail
		}
		return os.RemoveAll(dir)
	}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	drive(m, cmd)
	ask := func() {
		t.Helper()
		for i, p := range m.items {
			if p.Path == ws {
				m.cur = i
			}
		}
		c := m.context()
		for _, a := range registry {
			if a.applies(c) && strings.HasPrefix(a.name(c), "Delete folder ws") {
				drive(m, m.execute(a, c))
				return
			}
		}
		t.Fatal("no delete command for the folder")
	}
	ask()
	if !m.prompt.active || !strings.Contains(m.prompt.title, "1 repo, 1 with uncommitted") {
		t.Fatalf("question = %q", m.prompt.title)
	}
	press(m, "n")
	if len(trashed) != 0 {
		t.Fatal("deleted without a yes")
	}
	ask()
	press(m, "y")
	if len(m.ix.Places) != 3 || !strings.Contains(m.resultText, "no permission") {
		t.Fatalf("a failed delete keeps the list: %q", m.resultText)
	}
	fail = nil
	ask()
	press(m, "y")
	if len(m.ix.Places) != 1 || m.ix.Places[0].Path != kept || trashed[len(trashed)-1] != ws {
		t.Errorf("places = %+v, trashed %v", m.ix.Places, trashed)
	}
}

func TestWorkspaceAcrossFoldersInTheList(t *testing.T) {
	top := t.TempDir()
	top, _ = filepath.EvalSymlinks(top)
	var ps []place.Place
	for _, r := range []string{"one/app", "two/app", "two/other"} {
		d := filepath.Join(top, r)
		if err := os.MkdirAll(filepath.Dir(d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(gitRepo(t), d); err != nil {
			t.Fatal(err)
		}
		write(t, d, "note.txt", "needle in "+r+"\n")
		ps = append(ps, place.Place{Path: d, Name: filepath.Base(d), Kind: place.Repo})
	}
	ix := place.NewIndex(ps, 1, nil)
	ix.SetLayout(&place.Layout{
		Roots:      []place.LayoutRoot{{Path: top}},
		Workspaces: []place.Workspace{{Name: "Apps", Folders: []string{filepath.Join(top, "*", "app")}}},
	})
	ix.Arrange()
	var hidden []string
	newM := func() *model {
		m := newModel(Env{Index: ix, Usage: place.Usage{filepath.Join(top, "one", "app"): {Count: 1, Last: 1}},
			Hide: func(p string) error { hidden = append(hidden, p); return nil }})
		m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
		return m
	}
	m := newM()
	if len(m.items) != 2 || m.items[0].Name != "Apps" || m.items[1].Name != "other" {
		t.Fatalf("rows = %+v", m.items)
	}
	// It has no folder of its own: nothing to delete or hide, and enter goes above.
	press(m, "ctrl+k")
	typeText(m, "delete folder")
	if strings.Contains(screenText(m), "Delete folder Apps") {
		t.Fatal("a workspace across folders must not be deletable")
	}
	press(m, "esc")
	press(m, "enter")
	if m.result != top {
		t.Errorf("enter goes to %q", m.result)
	}
	// Inside, paths tell the repos apart.
	m = newM()
	press(m, "right")
	if v := screenText(m); len(m.items) != 2 || !strings.Contains(v, "one") || !strings.Contains(v, "two") {
		t.Errorf("inside:\n%s", v)
	}
	press(m, "left")
	// Search covers its repos and no others.
	runPalette(t, m, "search text across 2")
	typeText(m, "needle")
	drive(m, m.runSearchNow())
	if len(m.sr.matches) != 2 {
		t.Errorf("matches = %+v", m.sr.matches)
	}
	// Typing names the workspace; hiding takes the row away.
	m = newM()
	typeText(m, "app")
	if v := screenText(m); !strings.Contains(v, "Apps") || len(m.items) != 3 {
		t.Errorf("typed:\n%s", v)
	}
	m.input.SetValue("")
	m.rebuild()
	m.cur = 1
	runPalette(t, m, "hide other")
	if len(m.items) != 1 || len(hidden) != 1 || filepath.Base(hidden[0]) != "other" {
		t.Errorf("hidden %v, rows %+v", hidden, m.items)
	}
}
