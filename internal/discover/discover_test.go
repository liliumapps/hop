package discover

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/place"
)

func mk(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	for p, c := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		if c == "/" {
			os.MkdirAll(full, 0o755)
			continue
		}
		os.WriteFile(full, []byte(c), 0o644)
	}
	return root
}

func TestScanAndUnits(t *testing.T) {
	root := mk(t, map[string]string{
		"prod/app/.git/HEAD":            "x",
		"prod/site/.git":                "gitdir: elsewhere",
		"mono/.git/HEAD":                "x",
		"mono/go.work":                  "go 1.22\nuse (\n\t./svc/api // comment\n\t./lib\n)\nuse ./tools\n",
		"mono/svc/api/go.mod":           "",
		"mono/lib/go.mod":               "",
		"mono/tools/go.mod":             "",
		"mono/package.json":             `{"workspaces": {"packages": ["web/*"]}}`,
		"mono/web/ui/package.json":      "{}",
		"mono/node_modules/x/.git/HEAD": "x",
		"js/.git/HEAD":                  "x",
		"js/pnpm-workspace.yaml":        "packages:\n  - 'packages/*'\n  - '!packages/skip'\n",
		"js/packages/a/package.json":    "{}",
		"rs/.git/HEAD":                  "x",
		"rs/Cargo.toml":                 "[workspace]\nmembers = [\"crates/*\"]\n",
		"rs/crates/core/Cargo.toml":     "",
		"gr/.git/HEAD":                  "x",
		"gr/settings.gradle.kts":        "include(\":app\", \":core:data\")\ninclude ':legacy'\n",
		"gr/app/":                       "/",
		"gr/core/data/":                 "/",
		"empty/nothing/":                "/",
	})
	places := Scan([]config.Root{{Path: root, Depth: 4}}, config.Config{}.IgnoreSet())
	got := map[string]place.Place{}
	for _, p := range places {
		rel, _ := filepath.Rel(root, p.Path)
		got[filepath.ToSlash(rel)] = p
	}
	want := map[string]place.Kind{
		"prod/app": place.Repo, "prod/site": place.Repo,
		"mono": place.Repo, "mono/svc/api": place.Unit, "mono/lib": place.Unit, "mono/tools": place.Unit,
		"mono/web/ui": place.Unit, "js": place.Repo, "js/packages/a": place.Unit,
		"rs": place.Repo, "rs/crates/core": place.Unit, "gr": place.Repo, "gr/app": place.Unit, "gr/core/data": place.Unit,
	}
	for rel, k := range want {
		if p, ok := got[rel]; !ok || p.Kind != k {
			t.Errorf("%s: got %+v, want kind %s", rel, p, k)
		}
	}
	for rel := range got {
		if _, ok := want[rel]; !ok {
			t.Errorf("unexpected place %s", rel)
		}
	}
	if p := got["mono/svc/api"]; p.Name != "mono/svc/api" || p.Parent != filepath.Join(root, "mono") {
		t.Errorf("unit = %+v", p)
	}

	ix := place.NewIndex(places, 1, nil)
	ix.SetLayout(&place.Layout{Roots: []place.LayoutRoot{{Path: root}}})
	ix.Arrange()
	p, added, ok := Locate(filepath.Join(root, "mono", "svc", "api", "internal"), ix)
	if !ok || p.Path != filepath.Join(root, "mono", "svc", "api") || len(added) != 0 {
		t.Errorf("locate unit = %+v %v %v", p, added, ok)
	}
	if p, _, ok := Locate(filepath.Join(root, "prod"), ix); !ok || p.Kind != place.Group {
		t.Errorf("locate group = %+v %v", p, ok)
	}
	os.MkdirAll(filepath.Join(root, "prod", "notes"), 0o755)
	if p, _, ok := Locate(filepath.Join(root, "prod", "notes"), ix); !ok || p.Name != "prod" {
		t.Errorf("a folder in a workspace = %+v %v", p, ok)
	}
	if _, _, ok := Locate(filepath.Join(root, "empty", "nothing"), ix); ok {
		t.Error("a plain folder is not a place")
	}
}

func TestLocateLearns(t *testing.T) {
	root := mk(t, map[string]string{"g/r/.git/HEAD": "x", "g/r/go.work": "use ./m\n", "g/r/m/go.mod": ""})
	ix := place.NewIndex([]place.Place{{Path: filepath.Join(root, "g"), Name: "g", Kind: place.Group}}, 1, nil)
	p, added, ok := Locate(filepath.Join(root, "g", "r", "m"), ix)
	if !ok || p.Kind != place.Unit || len(added) != 2 || !added[0].Learned || added[0].Parent != filepath.Join(root, "g") {
		t.Errorf("learn = %+v %+v %v", p, added, ok)
	}
}
