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
	run("add", ".gitignore", "README.md", "docs/plan.md", "src/app.go", "data/config.json", "data/scores.csv", ".DS_Store")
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
		OpenMode:   "files",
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
	os.WriteFile(filepath.Join(repo, "docs/plan.md"), []byte("# Plan v2\n\nAgent updated this section.\n"), 0o644)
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

	// Repo Grep (^f) finds unique_token_xyz in src/app.go and jumps right to line 4.
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyCtrlF})
	drive(m, cmd)
	if m.find.mode != finderGrep {
		t.Fatalf("^f did not open Grep")
	}
	typeText(m, "unique_token_xyz")
	// Trigger grep immediately without waiting for debounce timer.
	_, cmd = m.Update(grepTickMsg{seq: m.find.grepSeq, root: m.find.root, query: "unique_token_xyz"})
	drive(m, cmd)
	if len(m.find.grepHits) != 1 || m.find.grepHits[0].Path != "src/app.go" || m.find.grepHits[0].Line != 4 {
		t.Fatalf("grep hits = %+v", m.find.grepHits)
	}
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	drive(m, cmd)
	if m.pv.relPath != "src/app.go" || m.pv.doc == nil || m.pv.doc.LineAt(m.pv.cur) != 4 {
		t.Fatalf("grep jump failed: rel=%q line=%d", m.pv.relPath, m.pv.doc.LineAt(m.pv.cur))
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
