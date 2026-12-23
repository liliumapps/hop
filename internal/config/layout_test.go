package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootsAndWorkspaces(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	disk, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	for _, d := range []string{disk + "/T-1", disk + "/T-2", home + "/code", home + "/kit"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(disk, home+"/work"); err != nil {
		t.Fatal(err)
	}
	c := loadText(t, `
roots = ["~/work"]
hide = ["~/work/old-*"]
[[workspace]]
name = "Tickets"
folders = ["~/work/T-*", "~/kit"]
`)
	if len(c.Problems) != 0 {
		t.Fatal(c.Problems)
	}
	var got []string
	for _, r := range c.ScanRoots(nil) {
		got = append(got, r.Path)
	}
	// Real paths, and ~/code only counts when roots is not set.
	if want := []string{disk, disk + "/T-1", disk + "/T-2", home + "/kit"}; strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("scan %v, want %v", got, want)
	}
	l := c.Layout([]string{disk + "/T-1", home + "/code"})
	if l.Hide[0] != disk+"/old-*" || l.Workspaces[0].Folders[0] != disk+"/T-*" || len(l.Roots) != 2 || !l.Roots[1].Learned {
		t.Errorf("layout = %+v", l)
	}
	// ~/work is one of the usual folders too.
	if rs := (Config{}).ScanRoots(nil); len(rs) != 2 || rs[0].Path != home+"/code" || rs[0].Depth != DefaultDepth {
		t.Errorf("without roots: %+v", rs)
	}

	c = loadText(t, "[[root]]\npath = \"~/x\"\n[[workspace]]\nname = \"a/b\"\nfolders = [\"~/x\"]\n[[workspace]]\nname = \"E\"\n[[workspace]]\nname = \"R\"\nfolders = [\"rel\"]\n")
	if p := strings.Join(c.Problems, "\n"); len(c.Problems) != 4 || !strings.Contains(p, "roots = [") || !strings.Contains(p, "slash") ||
		!strings.Contains(p, "needs folders") || !strings.Contains(p, "must start with") || len(c.Workspaces) != 0 {
		t.Errorf("problems:\n%s", p)
	}
}

func TestAddHide(t *testing.T) {
	for name, c := range map[string]struct{ before, after string }{
		"none yet":    {"#:schema ./x.json\n# mine\ntheme = \"dark\"\n[keys]\n", "#:schema ./x.json\nhide = [\"~/a b\"]\n# mine\ntheme = \"dark\"\n[keys]\n"},
		"empty list":  {"hide = []\n", "hide = [\"~/a b\"]\n"},
		"more":        {"# x\nhide = [\n  \"~/z\", # why\n]\n[keys]\n", "# x\nhide = [\"~/a b\", \n  \"~/z\", # why\n]\n[keys]\n"},
		"there":       {"hide = [\"~/a b\"]\n", "hide = [\"~/a b\"]\n"},
		"no file yet": {"", "hide = [\"~/a b\"]\n"},
	} {
		t.Run(name, func(t *testing.T) {
			loadText(t, c.before)
			if err := AddHide("~/a b"); err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(File()); string(b) != c.after {
				t.Errorf("got:\n%s\nwant:\n%s", b, c.after)
			}
		})
	}
	// Written in a way this cannot edit: leave the file alone.
	loadText(t, "\"hide\" = [\"~/z\"]\n")
	if err := AddHide("~/a"); err == nil {
		t.Error("want an error")
	}
	if b, _ := os.ReadFile(File()); string(b) != "\"hide\" = [\"~/z\"]\n" {
		t.Errorf("changed: %s", b)
	}
}
