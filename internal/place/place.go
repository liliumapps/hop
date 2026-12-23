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
	Group Kind = "group" // workspace: a folder, or several, holding repos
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
	Parent   string `json:"parent,omitempty"`   // enclosing repo (units) or workspace
	Dir      string `json:"dir,omitempty"`      // where a workspace that spans folders goes; see Folder
	Above    string `json:"above,omitempty"`    // the folder above all repos of such a workspace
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

	// Config is the settings the places were scanned with; other settings
	// mean a new scan.
	Config string `json:"config,omitempty"`

	byPath  map[string]int
	layout  *Layout
	members map[string][]string // workspace → its repos, once arranged
}

// indexVersion changes when an older index cannot be used as it is.
const indexVersion = 2

func (ix *Index) reindex() {
	ix.byPath = make(map[string]int, len(ix.Places))
	for i, p := range ix.Places {
		ix.byPath[p.Path] = i
	}
}

// NewIndex builds an index from places.
func NewIndex(places []Place, scanned int64, learnedRoots []string) *Index {
	ix := &Index{Version: indexVersion, Scanned: scanned, Places: places, LearnedRoots: learnedRoots}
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

// WithoutRepo returns a copy of the index without the repo at path, its
// units, and the groups above it that hold no other repo. It reports false
// when the repo is not in the index.
func (ix *Index) WithoutRepo(path string) (*Index, bool) {
	if p, ok := ix.Get(path); !ok || p.Kind != Repo {
		return ix, false
	}
	holds := map[string]bool{} // folders above the repos that stay
	for _, p := range ix.Places {
		if p.Kind != Repo || p.Path == path {
			continue
		}
		for d := filepath.Dir(p.Path); !holds[d]; d = filepath.Dir(d) {
			holds[d] = true
		}
	}
	var keep []Place
	for _, p := range ix.Places {
		emptied := p.Kind == Group && Within(path, p.Path) && !holds[p.Path]
		if p.Path == path || (p.Kind == Unit && p.Parent == path) || emptied {
			continue
		}
		keep = append(keep, p)
	}
	out := NewIndex(keep, ix.Scanned, ix.LearnedRoots)
	out.Config, out.layout = ix.Config, ix.layout
	out.Arrange()
	return out, true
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

// ReposUnder returns the repos of the workspace dir, or for any other folder
// every repo at or below it, sorted by path.
func (ix *Index) ReposUnder(dir string) []Place {
	var out []Place
	if ms := ix.members[dir]; ms != nil {
		for _, r := range ms {
			if p, ok := ix.Get(r); ok {
				out = append(out, p)
			}
		}
		return out
	}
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

// LoadIndex reads the index; a missing file is an empty index.
func LoadIndex(path string) (*Index, error) {
	ix := &Index{Version: indexVersion}
	if err := readJSON(path, ix); err != nil {
		return NewIndex(nil, 0, nil), err
	}
	if ix.Version != indexVersion {
		ix.Version, ix.Scanned = indexVersion, 0 // scan again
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
