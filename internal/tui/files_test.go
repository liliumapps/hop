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

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/state"
)

func richRepo(t *testing.T) string {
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
	write := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	run("init", "-q", "-b", "main")
	write(".gitignore", "*.log\nsecret.env\n")
	write("README.md", "# Hop Demo\n\nSee [main code](src/app.go#L3) for details.\n\n## Architecture\n\n- [x] Glamour preview\n- [ ] Ship it\n")
	write("docs/plan.md", "# Plan\n\nDetailed architecture notes.\n")
	write("src/app.go", "package main\n\nfunc RunApp() string {\n\treturn \"unique_token_xyz\"\n}\n")
	write("data/config.json", `{"mode":"fast","workers":4}`)
	write("data/scores.csv", "name,score\nalice,100\nbob,85\n")
	write("secret.env", "TOKEN=hidden\n")
	write("app.log", "ignored log\n")
	write(".DS_Store", "junk\n")
	run("add", "-f", ".gitignore", "README.md", "docs/plan.md", "src/app.go", "data/config.json", "data/scores.csv", ".DS_Store")
	run("commit", "-q", "-m", "initial")
	return dir
}

func TestFilesViewGitIgnoreMarkdownOutlineAndLinks(t *testing.T) {
	repo := richRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)

	// Clean repo opens directly in Files view on →.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	drive(m, cmd)
	if m.mode != modeFiles {
		t.Fatalf("clean repo should open in modeFiles, got %v", m.mode)
	}
	view := ansi.Strip(m.View())
	for _, want := range []string{"2 Files", "README.md", "Markdown", "Hop Demo", "Architecture", "[✓]"} {
		if !strings.Contains(view, want) {
			t.Errorf("files view missing %q:\n%s", want, view)
		}
	}
	// Gitignored & junk files must be hidden by default.
	for _, bad := range []string{"secret.env", "app.log", ".DS_Store"} {
		if strings.Contains(view, bad) {
			t.Errorf("files view should hide %q by default:\n%s", bad, view)
		}
	}

	// "." reveals gitignored files.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")})
	drive(m, cmd)
	if !m.fs.showIgnored || !strings.Contains(ansi.Strip(m.View()), "secret.env") {
		t.Errorf(". should reveal gitignored files:\n%s", ansi.Strip(m.View()))
	}
	// Toggle back to clean tree.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")})
	drive(m, cmd)

	// "m" toggles Markdown between rendered (Glamour) and raw source with line numbers.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	drive(m, cmd)
	if !m.pv.raw || m.pv.doc == nil || m.pv.doc.NumWidth == 0 {
		t.Fatalf("m should switch to raw mode with line numbers: raw=%v doc=%+v", m.pv.raw, m.pv.doc)
	}
	// Switch back to rendered.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("m")})
	drive(m, cmd)
	if m.pv.raw || m.pv.doc == nil || !m.pv.doc.Rendered {
		t.Fatalf("m should return to rendered mode")
	}

	// Follow a local Markdown link with enter when preview is focused.
	if len(m.pv.doc.Links) == 0 {
		t.Fatal("expected local link in README.md")
	}
	m.fs.focusPreview = true
	m.pv.moveCursor(m.pv.doc.Links[0].Row, m.diffRows())
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.pv.relPath != "src/app.go" {
		t.Fatalf("following link should open src/app.go, got %q", m.pv.relPath)
	}
	if m.pv.doc == nil || m.pv.doc.LineAt(m.pv.cur) != 3 {
		t.Errorf("link #L3 should land on line 3, got %d", m.pv.doc.LineAt(m.pv.cur))
	}

	// Visual range selection + snippet formatting.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("V")})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	lo, hi, active := m.pv.selRange()
	if !active || hi <= lo {
		t.Fatalf("visual selection inactive: lo=%d hi=%d active=%v", lo, hi, active)
	}
	snip := m.pv.doc.FormatSnippet(lo, hi)
	if !strings.Contains(snip, "`src/app.go:3-4`") || !strings.Contains(snip, "```go") {
		t.Errorf("unexpected AI snippet:\n%s", snip)
	}

	// Inline file filter ("/") and Docs mode ("d").
	m.fs.focusPreview = false
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	drive(m, cmd)
	if m.fs.kind != fvDocs || len(m.fs.flat) != 2 {
		t.Errorf("d should show 2 docs, got kind=%v flat=%+v", m.fs.kind, m.fs.flat)
	}
}

func TestChangesRenderedPreviewToggleAndTabSwitch(t *testing.T) {
	repo := richRepo(t)
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Updated Title\n\nBrand new rendered content.\n"), 0o644)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, cmd)

	// Dirty repo opens in Changes on →.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	drive(m, cmd)
	if m.mode != modeChanges {
		t.Fatalf("dirty repo should open in modeChanges, got %v", m.mode)
	}

	// Press "p" to toggle from Diff to Glamour rendered preview inside Changes!
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	drive(m, cmd)
	view := ansi.Strip(m.View())
	if !m.changesPreview || !strings.Contains(view, "Updated Title") || !strings.Contains(view, "[preview · p diff]") {
		t.Errorf("p should show rendered preview inside Changes:\n%s", view)
	}

	// Press "p" again to return to Diff.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	drive(m, cmd)
	if m.changesPreview {
		t.Error("second p should return to diff")
	}

	// Press "2" to switch to Files tab, then "1" back to Changes.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	drive(m, cmd)
	if m.mode != modeFiles {
		t.Fatalf("2 should switch to modeFiles, got %v", m.mode)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	drive(m, cmd)
	if m.mode != modeChanges {
		t.Fatalf("1 should switch back to modeChanges, got %v", m.mode)
	}
}

func TestQuickOpenGrepAndLiveReload(t *testing.T) {
	repo := richRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{
		Index:      ix,
		Usage:      place.Usage{},
		OpenDir:    repo,
		OpenView:   "files",
		OpenFile:   "docs/plan.md",
		DirectFile: true,
	})
	_, sizeCmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, tea.Batch(sizeCmd, m.Init()))

	if m.mode != modeFiles || !m.fs.focusPreview || m.pv.relPath != "docs/plan.md" {
		t.Fatalf("direct file launch failed: mode=%v focus=%v rel=%q", m.mode, m.fs.focusPreview, m.pv.relPath)
	}

	// Live auto-reload detects external edit on disk (e.g. from an AI agent).
	time.Sleep(15 * time.Millisecond)
	os.WriteFile(filepath.Join(repo, "docs", "plan.md"), []byte("# Plan v2\n\nAgent updated this section.\n"), 0o644)
	drive(m, m.checkPreviewReload())
	if !strings.Contains(ansi.Strip(m.View()), "Agent updated this section") {
		t.Errorf("live reload did not pick up updated file:\n%s", ansi.Strip(m.View()))
	}

	// Quick Open (^p) finds scores.csv and renders it as a CSV table.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	drive(m, cmd)
	if m.find.mode != finderFiles {
		t.Fatalf("^p did not open Quick Open: mode=%v", m.find.mode)
	}
	typeText(m, "scores")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.pv.relPath != "data/scores.csv" || m.pv.doc == nil || m.pv.doc.Kind != "CSV" {
		t.Fatalf("Quick Open did not preview CSV: rel=%q doc=%+v", m.pv.relPath, m.pv.doc)
	}

	// Repo Search (^f) opens persistent split-pane Search view and live-previews the match at line 4.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	drive(m, cmd)
	if m.mode != modeSearch || !m.sr.editing {
		t.Fatalf("^f should open persistent Search tab with query focused: mode=%v editing=%v", m.mode, m.sr.editing)
	}
	typeText(m, "unique_token_xyz")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if len(m.sr.matches) != 1 || m.sr.matches[0].Path != "src/app.go" || m.sr.matches[0].Line != 4 {
		t.Fatalf("search matches = %+v", m.sr.matches)
	}
	if m.pv.relPath != "src/app.go" || m.pv.doc == nil || m.pv.doc.LineAt(m.pv.cur) != 4 {
		t.Fatalf("live search preview failed: rel=%q line=%d", m.pv.relPath, m.pv.doc.LineAt(m.pv.cur))
	}
}

func TestFilterEnterFocusesFileInTreeAndCustomViews(t *testing.T) {
	repoA := richRepo(t)
	repoB := richRepo(t)
	os.WriteFile(filepath.Join(repoA, "src", "app.go"), []byte("package main\n\n// TODO: refactor me\nfunc RunApp() {}\n"), 0o644)

	specs := []config.ViewSpec{
		// On-demand custom grep view (bar = false)
		{ID: "todos", Name: "TODOs", Kind: "grep", Query: "TODO|FIXME", Regex: true},
		// Project-specific path-matched view pinned to top bar ONLY for repoA
		{ID: "plans", Name: "Plans", Repos: []string{repoA}, Bar: true, Kind: "files", Include: []string{"docs/**/*.md"}},
		// On-demand logs view showing gitignored .log files without polluting main Files view
		{ID: "logs", Name: "Logs", Kind: "files", Include: []string{"**/*.log"}, ShowIgnored: true, Follow: true},
	}

	ix := place.NewIndex([]place.Place{
		{Path: repoA, Name: "repoA", Kind: place.Repo},
		{Path: repoB, Name: "repoB", Kind: place.Repo},
	}, 1, nil)

	m := newModel(Env{Index: ix, Usage: place.Usage{}, ViewSpecs: specs, OpenDir: repoA, OpenView: "files"})
	_, sizeCmd := m.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
	drive(m, tea.Batch(sizeCmd, m.Init()))

	// 1) Filter view Enter opens file AND keeps focus on that file in the file tree!
	m.fs.focusPreview = false
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	drive(m, cmd)
	typeText(m, "plan")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.fs.filtering || m.fs.focusPreview {
		t.Fatalf("filter enter should exit filter and focus file in tree: filtering=%v focusPreview=%v", m.fs.filtering, m.fs.focusPreview)
	}
	if m.fs.selected != "docs/plan.md" || m.pv.relPath != "docs/plan.md" {
		t.Fatalf("filter enter did not select & preview docs/plan.md: selected=%q rel=%q", m.fs.selected, m.pv.relPath)
	}

	// 2) Project-specific "Plans" view is tab 5 in repoA; "TODOs" and "Logs" are on-demand (not in bar).
	if len(m.barViews) != 5 || m.barViews[4].ID != "plans" {
		t.Fatalf("repoA barViews = %+v", m.barViews)
	}
	// Press 5 -> switches to Plans view showing only docs/plan.md.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("5")})
	drive(m, cmd)
	if m.activeView.ID != "plans" || len(m.fs.flat) != 1 || m.fs.flat[0].Path != "docs/plan.md" {
		t.Fatalf("Plans view wrong: active=%q flat=%+v", m.activeView.ID, m.fs.flat)
	}

	// 3) Open on-demand TODOs grep view -> appears as ephemeral tab and finds TODO in src/app.go!
	drive(m, m.openViewByID("todos"))
	if m.mode != modeSearch || m.activeView.ID != "todos" || len(m.sr.matches) != 1 {
		t.Fatalf("TODOs view failed: mode=%v active=%q matches=%+v", m.mode, m.activeView.ID, m.sr.matches)
	}
	if !strings.Contains(ansi.Strip(m.View()), "TODOs") {
		t.Errorf("ephemeral on-demand tab missing from top bar:\n%s", ansi.Strip(m.View()))
	}

	// 4) Open on-demand Logs view -> reveals gitignored app.log without changing main Files view!
	drive(m, m.openViewByID("logs"))
	if m.activeView.ID != "logs" || len(m.fs.flat) != 1 || m.fs.flat[0].Path != "app.log" || !m.pv.follow {
		t.Fatalf("Logs view failed: active=%q flat=%+v follow=%v", m.activeView.ID, m.fs.flat, m.pv.follow)
	}
	// Switching back to 2 (Files) restores clean gitignore-respecting tree!
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	drive(m, cmd)
	if m.fs.showIgnored {
		t.Error("main Files view must remain gitignore-clean after visiting show_ignored Logs view")
	}

	// 5) Clicking a tab hitbox in row 0 switches views.
	_ = m.View() // populate topTabs
	var logTabX int
	for _, th := range m.topTabs {
		if th.id == "log" {
			logTabX = th.x0 + 1
		}
	}
	if logTabX == 0 {
		t.Fatalf("log tab hitbox not found: %+v", m.topTabs)
	}
	_, cmd = m.Update(tea.MouseMsg{X: logTabX, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drive(m, cmd)
	if m.mode != modeLog {
		t.Fatalf("clicking Log tab did not switch to modeLog: mode=%v", m.mode)
	}

	// 6) In repoB, repoA-scoped Plans view must NOT exist.
	drive(m, m.openView(repoB, true, "files"))
	for _, v := range m.allViews {
		if v.ID == "plans" {
			t.Errorf("repoA-scoped Plans view leaked into repoB")
		}
	}
}

func TestPersistGlobalAndProjectStateAcrossRestarts(t *testing.T) {
	repoA := richRepo(t)
	repoB := richRepo(t)
	os.WriteFile(filepath.Join(repoB, "README.md"), []byte("# Changed in B\n"), 0o644)

	stateFile := filepath.Join(t.TempDir(), "state.json")
	ix := place.NewIndex([]place.Place{
		{Path: repoA, Name: "repoA", Kind: place.Repo},
		{Path: repoB, Name: "repoB", Kind: place.Repo},
	}, 1, nil)

	// Session 1: configure global prefs + repoA (Files) + repoB (Changes with preview).
	st1 := state.New()
	m1 := newModel(Env{Index: ix, Usage: place.Usage{}, State: st1})
	_, cmd := m1.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m1, cmd)

	// Open repoA in Files, toggle soft wrap (global) and showIgnored (project A only),
	// select src/app.go and scroll to row 3.
	drive(m1, m1.openFiles(repoA, true, "src/app.go", 0, true))
	m1.Update(tea.KeyMsg{Type: tea.KeyDown})
	m1.Update(tea.KeyMsg{Type: tea.KeyDown})
	_, cmd = m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("w")})
	drive(m1, cmd)
	_, cmd = m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(".")})
	drive(m1, cmd)
	// Also view data/scores.csv, then revisit src/app.go: its in-session row (2) restores!
	drive(m1, m1.selectFileInTree("data/scores.csv", 0, true))
	drive(m1, m1.selectFileInTree("src/app.go", 0, true))
	if m1.pv.cur != 2 {
		t.Fatalf("in-session file position not restored: cur=%d, want 2", m1.pv.cur)
	}
	m1.Update(tea.KeyMsg{Type: tea.KeyDown})
	m1.Update(tea.KeyMsg{Type: tea.KeyDown}) // now at row 4

	// Switch to repoB in Changes: set split layout + full context (global), toggle p preview (project B).
	drive(m1, m1.openChanges(repoB))
	m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")}) // auto -> inline
	m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("v")}) // inline -> split
	_, cmd = m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	drive(m1, cmd)
	_, cmd = m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	drive(m1, cmd)

	// Save state.json like hop does on exit.
	if err := m1.CaptureState("", false).Save(stateFile); err != nil {
		t.Fatalf("Save state: %v", err)
	}

	// Session 2: reload from disk into a fresh model (simulating restart).
	st2, err := state.Load(stateFile)
	if err != nil {
		t.Fatalf("Load state: %v", err)
	}
	m2 := newModel(Env{Index: ix, Usage: place.Usage{}, State: st2, OpenDir: repoA})
	_, sizeCmd := m2.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m2, tea.Batch(sizeCmd, m2.Init()))

	// Global preferences restored.
	if m2.layout != layoutSplit || !m2.fullCtx || !m2.pv.wrap {
		t.Errorf("global state not restored: layout=%v fullCtx=%v wrap=%v", m2.layout, m2.fullCtx, m2.pv.wrap)
	}
	// Project A state restored: Files mode, showIgnored, src/app.go selected at row 4.
	if m2.mode != modeFiles || !m2.fs.showIgnored || m2.pv.relPath != "src/app.go" || m2.pv.cur != 4 {
		t.Errorf("project A not restored: mode=%v ignored=%v rel=%q cur=%d", m2.mode, m2.fs.showIgnored, m2.pv.relPath, m2.pv.cur)
	}

	// Empty Quick Open (^p) shows Recent Files with MRU order (src/app.go then data/scores.csv).
	_, cmd = m2.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	drive(m2, cmd)
	if m2.find.mode != finderFiles || len(m2.find.fileHits) < 2 ||
		m2.find.fileHits[0].Path != "src/app.go" || m2.find.fileHits[1].Path != "data/scores.csv" {
		t.Errorf("empty ^p should show recent MRU files first, got %+v", m2.find.fileHits)
	}
	if !strings.Contains(ansi.Strip(m2.View()), "Recent Files") {
		t.Errorf("empty ^p should show Recent Files title:\n%s", ansi.Strip(m2.View()))
	}
	m2.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Empty inline sidebar filter (/) also shows Recent files immediately.
	m2.fs.focusPreview = false
	_, cmd = m2.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	drive(m2, cmd)
	if !m2.fs.filtering || len(m2.fs.flat) < 2 || m2.fs.flat[0].Path != "src/app.go" {
		t.Errorf("empty / sidebar filter should show recent files, got %+v", m2.fs.flat)
	}
	if !strings.Contains(ansi.Strip(m2.View()), "RECENT") {
		t.Errorf("empty / sidebar header should say RECENT:\n%s", ansi.Strip(m2.View()))
	}
	m2.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// Opening repoB in Session 2 restores repoB's Changes mode + preview toggle without leaking repoA's showIgnored.
	m3 := newModel(Env{Index: ix, Usage: place.Usage{}, State: st2, OpenDir: repoB})
	_, sizeCmd = m3.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m3, tea.Batch(sizeCmd, m3.Init()))
	if m3.mode != modeChanges || !m3.changesPreview {
		t.Errorf("project B not restored: mode=%v changesPreview=%v", m3.mode, m3.changesPreview)
	}
	drive(m3, m3.openFiles(repoB, true, "", 0, false))
	if m3.fs.showIgnored {
		t.Error("project A's showIgnored must not leak into project B")
	}

	// Reset project state only clears project B, leaving global layout intact.
	drive(m3, m3.resetProjectState())
	if st2.Project(repoB) != nil || st2.Project(repoA) == nil || m3.layout != layoutSplit {
		t.Errorf("resetProjectState scope wrong: B=%v A=%v layout=%v", st2.Project(repoB), st2.Project(repoA), m3.layout)
	}
}

func TestSearchEscFocusOutAndViewSwitching(t *testing.T) {
	dir := richRepo(t)
	ix := &place.Index{Places: []place.Place{{Name: filepath.Base(dir), Path: dir, Kind: place.Repo}}}
	m := newModel(Env{Index: ix, Usage: place.Usage{}, OpenDir: dir, OpenView: "files"})
	_, sizeCmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, tea.Batch(sizeCmd, m.Init()))

	// Press 4 to enter Search (empty -> input focused).
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	drive(m, cmd)
	if m.mode != modeSearch || !m.sr.editing {
		t.Fatalf("4 should open Search with input focused: mode=%v editing=%v", m.mode, m.sr.editing)
	}

	// Esc blurs search input WITHOUT leaving Search view, so 2 switches to Files.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	drive(m, cmd)
	if m.mode != modeSearch || m.sr.editing {
		t.Fatalf("first Esc in empty Search should unfocus input and stay in Search: mode=%v editing=%v", m.mode, m.sr.editing)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	drive(m, cmd)
	if m.mode != modeFiles {
		t.Fatalf("2 after Esc should switch to Files, got mode=%v", m.mode)
	}

	// Returning to Search via 4 keeps input unfocused so 1 switches to Changes immediately.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	drive(m, cmd)
	if m.mode != modeSearch || m.sr.editing {
		t.Fatalf("returning to Search via 4 should keep input unfocused: mode=%v editing=%v", m.mode, m.sr.editing)
	}
	// / focuses search input again; ^v blurs it and opens View Switcher directly.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	drive(m, cmd)
	if !m.sr.editing {
		t.Fatal("/ in Search should focus search input")
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	drive(m, cmd)
	if m.sr.editing || !m.pal.open {
		t.Fatalf("^v while editing Search should unfocus and open View Switcher: editing=%v pal=%v", m.sr.editing, m.pal.open)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc}) // close picker

	// Second Esc while unfocused in Search leaves repo view to Places.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	drive(m, cmd)
	if m.mode != modeList {
		t.Fatalf("Esc while unfocused in Search should return to Places, got mode=%v", m.mode)
	}
}

func TestPreviewLeftArrowStaysInFileAndEscReturnsToTree(t *testing.T) {
	dir := richRepo(t)
	ix := &place.Index{Places: []place.Place{{Name: filepath.Base(dir), Path: dir, Kind: place.Repo}}}
	m := newModel(Env{Index: ix, Usage: place.Usage{}, OpenDir: dir, OpenView: "files"})
	_, sizeCmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, tea.Batch(sizeCmd, m.Init()))

	drive(m, m.selectFileInTree("src/app.go", 0, true))
	if !m.fs.focusPreview {
		t.Fatal("expected focus in preview")
	}

	// Pan right, then hold left all the way past column 0: must stay in preview.
	m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if m.pv.x == 0 {
		t.Fatal("expected right arrow to pan horizontally")
	}
	for range 5 {
		m.Update(tea.KeyMsg{Type: tea.KeyLeft})
	}
	if m.pv.x != 0 || !m.fs.focusPreview {
		t.Fatalf("repeated left arrow must clamp at x=0 and stay in preview: x=%d focusPreview=%v", m.pv.x, m.fs.focusPreview)
	}

	// Only Esc returns focus to the file tree.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.fs.focusPreview || m.mode != modeFiles {
		t.Fatalf("Esc should return focus to file tree: mode=%v focusPreview=%v", m.mode, m.fs.focusPreview)
	}
}
