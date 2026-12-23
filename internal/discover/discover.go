// Package discover finds repos and monorepo units on disk.
package discover

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/place"
)

// IsRepo reports whether dir is a git work tree root (.git dir or file).
func IsRepo(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return err == nil
}

// Gone reports whether dir is no longer a repo because it, or its .git, was
// deleted. Other errors, such as no permission, do not count.
func Gone(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return errors.Is(err, fs.ErrNotExist)
}

// Scan walks every root and returns the repos and units under it. The index
// puts them in workspaces.
func Scan(roots []config.Root, ignore map[string]bool) []place.Place {
	seen := map[string]bool{}
	var out []place.Place
	for _, r := range roots {
		for _, p := range walk(r.Path, r.Depth, ignore) {
			if !seen[p.Path] {
				seen[p.Path] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func walk(dir string, depth int, ignore map[string]bool) []place.Place {
	if IsRepo(dir) {
		repo := place.Place{Path: dir, Name: filepath.Base(dir), Kind: place.Repo}
		return append([]place.Place{repo}, Units(dir)...)
	}
	if depth <= 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var found []place.Place
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || ignore[name] {
			continue
		}
		found = append(found, walk(filepath.Join(dir, name), depth-1, ignore)...)
	}
	return found
}

// Locate maps a directory to the place it belongs to: the deepest unit or the
// repo containing it, or the workspace dir is in. It returns places that should be added to the index (a newly seen repo and its
// units) and false when dir is in no place.
func Locate(dir string, ix *place.Index) (found place.Place, newPlaces []place.Place, ok bool) {
	root := ""
	for d := dir; ; d = filepath.Dir(d) {
		if IsRepo(d) {
			root = d
			break
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	if root == "" {
		if p, ok := ix.Get(dir); ok && p.Kind == place.Group {
			return p, nil, true
		}
		if p, ok := ix.OpensAt(dir); ok {
			return p, nil, true
		}
		if p, ok := ix.GroupAbove(dir); ok {
			return p, nil, true
		}
		return place.Place{}, nil, false
	}

	var added []place.Place
	repo, ok := ix.Get(root)
	var units []place.Place
	if ok && repo.Kind == place.Repo {
		units = ix.Units(root)
	} else {
		repo = place.Place{Path: root, Name: filepath.Base(root), Kind: place.Repo, Learned: true}
		if g, ok := ix.GroupAbove(root); ok {
			repo.Parent = g.Path
		}
		units = Units(root)
		for i := range units {
			units[i].Learned = true
		}
		added = append(append(added, repo), units...)
	}

	best := repo
	for _, u := range units {
		if place.Within(dir, u.Path) && len(u.Path) > len(best.Path) {
			best = u
		}
	}
	return best, added, true
}
