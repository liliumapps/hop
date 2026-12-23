package place

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// arranged returns "workspace: repos" lines and lone repos for repos made
// under a temporary folder. Paths in the layout are relative to it.
func arranged(t *testing.T, repos, files []string, l Layout) (got string, ix *Index, top string) {
	t.Helper()
	top, _ = filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", top)
	var ps []Place
	for _, r := range repos {
		d := filepath.Join(top, r)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		ps = append(ps, Place{Path: d, Name: filepath.Base(d), Kind: Repo})
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(top, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i := range l.Roots {
		l.Roots[i].Path = filepath.Join(top, l.Roots[i].Path)
	}
	for i := range l.Workspaces {
		for j, f := range l.Workspaces[i].Folders {
			l.Workspaces[i].Folders[j] = filepath.Join(top, f)
		}
	}
	for i, h := range l.Hide {
		l.Hide[i] = filepath.Join(top, h)
	}
	ix = NewIndex(ps, 1, nil)
	ix.SetLayout(&l)
	ix.Arrange()
	ix.Arrange() // settles: a second time changes nothing
	return describe(ix), ix, top
}

func describe(ix *Index) string {
	var out []string
	for _, p := range ix.Places {
		switch {
		case p.Kind == Group:
			var in []string
			for _, r := range ix.ReposUnder(p.Path) {
				in = append(in, r.Name)
			}
			out = append(out, p.Name+": "+strings.Join(in, " "))
		case p.Kind == Repo && p.Parent == "":
			out = append(out, p.Name)
		}
	}
	sort.Strings(out)
	return strings.Join(out, "\n")
}

func TestArrange(t *testing.T) {
	work := []string{"w/Venba/src/dao", "w/Venba/src/api", "w/T-1/docs", "w/T-1/src/dao", "w/T-2/docs",
		"w/tools/fx", "w/tools/less", "w/solo/app", "w/lone"}
	marks := []string{"w/Venba/pkg", "w/T-1/pkg", "w/T-2/pkg"}
	for name, c := range map[string]struct {
		repos, files []string
		l            Layout
		want         string
	}{
		"markers, folders of several repos, and lone repos": {work, marks,
			Layout{Roots: []LayoutRoot{{Path: "w"}}, Markers: []string{"pkg"}},
			"T-1: docs dao\nT-2: docs\nVenba: api dao\napp\nlone\ntools: fx less"},
		"a pattern makes one workspace of many": {work, marks,
			Layout{Roots: []LayoutRoot{{Path: "w"}}, Markers: []string{"pkg"}, Workspaces: []Workspace{{"Tickets", []string{"w/T-*"}}}},
			"Tickets: docs dao docs\nVenba: api dao\napp\nlone\ntools: fx less"},
		"hidden places leave": {work, marks,
			Layout{Roots: []LayoutRoot{{Path: "w"}}, Markers: []string{"pkg"}, Hide: []string{"w/T-*", "w/tools", "w/lone"}},
			"Venba: api dao\napp"},
		"a root in a root lists its folders": {[]string{"d/notes", "d/lil/kit", "d/lil/lumen/a", "d/lil/lumen/b", "d/v/x", "d/v/y"}, nil,
			Layout{Roots: []LayoutRoot{{Path: "d"}, {Path: "d/lil"}}},
			"kit\nlumen: a b\nnotes\nv: x y"},
		"repos from several folders": {[]string{"d/lil/kit", "d/lil/lumen/a", "d/lil/lumen/b", "o/c", "o/e"}, nil,
			Layout{Roots: []LayoutRoot{{Path: "d/lil"}, {Path: "o"}}, Workspaces: []Workspace{{"Lumen", []string{"d/lil/lumen", "d/lil/kit", "o/c"}}}},
			"Lumen: kit a b c\ne"},
		"a learned folder of only repos is a workspace": {[]string{"p/a", "p/b", "q/a", "q/in/b", "q/in/c"}, nil,
			Layout{Roots: []LayoutRoot{{Path: "p", Learned: true}, {Path: "q", Learned: true}}},
			"a\nin: b c\np: a b"},
		"outside every root": {[]string{"x/a", "x/b", "y/c", "home"}, nil, Layout{}, "c\nhome\nx: a b"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, _, _ := arranged(t, c.repos, c.files, c.l); got != c.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, c.want)
			}
		})
	}
}

func TestWorkspaceAcrossFolders(t *testing.T) {
	_, ix, top := arranged(t, []string{"d/lumen/a", "d/kit"}, nil,
		Layout{Workspaces: []Workspace{{"Lumen", []string{"d/lumen", "d/kit"}}, {"Only", []string{"d/lumen"}}}})
	ws, ok := ix.Get("workspace:/Lumen")
	if !ok || ws.Folder() != top+"/d/lumen" || ws.Top() != top+"/d" {
		t.Fatalf("workspace = %+v", ws)
	}
	// Named in two of the user's workspaces, a repo is in both.
	if only, ok := ix.Get(top + "/d/lumen"); !ok || only.Name != "Only" || len(ix.ReposUnder(only.Path)) != 1 {
		t.Errorf("one folder = %+v", only)
	}
	// Used through any of its repos.
	last := ix.LastUsed(Usage{top + "/d/kit/sub": {Count: 1, Last: 9}})
	if last[ws.Path] != 9 || last[top+"/d/kit"] != 9 || last[top+"/d/lumen"] != 0 {
		t.Errorf("last used = %v", last)
	}
	// Going to its first folder uses it too.
	if at, ok := ix.OpensAt(top + "/d/lumen"); !ok || at.Name != "Lumen" || ix.LastUsed(Usage{top + "/d/lumen": {Count: 1, Last: 4}})[ws.Path] != 4 {
		t.Errorf("opens at = %+v", at)
	}
	// Repos that go take an emptied workspace with them.
	ix, _ = ix.WithoutRepo(top + "/d/kit")
	ix, _ = ix.WithoutRepo(top + "/d/lumen/a")
	if len(ix.Places) != 0 {
		t.Errorf("left: %+v", ix.Places)
	}
}

// A workspace of one repo must not take the repo's own path.
func TestWorkspaceOfOneRepo(t *testing.T) {
	top, _ := filepath.EvalSymlinks(t.TempDir())
	kit := filepath.Join(top, "kit")
	if err := os.MkdirAll(filepath.Join(kit, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	ix := NewIndex([]Place{{Path: kit, Name: "kit", Kind: Repo}}, 1, nil)
	ix.SetLayout(&Layout{Workspaces: []Workspace{{"Shared", []string{kit}}}})
	ix.Arrange()
	r, _ := ix.Get(kit)
	ws, ok := ix.Get(r.Parent)
	if r.Kind != Repo || !ok || ws.Name != "Shared" || ws.Folder() != kit {
		t.Errorf("repo %+v, workspace %+v", r, ws)
	}
}
