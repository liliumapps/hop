// Package filetree discovers repository and folder files while respecting
// .gitignore rules and keeping build/VCS/OS junk out of the tree.
package filetree

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/liliumapps/hop/internal/git"
)

// DefaultMaxFiles caps how many files are indexed in one view so giant repos stay instant.
const DefaultMaxFiles = 25000

// Entry is one discovered file relative to the root.
type Entry struct {
	Path    string // slash-separated, relative to root
	Size    int64
	ModTime time.Time
	Ignored bool // true when shown via ShowIgnored toggle
}

// Options control file discovery.
type Options struct {
	IsGit       bool
	ShowIgnored bool
	ExtraIgnore []string
	MaxFiles    int
}

// Scan discovers files under root, respecting .gitignore and excluding junk by default.
func Scan(ctx context.Context, root string, opts Options) ([]Entry, error) {
	maxFiles := opts.MaxFiles
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}

	if opts.IsGit && !opts.ShowIgnored {
		paths, err := git.ListFiles(ctx, root)
		if err == nil {
			out := make([]Entry, 0, min(len(paths), maxFiles))
			for _, p := range paths {
				if IsJunkPath(p, opts.ExtraIgnore) {
					continue
				}
				out = append(out, Entry{Path: p})
				if len(out) >= maxFiles {
					break
				}
			}
			sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
			return out, nil
		}
		// Fall through to filesystem walk if git fails.
	}

	// If showing ignored files inside a git repo, capture the clean set first so
	// ignored/junk entries can be flagged and rendered subtly dimmed.
	cleanSet := map[string]bool{}
	if opts.IsGit && opts.ShowIgnored {
		if paths, err := git.ListFiles(ctx, root); err == nil {
			for _, p := range paths {
				if !IsJunkPath(p, opts.ExtraIgnore) {
					cleanSet[p] = true
				}
			}
		}
	}

	matcher := loadGlobalGitIgnore()
	var out []Entry
	walkDir(ctx, root, "", matcher, opts, cleanSet, maxFiles, &out)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

func walkDir(ctx context.Context, root, rel string, parentMatcher *ignoreMatcher, opts Options, cleanSet map[string]bool, maxFiles int, out *[]Entry) {
	if ctx.Err() != nil || len(*out) >= maxFiles {
		return
	}
	dir := root
	if rel != "" {
		dir = filepath.Join(root, filepath.FromSlash(rel))
	}
	matcher := parentMatcher
	if gi := filepath.Join(dir, ".gitignore"); fileExists(gi) {
		matcher = parentMatcher.clone()
		matcher.loadFile(gi, rel)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, de := range entries {
		if ctx.Err() != nil || len(*out) >= maxFiles {
			return
		}
		name := de.Name()
		// Always skip VCS internals (.git, .hg, .svn) even in ShowIgnored mode.
		if de.IsDir() && (name == ".git" || name == ".hg" || name == ".svn") {
			continue
		}
		childRel := name
		if rel != "" {
			childRel = rel + "/" + name
		}
		if de.IsDir() {
			if !opts.ShowIgnored {
				if IsJunkDir(name, opts.ExtraIgnore) || matcher.ignored(childRel, true) {
					continue
				}
			} else if len(*out) < maxFiles && (name == "node_modules" || name == ".git") {
				// Even in ShowIgnored, skip massive dependency/VCS trees from flooding the cap.
				continue
			}
			walkDir(ctx, root, childRel, matcher, opts, cleanSet, maxFiles, out)
			continue
		}
		if de.Type()&fs.ModeSymlink != 0 {
			// Skip broken symlinks or directory symlinks to prevent cycles.
			fi, err := os.Stat(filepath.Join(dir, name))
			if err != nil || fi.IsDir() {
				continue
			}
		}
		isJunk := IsJunkPath(childRel, opts.ExtraIgnore)
		isGitIgnored := matcher.ignored(childRel, false)
		if !opts.ShowIgnored && (isJunk || isGitIgnored) {
			continue
		}
		ignored := false
		if opts.ShowIgnored {
			if opts.IsGit && len(cleanSet) > 0 {
				ignored = !cleanSet[childRel]
			} else {
				ignored = isJunk || isGitIgnored
			}
		}
		var sz int64
		var mt time.Time
		if fi, err := de.Info(); err == nil {
			sz, mt = fi.Size(), fi.ModTime()
		}
		*out = append(*out, Entry{Path: childRel, Size: sz, ModTime: mt, Ignored: ignored})
	}
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// Row is one visible line in the flattened file tree.
type Row struct {
	Path       string
	Name       string
	Dir        bool
	Depth      int
	Expanded   bool
	Ignored    bool
	ChildCount int
}

type node struct {
	name     string
	path     string
	dir      bool
	ignored  bool
	children []*node
	byName   map[string]*node
}

// Tree holds the hierarchical directory structure and expand/collapse state.
type Tree struct {
	root     *node
	entries  []Entry
	expanded map[string]bool
}

// NewTree builds a navigable tree from discovered file entries.
func NewTree(entries []Entry) *Tree {
	root := &node{dir: true, byName: map[string]*node{}}
	for _, e := range entries {
		parts := strings.Split(e.Path, "/")
		cur := root
		for i, part := range parts {
			isDir := i < len(parts)-1
			child, ok := cur.byName[part]
			if !ok {
				p := part
				if cur.path != "" {
					p = cur.path + "/" + part
				}
				child = &node{name: part, path: p, dir: isDir, ignored: e.Ignored}
				if isDir {
					child.byName = map[string]*node{}
				}
				cur.byName[part] = child
				cur.children = append(cur.children, child)
			} else if !e.Ignored {
				// A directory containing at least one non-ignored file is not ignored.
				child.ignored = false
			}
			cur = child
		}
	}
	sortNode(root)
	t := &Tree{
		root:     root,
		entries:  entries,
		expanded: map[string]bool{},
	}
	// Auto-expand top-level folders for small repositories so the structure is immediately readable.
	if len(entries) <= 45 {
		for _, ch := range root.children {
			if ch.dir {
				t.expanded[ch.path] = true
			}
		}
	}
	return t
}

func sortNode(n *node) {
	sort.Slice(n.children, func(i, j int) bool {
		a, b := n.children[i], n.children[j]
		if a.dir != b.dir {
			return a.dir
		}
		la, lb := strings.ToLower(a.name), strings.ToLower(b.name)
		if la != lb {
			return la < lb
		}
		return a.name < b.name
	})
	for _, ch := range n.children {
		if ch.dir {
			sortNode(ch)
		}
	}
}

// Entries returns all file entries in the tree.
func (t *Tree) Entries() []Entry {
	if t == nil {
		return nil
	}
	return t.entries
}

// Expanded returns a copy of currently expanded directory paths (to preserve across refreshes).
func (t *Tree) Expanded() map[string]bool {
	out := make(map[string]bool, len(t.expanded))
	for k, v := range t.expanded {
		if v {
			out[k] = true
		}
	}
	return out
}

// RestoreExpanded merges previously expanded paths into the tree.
func (t *Tree) RestoreExpanded(exp map[string]bool) {
	if t == nil || len(exp) == 0 {
		return
	}
	t.expanded = make(map[string]bool, len(exp))
	for k, v := range exp {
		if v {
			t.expanded[k] = true
		}
	}
}

// Expand opens dir.
func (t *Tree) Expand(dir string) {
	if t != nil && dir != "" {
		t.expanded[dir] = true
	}
}

// Collapse closes dir.
func (t *Tree) Collapse(dir string) {
	if t != nil {
		delete(t.expanded, dir)
	}
}

// Toggle opens or closes dir and returns its new state.
func (t *Tree) Toggle(dir string) bool {
	if t == nil || dir == "" {
		return false
	}
	if t.expanded[dir] {
		delete(t.expanded, dir)
		return false
	}
	t.expanded[dir] = true
	return true
}

// Reveal expands every parent folder leading to relPath.
func (t *Tree) Reveal(relPath string) {
	if t == nil || relPath == "" {
		return
	}
	for dir := path.Dir(relPath); dir != "." && dir != "/" && dir != ""; dir = path.Dir(dir) {
		t.expanded[dir] = true
	}
}

// Rows returns the flattened visible rows of the tree.
func (t *Tree) Rows() []Row {
	if t == nil || t.root == nil {
		return nil
	}
	var out []Row
	var visit func(n *node, depth int)
	visit = func(n *node, depth int) {
		for _, ch := range n.children {
			exp := ch.dir && t.expanded[ch.path]
			out = append(out, Row{
				Path:       ch.path,
				Name:       ch.name,
				Dir:        ch.dir,
				Depth:      depth,
				Expanded:   exp,
				Ignored:    ch.ignored,
				ChildCount: len(ch.children),
			})
			if exp {
				visit(ch, depth+1)
			}
		}
	}
	visit(t.root, 0)
	return out
}

// Filter returns entries matching query ranked by relevance (exact/prefix basename
// first, then basename contains, path contains, and fuzzy subsequence).
func Filter(entries []Entry, query string, limit int) []Entry {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		if limit > 0 && len(entries) > limit {
			return entries[:limit]
		}
		return entries
	}
	words := strings.Fields(q)
	type scored struct {
		e     Entry
		score int
	}
	var matches []scored
	for _, e := range entries {
		s := scorePath(e.Path, words)
		if s >= 0 {
			matches = append(matches, scored{e, s})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score < matches[j].score
		}
		if len(matches[i].e.Path) != len(matches[j].e.Path) {
			return len(matches[i].e.Path) < len(matches[j].e.Path)
		}
		return matches[i].e.Path < matches[j].e.Path
	})
	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]Entry, len(matches))
	for i, m := range matches {
		out[i] = m.e
	}
	return out
}

func scorePath(p string, words []string) int {
	lp := strings.ToLower(p)
	base := strings.ToLower(path.Base(p))
	joined := strings.Join(words, "")
	if base == joined {
		return 0
	}
	if strings.HasPrefix(base, joined) {
		return 1
	}
	allIn := func(hay string) bool {
		for _, w := range words {
			if !strings.Contains(hay, w) {
				return false
			}
		}
		return true
	}
	if allIn(base) {
		return 2
	}
	if allIn(lp) {
		return 3
	}
	if subseq(base, joined) {
		return 4
	}
	if subseq(lp, joined) {
		return 5
	}
	return -1
}

func subseq(hay, needle string) bool {
	i := 0
	for j := 0; j < len(hay) && i < len(needle); j++ {
		if hay[j] == needle[i] {
			i++
		}
	}
	return i == len(needle)
}

// Docs filters entries to Markdown and common project documentation files,
// with root-level docs listed first.
func Docs(entries []Entry) []Entry {
	var out []Entry
	for _, e := range entries {
		if IsDoc(e.Path) {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		di := strings.Count(out[i].Path, "/")
		dj := strings.Count(out[j].Path, "/")
		if di != dj {
			return di < dj
		}
		return strings.ToLower(out[i].Path) < strings.ToLower(out[j].Path)
	})
	return out
}

// IsDoc reports whether relPath is a Markdown or documentation file.
func IsDoc(relPath string) bool {
	lower := strings.ToLower(relPath)
	base := path.Base(lower)
	ext := path.Ext(base)
	switch ext {
	case ".md", ".mdx", ".markdown", ".rst", ".txt", ".adoc":
		return true
	}
	for _, prefix := range []string{"readme", "changelog", "contributing", "agents", "claude", "license", "todo"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	return false
}

// Recent returns entries sorted with git-dirty files first, then newest mtime first.
// For entries whose ModTime wasn't populated (e.g. git ls-files), it stats them under root.
func Recent(root string, entries []Entry, dirty map[string]bool) []Entry {
	out := make([]Entry, len(entries))
	copy(out, entries)
	// Stat up to 5000 entries to populate ModTime quickly.
	statCap := min(len(out), 5000)
	for i := 0; i < statCap; i++ {
		if out[i].ModTime.IsZero() {
			if fi, err := os.Stat(filepath.Join(root, filepath.FromSlash(out[i].Path))); err == nil {
				out[i].ModTime = fi.ModTime()
				out[i].Size = fi.Size()
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := dirty[out[i].Path], dirty[out[j].Path]
		if di != dj {
			return di
		}
		if !out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].ModTime.After(out[j].ModTime)
		}
		return out[i].Path < out[j].Path
	})
	return out
}
