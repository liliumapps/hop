package place

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Layout says how repos form workspaces. The index applies it in Arrange, the
// only place that decides which workspace a repo is in.
type Layout struct {
	Roots      []LayoutRoot
	Markers    []string // a folder holding one of these is a workspace
	Workspaces []Workspace
	Hide       []string // folders or patterns left out
}

// LayoutRoot is a scanned folder. The folders in it become workspaces.
type LayoutRoot struct {
	Path string
	// Learned from a visit, not chosen: when it holds nothing but repos, the
	// folder itself is the workspace.
	Learned bool
}

// Workspace is one the user made: repos below any of its folders. Folders may
// be patterns.
type Workspace struct {
	Name    string
	Folders []string
}

// customPrefix starts the path of a workspace that spans folders. It has no
// folder of its own, so its path is only a name; see Place.Folder.
const customPrefix = "workspace:/"

// Matches reports whether path, or a folder above it, is pattern.
func Matches(path, pattern string) bool {
	for d := path; ; d = filepath.Dir(d) {
		if d == pattern {
			return true
		}
		if ok, _ := filepath.Match(pattern, d); ok {
			return true
		}
		if filepath.Dir(d) == d {
			return false
		}
	}
}

func matchesAny(path string, patterns []string) bool {
	for _, p := range patterns {
		if Matches(path, p) {
			return true
		}
	}
	return false
}

// SetLayout sets how Arrange forms workspaces.
func (ix *Index) SetLayout(l *Layout) { ix.layout = l }

// Hide leaves path out from now on.
func (ix *Index) Hide(path string) {
	l := Layout{}
	if ix.layout != nil {
		l = *ix.layout
	}
	l.Hide = append(append([]string{}, l.Hide...), path)
	ix.layout = &l
	ix.Arrange()
}

// candidate is a folder that may turn out to be a workspace.
type candidate struct {
	repos  []int
	marked bool // has a marker, so one repo is enough
	flat   bool // a learned root, with repos right in it
}

// Arrange puts every repo in its workspaces and drops hidden places. Without a
// layout it changes nothing.
func (ix *Index) Arrange() {
	l := ix.layout
	if l == nil {
		return
	}
	var out []Place
	gone := map[string]bool{}
	for _, p := range ix.Places {
		if p.Kind == Repo && matchesAny(p.Path, l.Hide) {
			gone[p.Path] = true
		}
	}
	for _, p := range ix.Places {
		if p.Kind == Group || gone[RepoOf(p)] {
			continue
		}
		if p.Kind == Repo {
			p.Parent = ""
		}
		out = append(out, p)
	}

	ix.members = map[string][]string{}
	var groups []Place
	custom := make([][]string, len(l.Workspaces))
	first := map[int]int{} // repo → the first of the user's workspaces it is in
	cands := map[string]*candidate{}
	deep := map[string]bool{} // learned roots that hold more than repos
	home, _ := os.UserHomeDir()
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	marked := markers(l.Markers)
	for i, p := range out {
		if p.Kind != Repo {
			continue
		}
		mine := false
		for w, ws := range l.Workspaces {
			if matchesAny(p.Path, ws.Folders) {
				custom[w] = append(custom[w], p.Path)
				if !mine {
					first[i], mine = w, true
				}
			}
		}
		root, inRoot := l.rootOf(p.Path)
		if inRoot && root.Learned && filepath.Dir(p.Path) != root.Path {
			deep[root.Path] = true
		}
		if mine {
			continue
		}
		dir, c := "", candidate{}
		if d := marked(filepath.Dir(p.Path), root.Path, home); d != "" {
			dir, c.marked = d, true
		} else if inRoot {
			dir = childOf(root.Path, p.Path)
			if dir == p.Path {
				if !root.Learned {
					continue // right in a root: on its own
				}
				dir, c.flat = root.Path, true
			}
		} else if dir = filepath.Dir(p.Path); dir == home || filepath.Dir(dir) == dir {
			continue
		}
		if cands[dir] == nil {
			cands[dir] = &c
		}
		cands[dir].repos = append(cands[dir].repos, i)
	}

	for w, ws := range l.Workspaces {
		if len(custom[w]) == 0 {
			continue
		}
		g := Place{Path: customPrefix + ws.Name, Name: ws.Name, Kind: Group, Above: commonDir(custom[w])}
		g.Dir = g.Above
		// It opens at the first folder listed, unless that is a pattern.
		if fi, err := os.Stat(ws.Folders[0]); err == nil && fi.IsDir() {
			g.Dir = ws.Folders[0]
		}
		if len(ws.Folders) == 1 && ix.members[ws.Folders[0]] == nil {
			_, err := os.Lstat(filepath.Join(ws.Folders[0], ".git"))
			if g.Dir == ws.Folders[0] && err != nil {
				g.Path, g.Dir, g.Above = ws.Folders[0], "", "" // it is that folder
			}
		}
		if ix.members[g.Path] != nil {
			continue
		}
		ix.members[g.Path] = custom[w]
		groups = append(groups, g)
		for i, f := range first {
			if f == w {
				out[i].Parent = g.Path
			}
		}
	}
	for dir, c := range cands {
		if ix.members[dir] != nil || (!c.marked && len(c.repos) < 2) || (c.flat && deep[dir]) {
			continue
		}
		groups = append(groups, Place{Path: dir, Name: filepath.Base(dir), Kind: Group})
		for _, i := range c.repos {
			out[i].Parent = dir
			ix.members[dir] = append(ix.members[dir], out[i].Path)
		}
	}
	out = append(out, groups...)
	ix.Places = out
	ix.sort()
}

// rootOf is the deepest root above path.
func (l *Layout) rootOf(path string) (best LayoutRoot, ok bool) {
	for _, r := range l.Roots {
		if path != r.Path && Within(path, r.Path) && len(r.Path) > len(best.Path) {
			best, ok = r, true
		}
	}
	return best, ok
}

// childOf is the folder right in root that path is in, or path itself.
func childOf(root, path string) string {
	for filepath.Dir(path) != root && filepath.Dir(path) != path {
		path = filepath.Dir(path)
	}
	return path
}

// markers returns a function that finds the nearest folder with a marker, from
// dir up to but not including root or home.
func markers(names []string) func(dir, root, home string) string {
	has := map[string]bool{}
	return func(dir, root, home string) string {
		if len(names) == 0 {
			return ""
		}
		for ; dir != root && dir != home && filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
			yes, known := has[dir]
			if !known {
				for _, n := range names {
					if _, err := os.Lstat(filepath.Join(dir, n)); err == nil {
						yes = true
						break
					}
				}
				has[dir] = yes
			}
			if yes {
				return dir
			}
		}
		return ""
	}
}

// commonDir is the deepest folder that holds every one of paths.
func commonDir(paths []string) string {
	dir := filepath.Dir(paths[0])
	for _, p := range paths[1:] {
		for !Within(p, dir) {
			dir = filepath.Dir(dir)
		}
	}
	return dir
}

// Folder is the folder to go to for a place: its path, or for a workspace that
// spans folders, the first of them.
func (p Place) Folder() string {
	if p.Dir != "" {
		return p.Dir
	}
	return p.Path
}

// Top is the folder every repo of a place is in.
func (p Place) Top() string {
	if p.Above != "" {
		return p.Above
	}
	return p.Path
}

// OpensAt returns the workspace across folders that opens at dir.
func (ix *Index) OpensAt(dir string) (Place, bool) {
	for _, p := range ix.Places {
		if p.Dir == dir && p.Dir != p.Above {
			return p, true
		}
	}
	return Place{}, false
}

// ReposWithin returns the paths of the repos on disk at or below dir, whatever
// workspaces they are in.
func (ix *Index) ReposWithin(dir string) []string {
	var out []string
	for _, p := range ix.Places {
		if p.Kind == Repo && Within(p.Path, dir) {
			out = append(out, p.Path)
		}
	}
	return out
}

// LastUsed returns when each repo and workspace was last visited, counting
// visits to anything inside it.
func (ix *Index) LastUsed(u Usage) map[string]int64 {
	last := map[string]int64{}
	for path, s := range u {
		if p, ok := ix.OpensAt(path); ok {
			last[p.Path] = max(last[p.Path], s.Last)
		}
		for d := path; ; d = filepath.Dir(d) {
			if p, ok := ix.Get(d); ok && p.Kind != Unit {
				last[d] = max(last[d], s.Last)
			}
			if filepath.Dir(d) == d || strings.HasPrefix(d, customPrefix) {
				break
			}
		}
	}
	for g, repos := range ix.members {
		for _, r := range repos {
			last[g] = max(last[g], last[r])
		}
	}
	return last
}

// SortByUse orders places by last visit, newest first, then by name.
func SortByUse(ps []Place, last map[string]int64) {
	sort.SliceStable(ps, func(i, j int) bool {
		a, b := ps[i], ps[j]
		if last[a.Path] != last[b.Path] {
			return last[a.Path] > last[b.Path]
		}
		if x, y := strings.ToLower(a.Name), strings.ToLower(b.Name); x != y {
			return x < y
		}
		return a.Path < b.Path
	})
}
