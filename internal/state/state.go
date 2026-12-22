// Package state persists hop's runtime UI state across restarts:
// global viewing preferences, per-project (repo/folder) state, and
// per-starting-folder navigation state.
package state

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"sort"
	"time"

	"github.com/liliumapps/hop/internal/place"
)

const (
	Version      = 1
	maxProjects  = 200
	maxStarts    = 200
	maxRecent    = 50
	maxPositions = 60
	maxSearches  = 15
)

// Store is the top-level persisted state file (~/.local/state/hop/state.json).
type Store struct {
	Version  int                 `json:"version"`
	Global   Global              `json:"global"`
	Projects map[string]*Project `json:"projects,omitempty"`
	Starts   map[string]*Start   `json:"starts,omitempty"`
}

// Global holds user-wide viewing preferences shared across all repos.
type Global struct {
	DiffLayout   string   `json:"diffLayout,omitempty"`   // "auto" | "inline" | "split"
	FullContext  bool     `json:"fullContext,omitempty"`  // whole file vs changes-only diff
	PreviewWrap  *bool    `json:"previewWrap,omitempty"`  // nil = use config.toml default
	HideSidebar  bool     `json:"hideSidebar,omitempty"`  // sidebar collapsed
	SidebarWidth int      `json:"sidebarWidth,omitempty"` // 0 = auto, else user width in columns
	TopBar       []string `json:"topBar,omitempty"`       // customized global top-bar view IDs
}

// FilePos remembers the reading position and raw toggle inside a file.
type FilePos struct {
	Row    int   `json:"row,omitempty"`
	Scroll int   `json:"scroll,omitempty"`
	Raw    bool  `json:"raw,omitempty"`
	At     int64 `json:"at,omitempty"`
}

// Project holds persisted UI state for one repository or browsed folder.
type Project struct {
	ActiveView     string              `json:"activeView,omitempty"`     // last active view ID ("changes", "files", "log", "search", custom...)
	TopBar         []string            `json:"topBar,omitempty"`         // per-project top-bar view IDs override
	FilesView      string              `json:"filesView,omitempty"`      // "tree" | "recent" | "docs" (in default files view)
	ShowIgnored    *bool               `json:"showIgnored,omitempty"`    // nil = use config.toml default
	Expanded       []string            `json:"expanded,omitempty"`       // expanded folder paths in tree
	HasExpanded    bool                `json:"hasExpanded,omitempty"`    // distinguishes explicit empty from never saved
	SelectedFile   string              `json:"selectedFile,omitempty"`   // last selected file in Files view
	ChangesSel     string              `json:"changesSel,omitempty"`     // last selected sidebar row key in Changes
	ChangesPreview bool                `json:"changesPreview,omitempty"` // rendered preview toggle in Changes
	RecentFiles    []string            `json:"recentFiles,omitempty"`    // MRU viewed files (newest first)
	Searches       []string            `json:"searches,omitempty"`       // recent search queries (newest first)
	Positions      map[string]*FilePos `json:"positions,omitempty"`      // per-file cursor/scroll/raw
	At             int64               `json:"at"`
}

// Start holds per-starting-folder navigation state for the Places list.
type Start struct {
	Scopes   []string `json:"scopes,omitempty"`   // opened workspace folders, outermost first
	Selected string   `json:"selected,omitempty"` // selected place path
	Repo     string   `json:"repo,omitempty"`     // opened repo/folder path
	View     string   `json:"view,omitempty"`     // last active view ID
	At       int64    `json:"at"`
}

// New returns an empty initialized Store.
func New() *Store {
	return &Store{
		Version:  Version,
		Projects: map[string]*Project{},
		Starts:   map[string]*Start{},
	}
}

// Load reads state.json. Missing or corrupt files return a fresh empty Store.
func Load(path string) (*Store, error) {
	s := New()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		return New(), err
	}
	s.ensureMaps()
	s.Version = Version
	return s, nil
}

func (s *Store) ensureMaps() {
	if s.Projects == nil {
		s.Projects = map[string]*Project{}
	}
	if s.Starts == nil {
		s.Starts = map[string]*Start{}
	}
}

// Project returns the saved state for dir, or nil when none exists.
func (s *Store) Project(dir string) *Project {
	if s == nil || dir == "" || s.Projects == nil {
		return nil
	}
	return s.Projects[dir]
}

// EnsureProject returns the Project entry for dir, creating it if needed.
func (s *Store) EnsureProject(dir string) *Project {
	s.ensureMaps()
	p := s.Projects[dir]
	if p == nil {
		p = &Project{Positions: map[string]*FilePos{}}
		s.Projects[dir] = p
	}
	if p.Positions == nil {
		p.Positions = map[string]*FilePos{}
	}
	p.At = time.Now().Unix()
	return p
}

// Start returns the saved navigation state for startKey, or nil.
func (s *Store) Start(key string) *Start {
	if s == nil || key == "" || s.Starts == nil {
		return nil
	}
	return s.Starts[key]
}

// SetStart records navigation state for startKey.
func (s *Store) SetStart(key string, st Start) {
	if s == nil || key == "" {
		return
	}
	s.ensureMaps()
	st.At = time.Now().Unix()
	cp := st
	s.Starts[key] = &cp
}

// DeleteProject removes saved state for dir.
func (s *Store) DeleteProject(dir string) {
	if s != nil && s.Projects != nil {
		delete(s.Projects, dir)
	}
}

// Reset clears all global, project, and starting-folder state.
func (s *Store) Reset() {
	if s == nil {
		return
	}
	s.Version = Version
	s.Global = Global{}
	s.Projects = map[string]*Project{}
	s.Starts = map[string]*Start{}
}

// TouchRecent moves relPath to the front of p.RecentFiles (deduplicated & capped).
func (p *Project) TouchRecent(relPath string) {
	if p == nil || relPath == "" {
		return
	}
	p.RecentFiles = toFront(p.RecentFiles, relPath, maxRecent)
	p.At = time.Now().Unix()
}

// TouchSearch moves query to the front of p.Searches.
func (p *Project) TouchSearch(query string) {
	if p == nil || query == "" {
		return
	}
	p.Searches = toFront(p.Searches, query, maxSearches)
	p.At = time.Now().Unix()
}

func toFront(list []string, s string, limit int) []string {
	out := make([]string, 0, min(len(list)+1, limit))
	out = append(out, s)
	for _, x := range list {
		if x != s && x != "" && len(out) < limit {
			out = append(out, x)
		}
	}
	return out
}

// SetExpanded saves expanded folder paths in sorted order.
func (p *Project) SetExpanded(exp map[string]bool) {
	if p == nil {
		return
	}
	p.HasExpanded = true
	out := make([]string, 0, len(exp))
	for dir, on := range exp {
		if on && dir != "" {
			out = append(out, dir)
		}
	}
	sort.Strings(out)
	p.Expanded = out
	p.At = time.Now().Unix()
}

// ExpandedMap converts Expanded into a lookup map.
func (p *Project) ExpandedMap() map[string]bool {
	out := make(map[string]bool, len(p.Expanded))
	for _, dir := range p.Expanded {
		if dir != "" {
			out[dir] = true
		}
	}
	return out
}

// SavePos stores cursor/scroll/raw state for relPath and prunes old entries.
func (p *Project) SavePos(relPath string, row, scroll int, raw bool) {
	if p == nil || relPath == "" {
		return
	}
	if p.Positions == nil {
		p.Positions = map[string]*FilePos{}
	}
	now := time.Now().Unix()
	p.Positions[relPath] = &FilePos{Row: row, Scroll: scroll, Raw: raw, At: now}
	p.At = now
	if len(p.Positions) > maxPositions {
		pruneMap(p.Positions, maxPositions, func(v *FilePos) int64 { return v.At })
	}
}

// Pos returns the saved position for relPath, or nil.
func (p *Project) Pos(relPath string) *FilePos {
	if p == nil || p.Positions == nil || relPath == "" {
		return nil
	}
	return p.Positions[relPath]
}

// Save prunes stale project/start entries and writes state.json atomically.
func (s *Store) Save(path string) error {
	if s == nil {
		return nil
	}
	s.Version = Version
	s.ensureMaps()
	if len(s.Projects) > maxProjects {
		pruneMap(s.Projects, maxProjects, func(v *Project) int64 { return v.At })
	}
	if len(s.Starts) > maxStarts {
		pruneMap(s.Starts, maxStarts, func(v *Start) int64 { return v.At })
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return place.WriteFileAtomic(path, b)
}

func pruneMap[V any](m map[string]V, keep int, at func(V) int64) {
	type kv struct {
		k  string
		at int64
	}
	all := make([]kv, 0, len(m))
	for k, v := range m {
		all = append(all, kv{k, at(v)})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].at > all[j].at })
	for _, x := range all[keep:] {
		delete(m, x.k)
	}
}

// BoolPtr returns a pointer to b.
func BoolPtr(b bool) *bool { return &b }
