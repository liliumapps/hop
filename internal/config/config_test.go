package config

import (
	"os"
	"path/filepath"
	"testing"
)

func mkRepo(t *testing.T, parts ...string) string {
	t.Helper()
	d := filepath.Join(parts...)
	if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLearnedRoot(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	// ~/work/product/app with a sibling product: climb to ~/work.
	app := mkRepo(t, home, "work", "product", "app")
	mkRepo(t, home, "work", "other", "svc")
	if got := LearnedRoot(app, 2); got != filepath.Join(home, "work") {
		t.Errorf("sibling products: %s", got)
	}
	if got := LearnedRoot(app, 1); got != filepath.Join(home, "work", "product") {
		t.Errorf("one level: %s", got)
	}
	// ~/Documents/Studio/kit, where ~/Documents holds nothing else: stay in Studio.
	kit := mkRepo(t, home, "Documents", "Studio", "kit")
	os.MkdirAll(filepath.Join(home, "Documents", "Taxes", "2026"), 0o755)
	if got := LearnedRoot(kit, 2); got != filepath.Join(home, "Documents", "Studio") {
		t.Errorf("lone folder must not learn ~/Documents: %s", got)
	}
	// Never home or outside it.
	if got := LearnedRoot(mkRepo(t, home, "solo"), 3); got != "" {
		t.Errorf("repo in home: %q", got)
	}
}

func TestLoadUnknownAndDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	os.MkdirAll(filepath.Join(dir, "hop"), 0o755)
	os.WriteFile(filepath.Join(dir, "hop", "config.toml"), []byte("keep_opn = true\nauto_fetch = \"30m\"\nroot_markers = [\".workspace-root\"]\n"), 0o644)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Problems) != 1 || c.Problems[0] != "unknown setting keep_opn" {
		t.Errorf("unknown = %v", c.Problems)
	}
	if c.LearnLevels != DefaultLearnLevels || c.AutoFetchEvery().Minutes() != 30 || len(c.RootMarkers) != 1 {
		t.Errorf("config = %+v", c)
	}
	// The template documents every setting and loads cleanly.
	os.WriteFile(filepath.Join(dir, "hop", "config.toml"), []byte(Template), 0o644)
	if c, err := Load(); err != nil || len(c.Problems) != 0 {
		t.Errorf("template: %v %v", err, c.Problems)
	}
	// Preview rules and file_ignore parse cleanly and validate missing fields.
	os.WriteFile(filepath.Join(dir, "hop", "config.toml"), []byte(`
file_ignore = ["*.lock", "tmp/"]
preview_wrap = true
show_ignored = false

[[preview]]
match = "*.parquet"
run = "echo ok {file}"

[[preview]]
match = "*.broken"
`), 0o644)
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.FileIgnore) != 2 || !c.PreviewWrap || len(c.Previews) != 1 || c.Previews[0].Match != "*.parquet" {
		t.Errorf("preview config = %+v", c)
	}
	if len(c.Problems) != 1 {
		t.Errorf("expected 1 validation warning for incomplete preview rule, got %v", c.Problems)
	}

	// Custom views and repo-local .hop.toml parse cleanly.
	os.WriteFile(filepath.Join(dir, "hop", "config.toml"), []byte(`
views = ["changes", "files", "log", "search"]

[[view]]
id = "todos"
name = "TODOs"
kind = "grep"
query = "TODO|FIXME"
regex = true

[[view]]
id = "bad"
kind = "bogus"
`), 0o644)
	c, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Views) != 4 || len(c.ViewSpecs) != 1 || c.ViewSpecs[0].ID != "todos" || !c.ViewSpecs[0].Regex {
		t.Errorf("views config = %+v", c)
	}
	if len(c.Problems) != 1 {
		t.Errorf("expected 1 validation warning for invalid view kind, got %v", c.Problems)
	}

	repoDir := t.TempDir()
	os.WriteFile(filepath.Join(repoDir, ".hop.toml"), []byte(`
views = ["files", "migrations"]
[[view]]
id = "migrations"
include = ["sql/**/*.sql"]
`), 0o644)
	rc := LoadRepoConfig(repoDir)
	if len(rc.Views) != 2 || len(rc.ViewSpecs) != 1 || rc.ViewSpecs[0].ID != "migrations" {
		t.Errorf("repo config = %+v", rc)
	}
}

func TestFindRoot(t *testing.T) {
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, ".workspace-root"), nil, 0o644)
	deep := filepath.Join(ws, "src", "pkg", "lib")
	os.MkdirAll(deep, 0o755)
	if got := FindRoot(deep, []string{".workspace-root"}); got != ws {
		t.Errorf("root = %q", got)
	}
	if got := FindRoot(deep, nil); got != "" {
		t.Errorf("no markers: %q", got)
	}
}

func TestStart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(filepath.Dir(File()), 0o755); err != nil {
		t.Fatal(err)
	}
	for v, ok := range map[string]bool{"here": true, "everywhere": true, "home": false} {
		if err := os.WriteFile(File(), []byte(`start = "`+v+`"`), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load()
		if err != nil || c.Start != v || (len(c.Problems) == 0) != ok {
			t.Errorf("start = %q: %+v, %v", v, c.Problems, err)
		}
	}
}
