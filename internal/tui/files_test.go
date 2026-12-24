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
	if !m.changesPreview || !strings.Contains(view, "Updated Title") || !strings.Contains(view, "README.md  preview") {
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
	_, cmd = m.Update(tea.MouseMsg{X: logTabX + m.sp.x, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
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
	_, cmd = m1.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("w")})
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

	// 4 opens Search ready to type; tab leaves the box, then 2 switches views.
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	drive(m, cmd)
	if m.mode != modeSearch || !m.sr.editing {
		t.Fatalf("4 should open Search with the box focused: mode=%v editing=%v", m.mode, m.sr.editing)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	drive(m, cmd)
	if m.mode != modeFiles {
		t.Fatalf("2 from Search should switch to Files directly, got mode=%v", m.mode)
	}

	// Return to Search via 4, focus input with /, and verify Esc unfocuses without leaving Search.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	drive(m, cmd)
	typeText(m, "Unique")
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if !m.sr.editing {
		t.Fatal("/ in Search should focus search input")
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	drive(m, cmd)
	if m.mode != modeSearch || m.sr.editing {
		t.Fatalf("Esc while editing Search should unfocus input and stay in Search: mode=%v editing=%v", m.mode, m.sr.editing)
	}

	// Typing a query with multiple matches and pressing Down lands on match 0 (first match).
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	drive(m, cmd)
	m.sr.input.SetValue("a")
	drive(m, m.runSearchNow())
	if len(m.sr.matches) < 2 {
		t.Fatalf("expected >=2 matches for 'a', got %d", len(m.sr.matches))
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	drive(m, cmd)
	if m.sr.editing || m.sr.cur != 0 {
		t.Fatalf("Down from search box should highlight first match (0), got editing=%v cur=%d", m.sr.editing, m.sr.cur)
	}

	// Focus right preview in Search, switch to Files and back to Search -> sidebar must regain default focus!
	m.sr.focusRight = true
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	drive(m, cmd)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	drive(m, cmd)
	if m.sr.focusRight {
		t.Fatal("returning to Search via 4 should reset focus to sidebar")
	}

	// / focuses search input again; ^v blurs it and opens View Switcher directly.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	drive(m, cmd)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	drive(m, cmd)
	if m.sr.editing || !m.pal.open {
		t.Fatalf("^v while editing Search should unfocus and open View Switcher: editing=%v pal=%v", m.sr.editing, m.pal.open)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc}) // close picker

	// Nothing is left to close, so Esc quits.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	drive(m, cmd)
	if !m.quitting {
		t.Fatalf("Esc in Search with nothing to close should quit where hop started")
	}
}

func TestDefaultSidebarFocusAndNavigationFixes(t *testing.T) {
	repoA := richRepo(t)
	repoB := richRepo(t)
	os.WriteFile(filepath.Join(repoA, "README.md"), []byte("# Modified A\n"), 0o644)
	os.WriteFile(filepath.Join(repoA, "src", "app.go"), []byte("package main\n\nfunc RunApp() string { return \"changed\" }\n"), 0o644)

	ix := place.NewIndex([]place.Place{
		{Path: repoA, Name: "repoA", Kind: place.Repo},
		{Path: repoB, Name: "repoB", Kind: place.Repo},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, OpenDir: repoA, OpenView: "changes"})
	_, sizeCmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, tea.Batch(sizeCmd, m.Init()))

	// 1) Changes starts with sidebar focused; Enter focuses diff (does not quit).
	if m.focusDiff {
		t.Fatal("Changes should default focus to sidebar")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.quitting || !m.focusDiff {
		t.Fatalf("Enter in Changes sidebar should focus diff, not quit: quitting=%v focusDiff=%v", m.quitting, m.focusDiff)
	}

	// 2) Switching to Log (3) resets focus to sidebar and defaults to latest commit (not compare with base).
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	drive(m, cmd)
	if m.mode != modeLog || m.focusDiff {
		t.Fatalf("Log should reset focus to sidebar: mode=%v focusDiff=%v", m.mode, m.focusDiff)
	}
	if r, ok := m.currentRow(); !ok || r.base || r.commit.Subject != "initial" {
		t.Fatalf("Log should default highlight to latest commit, got ok=%v row=%+v", ok, r)
	}

	// 3) Focus diff in Log, switch back to Changes (1) -> focus resets to sidebar!
	m.focusDiff = true
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	drive(m, cmd)
	if m.mode != modeChanges || m.focusDiff {
		t.Fatalf("Changes should reset focus to sidebar: mode=%v focusDiff=%v", m.mode, m.focusDiff)
	}

	// 4) home / end / G move sidebar selection when sidebar is focused.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnd})
	drive(m, cmd)
	lastRow, ok := m.currentRow()
	if !ok || lastRow.file.Path != "src/app.go" {
		t.Fatalf("End in Changes sidebar should jump to last file, got %+v", lastRow)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyHome})
	drive(m, cmd)
	firstRow, ok := m.currentRow()
	if !ok || firstRow.file.Path != "README.md" {
		t.Fatalf("Home in Changes sidebar should jump to first file, got %+v", firstRow)
	}

	// 5) Hiding sidebar (b) focuses diff, Tab does NOT focus invisible sidebar, unhiding (b) returns focus to sidebar.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	drive(m, cmd)
	if !m.hideSide || !m.focusDiff {
		t.Fatalf("b should hide sidebar and focus diff: hideSide=%v focusDiff=%v", m.hideSide, m.focusDiff)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyTab})
	if !m.focusDiff {
		t.Fatal("Tab while sidebar is hidden must keep focus in diff")
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	drive(m, cmd)
	if m.hideSide || m.focusDiff {
		t.Fatalf("second b should show sidebar and return focus to sidebar: hideSide=%v focusDiff=%v", m.hideSide, m.focusDiff)
	}

	// 6) Quick Open (^p -> Enter) opens file in Files with sidebar focused.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	drive(m, cmd)
	typeText(m, "scores")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.mode != modeFiles || m.fs.focusPreview || m.fs.selected != "data/scores.csv" {
		t.Fatalf("Quick Open should highlight file in sidebar: mode=%v focusPreview=%v sel=%q", m.mode, m.fs.focusPreview, m.fs.selected)
	}

	// 7) Clicking preview while / filter is active clears filtering (no input trap).
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	drive(m, cmd)
	if !m.fs.filtering {
		t.Fatal("expected filtering active")
	}
	_, cmd = m.Update(tea.MouseMsg{X: m.sideWidth() + 10, Y: 4, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drive(m, cmd)
	if m.fs.filtering || !m.fs.focusPreview {
		t.Fatalf("clicking preview during filter should exit filter and focus preview: filtering=%v focusPreview=%v", m.fs.filtering, m.fs.focusPreview)
	}

	// 8) Standalone Docs view leaves on single Esc (no double Esc).
	drive(m, m.openViewByID("docs"))
	if m.activeView.ID != "docs" || m.fs.focusPreview {
		t.Fatalf("expected docs view with sidebar focused: active=%q focusPreview=%v", m.activeView.ID, m.fs.focusPreview)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	drive(m, cmd)
	if !m.quitting {
		t.Fatal("single Esc from Docs view should quit where hop started")
	}
	m.quitting = false
	drive(m, call(m, (*model).showAllPlaces))

	// 9) ^v from Places targets the newly selected repo (repoB), not stale repoA.
	for i, p := range m.items {
		if p.Path == repoB {
			m.cur = i
		}
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	if !m.pal.open || !strings.Contains(m.pal.title, filepath.Base(repoB)) || m.viewRoot != repoB {
		t.Fatalf("^v in Places should target selected repoB (%s), got open=%v title=%q viewRoot=%q", filepath.Base(repoB), m.pal.open, m.pal.title, m.viewRoot)
	}

	// 10) Empty palette + Down + Enter must NOT panic, and mouse click cannot leak through open palette.
	typeText(m, "zzz_no_such_view_zzz")
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if m.mode != modeList {
		t.Fatalf("empty palette enter should stay in list, got mode=%v", m.mode)
	}
	curBefore := m.cur
	m.Update(tea.MouseMsg{X: 3, Y: 2, Button: tea.MouseButtonWheelDown})
	if m.cur != curBefore {
		t.Fatal("mouse wheel leaked through open palette to background list")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})

	// 11) Top-bar configurator preserves highlight cursor across toggles.
	drive(m, m.openView(repoA, true, "files"))
	m.openTopBarConfigurator(true)
	// Move down to row 4 (Docs) and toggle it on -> cursor stays on row 4.
	for range 4 {
		m.Update(tea.KeyMsg{Type: tea.KeyDown})
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.pal.open || m.pal.cur != 4 {
		t.Fatalf("top-bar configurator should preserve cursor at 4 after toggle, got open=%v cur=%d", m.pal.open, m.pal.cur)
	}
}

func TestNewFeaturesTrayHistoryLogFilterDiffPeekSearchWorktreesResizeAndFileOps(t *testing.T) {
	repo := richRepo(t)
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	// Make a second multi-file commit for Log outline/filter tests.
	os.WriteFile(filepath.Join(repo, "README.md"), []byte("# Hop Demo v2\n\nUpdated.\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "src", "app.go"), []byte("package main\n\nfunc RunApp() string {\n\treturn \"UniqueToken\"\n}\n"), 0o644)
	runGit("add", "README.md", "src/app.go")
	runGit("commit", "-q", "-m", "feat: multi-file update")
	// Make an unstaged change in src/app.go for diff peek + AI tray tests.
	os.WriteFile(filepath.Join(repo, "src", "app.go"), []byte("package main\n\nfunc RunApp() string {\n\treturn \"UniqueTokenChanged\"\n}\n"), 0o644)

	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, OpenDir: repo, OpenView: "files"})
	_, sizeCmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 26})
	drive(m, tea.Batch(sizeCmd, m.Init()))

	// 1) File Jump History (Alt+Left / Alt+Right)
	drive(m, m.selectFileInTree("README.md", 1, false))
	drive(m, m.selectFileInTree("src/app.go", 3, false))
	drive(m, m.selectFileInTree("data/scores.csv", 1, false))
	if m.pv.relPath != "data/scores.csv" {
		t.Fatalf("expected scores.csv, got %q", m.pv.relPath)
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyLeft, Alt: true})
	drive(m, cmd)
	if m.pv.relPath != "src/app.go" {
		t.Fatalf("Alt+Left should jump back to src/app.go, got %q", m.pv.relPath)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyLeft, Alt: true})
	drive(m, cmd)
	if m.pv.relPath != "README.md" {
		t.Fatalf("second Alt+Left should jump back to README.md, got %q", m.pv.relPath)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRight, Alt: true})
	drive(m, cmd)
	if m.pv.relPath != "src/app.go" {
		t.Fatalf("Alt+Right should jump forward to src/app.go, got %q", m.pv.relPath)
	}

	// 2) Files Quick Diff Peek (p toggle)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	drive(m, cmd)
	if !m.filesDiff || !strings.Contains(ansi.Strip(m.View()), "src/app.go  diff") || !strings.Contains(ansi.Strip(m.View()), "UniqueTokenChanged") {
		t.Fatalf("p in Files should peek git diff: filesDiff=%v\n%s", m.filesDiff, ansi.Strip(m.View()))
	}
	// Toggle back to rich file preview.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p")})
	drive(m, cmd)
	if m.filesDiff {
		t.Fatal("second p should exit Files diff peek")
	}

	// 3) AI Review / Context Tray (A with note + A with empty note + top-bar badge)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("A")})
	drive(m, cmd)
	if !m.comp.active {
		t.Fatal("A should open a comment")
	}
	typeText(m, "check return value")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if len(m.rev.Notes()) != 1 || m.rev.Notes()[0].Note != "check return value" {
		t.Fatalf("tray after 1st add = %+v", m.rev.Notes())
	}
	// Switch to Changes (1) and add a line of the diff with a blank note.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("1")})
	drive(m, cmd)
	press(m, "enter")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("A")})
	drive(m, cmd)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter}) // blank note allowed!
	drive(m, cmd)
	if len(m.rev.Notes()) != 2 {
		t.Fatalf("expected 2 tray items, got %d", len(m.rev.Notes()))
	}
	if !strings.Contains(ansi.Strip(m.View()), "✦ 2") {
		t.Errorf("top bar missing AI tray badge ✦ 2:\n%s", ansi.Strip(m.View()))
	}
	md := formatNotes(m.rev.Notes())
	if !strings.Contains(md, "### 1. `src/app.go") || !strings.Contains(md, "> check return value") || !strings.Contains(md, "### 2. `src/app.go") {
		t.Errorf("unexpected AI tray Markdown:\n%s", md)
	}

	// 4) Log Commit Outline (O), multi-file step ({ / }), and Log inline commit filter (/)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	drive(m, cmd)
	if m.mode != modeLog || len(m.dfiles) != 2 {
		t.Fatalf("Log should show 2-file commit diff: mode=%v dfiles=%d", m.mode, len(m.dfiles))
	}
	// Press O -> opens Commit Files outline picker -> move to 2nd file and Enter.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("O")})
	drive(m, cmd)
	if !m.pal.open || len(m.pal.shown) != 2 {
		t.Fatalf("O in Log should open 2-file outline picker: open=%v shown=%+v", m.pal.open, m.pal.shown)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if !m.focusDiff || m.cursorPath() != "src/app.go" {
		t.Fatalf("outline jump should focus diff on src/app.go: focusDiff=%v path=%q", m.focusDiff, m.cursorPath())
	}
	// { jumps back to previous file header (README.md).
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("{")})
	drive(m, cmd)
	if m.cursorPath() != "README.md" {
		t.Fatalf("{ in multi-file diff should jump to README.md, got %q", m.cursorPath())
	}
	// Return to Log sidebar and filter commits with /.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	drive(m, cmd)
	if !m.logFiltering {
		t.Fatal("/ in Log sidebar should open commit filter")
	}
	typeText(m, "initial")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.logFiltering {
		t.Fatal("Enter should exit log filter editing")
	}
	if r, ok := m.currentRow(); !ok || r.commit.Subject != "initial" {
		t.Fatalf("Log filter 'initial' should select initial commit, got ok=%v row=%+v", ok, r)
	}
	// Esc clears commit filter back to full log.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	drive(m, cmd)
	if m.logFilter.Value() != "" {
		t.Fatalf("Esc should clear log filter, got %q", m.logFilter.Value())
	}

	// 5) Grouped Search + inline path glob (-- *.go) + case-sensitive toggle (I)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	drive(m, cmd)
	typeText(m, "UniqueToken -- *.go")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if len(m.sr.matches) != 1 || m.sr.matches[0].Path != "src/app.go" || len(m.sr.rows) != 2 || !m.sr.rows[0].header {
		t.Fatalf("grouped search with -- *.go failed: matches=%+v rows=%+v", m.sr.matches, m.sr.rows)
	}
	// Case toggle I: searching lowercase "uniquetoken -- *.go" with caseSens=true yields 0 matches.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("I")})
	drive(m, cmd)
	if !m.sr.caseSens || !strings.Contains(ansi.Strip(m.View()), "Aa") {
		t.Fatalf("I should enable case-sensitive mode with Aa badge: caseSens=%v", m.sr.caseSens)
	}
	m.sr.input.SetValue("uniquetoken -- *.go")
	drive(m, m.runSearchNow())
	if len(m.sr.matches) != 0 {
		t.Fatalf("case-sensitive lowercase query should yield 0 matches, got %+v", m.sr.matches)
	}

	// 6) Resizable Sidebar (< / > and persisted SidebarWidth)
	w0 := m.sideWidth()
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(">")})
	drive(m, cmd)
	if m.sideWidth() != w0+3 || m.st.Global.SidebarWidth != w0+3 {
		t.Fatalf("> should widen sidebar by 3 and persist: before=%d after=%d saved=%d", w0, m.sideWidth(), m.st.Global.SidebarWidth)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("<")})
	drive(m, cmd)
	if m.sideWidth() != w0 {
		t.Fatalf("< should narrow sidebar back to %d, got %d", w0, m.sideWidth())
	}

	// 7) Basic File Ops in Files view (New, Duplicate, Rename, Delete)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	drive(m, cmd)
	drive(m, m.newFilePrompt())
	m.prompt.input.SetValue("notes/todo.txt")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if _, err := os.Stat(filepath.Join(repo, "notes", "todo.txt")); err != nil {
		t.Fatalf("new file not created: %v", err)
	}
	drive(m, m.selectFileInTree("notes/todo.txt", 1, false))
	drive(m, m.duplicateFilePrompt())
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if _, err := os.Stat(filepath.Join(repo, "notes", "todo_copy.txt")); err != nil {
		t.Fatalf("duplicate file not created: %v", err)
	}
	drive(m, m.selectFileInTree("notes/todo_copy.txt", 1, false))
	drive(m, m.renameFilePrompt())
	m.prompt.input.SetValue("notes/done.txt")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if _, err := os.Stat(filepath.Join(repo, "notes", "done.txt")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	drive(m, m.selectFileInTree("notes/done.txt", 1, false))
	var trashed string
	m.env.Trash = func(p string) error { trashed = p; return os.Remove(p) }
	drive(m, m.deleteFileConfirm())
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	drive(m, cmd)
	if _, err := os.Stat(filepath.Join(repo, "notes", "done.txt")); !os.IsNotExist(err) {
		t.Fatalf("deleted file still exists: %v", err)
	}
	if filepath.Base(trashed) != "done.txt" {
		t.Fatalf("it should go to the Trash, got %q", trashed)
	}

	// 8) Git Worktrees (create, list/switch picker, remove)
	drive(m, m.newWorktreePrompt(repo))
	typeText(m, "wt-feature")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	wtPath := filepath.Join(filepath.Dir(repo), filepath.Base(repo)+"-wt-feature")
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("new worktree not created at %s: %v", wtPath, err)
	}
	if m.viewRoot != wtPath {
		t.Fatalf("new worktree should switch viewRoot to %s, got %s", wtPath, m.viewRoot)
	}
	// Switch back to main repo via worktree picker, then remove linked worktree.
	drive(m, m.worktreePicker(wtPath))
	if !m.pal.open || len(m.pal.shown) < 2 {
		t.Fatalf("worktreePicker should list >=2 worktrees, got open=%v shown=%+v", m.pal.open, m.pal.shown)
	}
	m.pal.cur = 0 // main repo
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	drive(m, m.removeWorktreePicker(repo))
	if !m.pal.open || len(m.pal.shown) != 1 {
		t.Fatalf("removeWorktreePicker should list 1 linked worktree, got open=%v shown=%+v", m.pal.open, m.pal.shown)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	drive(m, cmd)
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("removed worktree still exists at %s", wtPath)
	}

	// 9) Scrollbar helper renders empty when content fits and thumb when overflowing.
	if got := scrollThumbCell(0, 10, 0, 10); got != "" {
		t.Errorf("scrollThumbCell should be empty when content fits, got %q", got)
	}
	if got := ansi.Strip(scrollThumbCell(0, 10, 0, 100)); got != "┃" {
		t.Errorf("scrollThumbCell top row when overflowing = %q, want ┃", got)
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

func TestRepoWideGitActionsAndBottomBranchPopup(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	repo := richRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "src", "app.go"), []byte("package main\n\nfunc RunApp() string {\n\treturn \"EditedToken\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ix := place.NewIndex([]place.Place{{Path: repo, Name: filepath.Base(repo), Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, WideAt: 80})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 26})
	drive(m, cmd)

	hasCmd := func(substr string) bool {
		for _, c := range m.commands() {
			if strings.Contains(c.name, substr) {
				return true
			}
		}
		return false
	}

	// Open Files view inside the git repo and verify common git commands are present.
	drive(m, m.openFiles(repo, true, "src/app.go", 0, false))
	for _, want := range []string{
		"Commit all changes",
		"Push and set upstream",
		"Pull (fast-forward",
		"Fetch",
		"Switch branch",
		"New branch",
		"Stage all changes",
		"Stage file  app.go",
		"Stash changes",
		"Compare with branch base",
		"Branch & sync details",
		"File history  app.go",
		"Blame line",
		"Open this line on remote",
	} {
		if !hasCmd(want) {
			t.Errorf("Files view palette missing repo-wide git action %q", want)
		}
	}

	// Verify top bar has no branch/upstream clutter and bottom bar shows compact branch chip.
	lines := strings.Split(ansi.Strip(m.View()), "\n")
	if strings.Contains(lines[0], "→") || strings.Contains(lines[0], "fetched") {
		t.Errorf("top bar should not show upstream/fetch clutter, got: %q", lines[0])
	}
	bottomLine := lines[len(lines)-1]
	if !strings.Contains(bottomLine, "⎇ ") {
		t.Errorf("bottom bar should show compact branch chip, got: %q", bottomLine)
	}

	// Open Search view and verify repo-wide git commands & File history are available there too.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("4")})
	drive(m, cmd)
	typeText(m, "EditedToken")
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	for _, want := range []string{
		"Commit all changes",
		"Fetch",
		"Switch branch",
		"Stash changes",
		"Compare with branch base",
		"Branch & sync details",
		"File history  app.go",
		"Blame line",
	} {
		if !hasCmd(want) {
			t.Errorf("Search view palette missing repo-wide git action %q", want)
		}
	}

	// Open Log view and verify repo-wide git actions are available there too.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("3")})
	drive(m, cmd)
	for _, want := range []string{
		"Commit all changes",
		"Fetch",
		"Stage all changes",
		"Stash changes",
		"Branch & sync details",
	} {
		if !hasCmd(want) {
			t.Errorf("Log view palette missing repo-wide git action %q", want)
		}
	}

	// Click the bottom branch chip, verify popup contents, and close by clicking outside.
	_ = m.View()
	_, cmd = m.Update(tea.MouseMsg{X: m.branchHit.x0 + 1 + m.sp.x, Y: m.height - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drive(m, cmd)
	if !m.bp.open {
		t.Fatal("clicking bottom branch chip should open branch popup")
	}
	pop := ansi.Strip(m.View())
	for _, want := range []string{"Upstream", "not tracking a remote", "Fetched", "Fetch", "Switch branch", "Switch to previous branch"} {
		if !strings.Contains(pop, want) {
			t.Errorf("branch popup missing %q:\n%s", want, pop)
		}
	}
	_, cmd = m.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drive(m, cmd)
	if m.bp.open {
		t.Fatal("clicking outside branch popup should close it")
	}

	// From Files view, triggering 'c' inside branch popup jumps directly to the base row in Log.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("2")})
	drive(m, cmd)
	_ = m.View()
	_, cmd = m.Update(tea.MouseMsg{X: m.branchHit.x0 + 1 + m.sp.x, Y: m.height - 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	drive(m, cmd)
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("c")})
	drive(m, cmd)
	if m.mode != modeLog {
		t.Fatalf("branch popup 'c' should open Log view, got mode=%v", m.mode)
	}
	if r, ok := m.currentRow(); !ok || !r.base {
		t.Fatalf("Compare with branch base should select base row, got ok=%v row=%+v", ok, r)
	}
}

func TestHomeFolderPreviewWorkspaceAndNonGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()

	// 1) Workspace folder with 3 repos (1 dirty on feature branch, 2 clean on main)
	ws := filepath.Join(root, "ws")
	mkRepo := func(name, branch string, dirty bool) string {
		dir := filepath.Join(ws, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		run := func(args ...string) {
			cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		run("init", "-q", "-b", branch)
		if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run("add", ".")
		run("commit", "-q", "-m", "initial commit for "+name)
		if dirty {
			if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n// edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	rAlpha := mkRepo("alpha", "feat/new-ui", true)
	rBeta := mkRepo("beta", "main", false)
	rGamma := mkRepo("gamma", "main", false)

	// 2) Non-git folder with subfolders, files, and README.md
	notes := filepath.Join(root, "notes")
	for _, d := range []string{"architecture", "specs"} {
		if err := os.MkdirAll(filepath.Join(notes, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(notes, "README.md"), []byte("# Engineering Notes\nSystem architecture overview.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notes, "roadmap.md"), []byte("Q4 goals\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ix := place.NewIndex([]place.Place{
		{Path: ws, Name: "ws", Kind: place.Group},
		{Path: rAlpha, Name: "alpha", Kind: place.Repo, Parent: ws},
		{Path: rBeta, Name: "beta", Kind: place.Repo, Parent: ws},
		{Path: rGamma, Name: "gamma", Kind: place.Repo, Parent: ws},
		{Path: notes, Name: "notes", Kind: place.Group},
	}, 1, nil)

	m := newModel(Env{Index: ix, Usage: place.Usage{}, WideAt: 80})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 26})
	drive(m, cmd)

	selectPath := func(target string) {
		for i, it := range m.items {
			if it.Path == target {
				m.cur = i
				break
			}
		}
		drive(m, tea.Batch(m.badgeCmds(), m.previewCmd()))
	}

	// Workspace preview checks
	selectPath(ws)
	wsView := ansi.Strip(m.View())
	for _, want := range []string{
		"ws  folder",
		"3 repos · 1 changed",
		"NEEDS ATTENTION  1",
		"●1",
		"⎇ feat/new-ui",
		"CLEAN  2",
		"beta · gamma",
		"RECENT ACTIVITY",
		"initial commit for",
		"BRANCHES",
		"feat/new-ui ×1  (alpha)",
	} {
		if !strings.Contains(wsView, want) {
			t.Errorf("workspace folder preview missing %q:\n%s", want, wsView)
		}
	}

	// Non-git folder preview checks
	selectPath(notes)
	notesView := ansi.Strip(m.View())
	for _, want := range []string{
		"notes  folder",
		"2 folders · 2 files",
		"CONTENTS",
		"▸ architecture/",
		"▸ specs/",
		"README.md",
		"roadmap.md",
		"System architecture overview",
	} {
		if !strings.Contains(notesView, want) {
			t.Errorf("non-git folder preview missing %q:\n%s", want, notesView)
		}
	}
}
