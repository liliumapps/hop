package filetree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func initRepo(t *testing.T) string {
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
	write := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	write(".gitignore", "*.log\nsecret.env\n/generated/\n")
	write("README.md", "# Demo\n")
	write("src/main.go", "package main\n")
	write("src/.gitignore", "*.tmp\n")
	write("src/scratch.tmp", "temp\n")
	write("debug.log", "ignored log\n")
	write("secret.env", "API_KEY=123\n")
	write("generated/out.txt", "gen\n")
	write(".DS_Store", "junk\n")
	write("node_modules/pkg/index.js", "module.exports={}\n")
	write("notes.swp", "vim swap\n")
	write("deleted.txt", "soon gone\n")
	run("add", "-f", ".gitignore", "README.md", "src/main.go", "src/.gitignore", "deleted.txt", ".DS_Store")
	run("commit", "-q", "-m", "init")
	// Delete a tracked file without staging the deletion; it must not show in tree.
	os.Remove(filepath.Join(dir, "deleted.txt"))
	// Add an untracked non-ignored file.
	write("docs/plan.md", "# Plan\n")
	return dir
}

func TestScanRespectsGitIgnoreAndJunk(t *testing.T) {
	dir := initRepo(t)
	entries, err := Scan(context.Background(), dir, Options{IsGit: true})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	have := map[string]bool{}
	for _, e := range entries {
		have[e.Path] = true
	}
	for _, want := range []string{".gitignore", "README.md", "docs/plan.md", "src/main.go", "src/.gitignore"} {
		if !have[want] {
			t.Errorf("missing expected file %q; got %v", want, have)
		}
	}
	for _, unwanted := range []string{"debug.log", "secret.env", "generated/out.txt", "src/scratch.tmp", ".DS_Store", "node_modules/pkg/index.js", "notes.swp", "deleted.txt"} {
		if have[unwanted] {
			t.Errorf("should have excluded %q", unwanted)
		}
	}

	// ShowIgnored reveals gitignored & junk files, marked Ignored=true (except node_modules/.git).
	all, err := Scan(context.Background(), dir, Options{IsGit: true, ShowIgnored: true})
	if err != nil {
		t.Fatalf("Scan ShowIgnored: %v", err)
	}
	byPath := map[string]Entry{}
	for _, e := range all {
		byPath[e.Path] = e
	}
	if e, ok := byPath["secret.env"]; !ok || !e.Ignored {
		t.Errorf("secret.env should appear as ignored in ShowIgnored mode: %+v", byPath["secret.env"])
	}
	if e, ok := byPath["README.md"]; !ok || e.Ignored {
		t.Errorf("README.md should appear as non-ignored: %+v", byPath["README.md"])
	}
}

func TestScanNonGitRespectsGitIgnoreAndExtraIgnore(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	write(".gitignore", "*.bak\ncache/\n!important.bak\n")
	write("app.go", "package app\n")
	write("old.bak", "x\n")
	write("important.bak", "keep\n")
	write("cache/a.txt", "c\n")
	write("dist/bundle.js", "d\n")
	write("custom/skip.txt", "s\n")

	entries, err := Scan(context.Background(), dir, Options{
		IsGit:       false,
		ExtraIgnore: []string{"custom/"},
	})
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	have := map[string]bool{}
	for _, e := range entries {
		have[e.Path] = true
	}
	for _, want := range []string{"app.go", "important.bak", ".gitignore"} {
		if !have[want] {
			t.Errorf("missing %q; got %v", want, have)
		}
	}
	for _, bad := range []string{"old.bak", "cache/a.txt", "dist/bundle.js", "custom/skip.txt"} {
		if have[bad] {
			t.Errorf("unexpected %q", bad)
		}
	}
}

func TestTreeFilterDocsRecent(t *testing.T) {
	now := time.Now()
	entries := []Entry{
		{Path: "README.md", ModTime: now.Add(-2 * time.Hour)},
		{Path: "docs/plan.md", ModTime: now.Add(-1 * time.Minute)},
		{Path: "internal/tui/model.go", ModTime: now.Add(-5 * time.Minute)},
		{Path: "internal/preview/render.go", ModTime: now.Add(-10 * time.Minute)},
		{Path: "go.mod", ModTime: now.Add(-3 * time.Hour)},
	}
	tree := NewTree(entries)
	tree.Reveal("internal/tui/model.go")
	rows := tree.Rows()
	found := false
	for _, r := range rows {
		if r.Path == "internal/tui/model.go" && r.Depth == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("Reveal did not show internal/tui/model.go: %+v", rows)
	}

	// Fuzzy filter ranks exact/prefix basename matches first.
	got := Filter(entries, "mod", 10)
	if len(got) < 2 || got[0].Path != "internal/tui/model.go" {
		t.Errorf("Filter(mod) = %+v", got)
	}

	// Docs prioritizes root docs then nested markdown.
	docs := Docs(entries)
	if len(docs) != 2 || docs[0].Path != "README.md" || docs[1].Path != "docs/plan.md" {
		t.Errorf("Docs = %+v", docs)
	}

	// Recent floats dirty files first, then newest mtime.
	rec := Recent(t.TempDir(), entries, map[string]bool{"go.mod": true})
	if rec[0].Path != "go.mod" || rec[1].Path != "docs/plan.md" {
		var paths []string
		for _, e := range rec {
			paths = append(paths, e.Path)
		}
		t.Errorf("Recent = %s", strings.Join(paths, ", "))
	}
}
