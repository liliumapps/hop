// Package place defines jump targets and their on-disk stores: the index of
// discovered places, per-place usage, and aliases.
package place

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Kind is what a place is.
type Kind string

const (
	Group Kind = "group" // non-git folder holding repos
	Repo  Kind = "repo"  // git work tree root
	Unit  Kind = "unit"  // package or module inside a repo
)

// Order ranks kinds for tie-breaks: repos first.
func (k Kind) Order() int {
	switch k {
	case Repo:
		return 0
	case Unit:
		return 1
	default:
		return 2
	}
}

// Place is a jump target.
type Place struct {
	Path     string `json:"path"`
	Name     string `json:"name"`
	Kind     Kind   `json:"kind"`
	Parent   string `json:"parent,omitempty"`   // enclosing repo (units) or group
	Detector string `json:"detector,omitempty"` // unit detector, e.g. "go.work"
	Learned  bool   `json:"learned,omitempty"`  // added by the shell hook, not a root scan
}

// Within reports whether path is dir or below it.
func Within(path, dir string) bool {
	if path == dir {
		return true
	}
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(path, dir)
}

// Index is the set of known places.
type Index struct {
	Version int     `json:"version"`
	Scanned int64   `json:"scanned"` // unix time of the last full root scan
	Places  []Place `json:"places"`
	// Roots learned from visits: the folder holding a repo you cd'd into, so
	// its sibling repos are found too.
	LearnedRoots []string `json:"learnedRoots,omitempty"`

	byPath map[string]int
}

func (ix *Index) reindex() {
	ix.byPath = make(map[string]int, len(ix.Places))
	for i, p := range ix.Places {
		ix.byPath[p.Path] = i
	}
}

// NewIndex builds an index from places.
func NewIndex(places []Place, scanned int64, learnedRoots []string) *Index {
	ix := &Index{Version: 1, Scanned: scanned, Places: places, LearnedRoots: learnedRoots}
	ix.sort()
	return ix
}

func (ix *Index) sort() {
	sort.Slice(ix.Places, func(i, j int) bool { return ix.Places[i].Path < ix.Places[j].Path })
	ix.reindex()
}

// Get returns the place at path.
func (ix *Index) Get(path string) (Place, bool) {
	i, ok := ix.byPath[path]
	if !ok {
		return Place{}, false
	}
	return ix.Places[i], true
}

// Upsert adds or replaces a place and reports whether the index changed.
func (ix *Index) Upsert(p Place) bool {
	if i, ok := ix.byPath[p.Path]; ok {
		if ix.Places[i] == p {
			return false
		}
		ix.Places[i] = p
		return true
	}
	ix.Places = append(ix.Places, p)
	ix.sort()
	return true
}

// Units returns the units of the repo at path.
func (ix *Index) Units(repo string) []Place {
	var out []Place
	for _, p := range ix.Places {
		if p.Kind == Unit && p.Parent == repo {
			out = append(out, p)
		}
	}
	return out
}

// ReposUnder returns every repo at or below dir, sorted by path.
func (ix *Index) ReposUnder(dir string) []Place {
	var out []Place
	for _, p := range ix.Places {
		if p.Kind == Repo && Within(p.Path, dir) {
			out = append(out, p)
		}
	}
	return out
}

// GroupAbove returns the deepest indexed group strictly above path.
func (ix *Index) GroupAbove(path string) (Place, bool) {
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		if p, ok := ix.Get(d); ok && p.Kind == Group {
			return p, true
		}
		if filepath.Dir(d) == d {
			return Place{}, false
		}
	}
}

// RepoOf returns the repo path a place belongs to, or "" for groups.
func RepoOf(p Place) string {
	switch p.Kind {
	case Repo:
		return p.Path
	case Unit:
		return p.Parent
	}
	return ""
}

// GroupOf returns the group folder a place sits in: a group is its own group,
// a repo's group is its parent group (or its parent folder when it has none).
func (ix *Index) GroupOf(p Place) string {
	switch p.Kind {
	case Group:
		return p.Path
	case Unit:
		if r, ok := ix.Get(p.Parent); ok {
			return ix.GroupOf(r)
		}
		return filepath.Dir(p.Parent)
	}
	if p.Parent != "" {
		return p.Parent
	}
	return filepath.Dir(p.Path)
}

// LoadIndex reads the index; a missing file is an empty index.
func LoadIndex(path string) (*Index, error) {
	ix := &Index{Version: 1}
	if err := readJSON(path, ix); err != nil {
		return NewIndex(nil, 0, nil), err
	}
	ix.sort()
	return ix, nil
}

// Save writes the index atomically.
func (ix *Index) Save(path string) error { return writeJSON(path, ix) }

// Stat is the usage of one place.
type Stat struct {
	Count int   `json:"count"`
	Last  int64 `json:"last"`
}

// Usage maps place paths to their usage.
type Usage map[string]Stat

// LoadUsage reads usage; a missing file is empty usage.
func LoadUsage(path string) (Usage, error) {
	u := Usage{}
	err := readJSON(path, &u)
	if u == nil {
		u = Usage{}
	}
	return u, err
}

// Bump records one visit to path at now.
func (u Usage) Bump(path string, now int64) {
	s := u[path]
	s.Count++
	s.Last = now
	u[path] = s
}

// Save writes usage atomically.
func (u Usage) Save(path string) error { return writeJSON(path, u) }

// Aliases maps short names to place paths.
type Aliases map[string]string

// Save writes aliases atomically.
func (a Aliases) Save(path string) error { return writeJSON(path, a) }

// LoadAliases reads aliases; a missing file is empty.
func LoadAliases(path string) (Aliases, error) {
	a := Aliases{}
	err := readJSON(path, &a)
	if a == nil {
		a = Aliases{}
	}
	return a, err
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(path, b)
}

// WriteFileAtomic writes data via a temp file and rename.
func WriteFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// Pins are places the user keeps at the top of the list, in pin order.
type Pins []string

// LoadPins reads pins; a missing file is no pins.
func LoadPins(path string) (Pins, error) {
	var p Pins
	err := readJSON(path, &p)
	return p, err
}

// Save writes pins atomically.
func (p Pins) Save(path string) error { return writeJSON(path, p) }

// Set returns the pins as a lookup.
func (p Pins) Set() map[string]bool {
	m := make(map[string]bool, len(p))
	for _, x := range p {
		m[x] = true
	}
	return m
}

// Last is where the list was when hop closed, per starting folder.
type Last struct {
	Scopes   []string `json:"scopes,omitempty"`   // opened folders, outermost first
	Selected string   `json:"selected,omitempty"` // selected place
	Repo     string   `json:"repo,omitempty"`     // repo whose view was open
	Mode     string   `json:"mode,omitempty"`     // "changes" or "files"
	File     string   `json:"file,omitempty"`     // last selected file in files view
	At       int64    `json:"at"`
}

// Lasts maps a starting folder to where hop was.
type Lasts map[string]Last

// LoadLasts reads remembered views; a missing file is none.
func LoadLasts(path string) (Lasts, error) {
	l := Lasts{}
	err := readJSON(path, &l)
	if l == nil {
		l = Lasts{}
	}
	return l, err
}

// Save writes the remembered views, keeping the 200 most recent.
func (l Lasts) Save(path string) error {
	if len(l) > 200 {
		type kv struct {
			k  string
			at int64
		}
		var all []kv
		for k, v := range l {
			all = append(all, kv{k, v.At})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].at > all[j].at })
		for _, x := range all[200:] {
			delete(l, x.k)
		}
	}
	return writeJSON(path, l)
}
