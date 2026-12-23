package config

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/liliumapps/hop/internal/place"
)

// checkFolders expands folders and patterns, and says which cannot be used.
func checkFolders(setting string, in []string) (out, problems []string) {
	for _, f := range in {
		if strings.TrimSpace(f) == "" {
			continue
		}
		p := ExpandHome(f)
		if _, err := filepath.Match(p, ""); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %q is not a valid pattern", setting, f))
			continue
		}
		if !filepath.IsAbs(p) {
			problems = append(problems, fmt.Sprintf("%s: %q must start with ~ or /", setting, f))
			continue
		}
		out = append(out, p)
	}
	return out, problems
}

func checkWorkspaces(in []WorkspaceSpec) (out []WorkspaceSpec, problems []string) {
	seen := map[string]bool{}
	for i, w := range in {
		w.Name = strings.TrimSpace(w.Name)
		label := fmt.Sprintf("workspace %q", w.Name)
		switch {
		case w.Name == "":
			problems = append(problems, fmt.Sprintf("workspace #%d needs name", i+1))
			continue
		case strings.ContainsAny(w.Name, `/\`):
			problems = append(problems, label+": the name cannot have a slash")
			continue
		case seen[w.Name]:
			problems = append(problems, label+" is there twice")
			continue
		}
		var bad []string
		w.Folders, bad = checkFolders(label, w.Folders)
		problems = append(problems, bad...)
		if len(w.Folders) == 0 {
			if len(bad) == 0 {
				problems = append(problems, label+" needs folders")
			}
			continue
		}
		seen[w.Name] = true
		out = append(out, w)
	}
	return out, problems
}

// Real resolves symlinks in the part of p before any pattern, as places are
// indexed by their real path.
func Real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	fixed, rest := p, ""
	for filepath.Dir(fixed) != fixed {
		rest = filepath.Join(filepath.Base(fixed), rest)
		fixed = filepath.Dir(fixed)
		if strings.ContainsAny(fixed, "*?[") {
			continue
		}
		if r, err := filepath.EvalSymlinks(fixed); err == nil {
			return filepath.Join(r, rest)
		}
	}
	return p
}

func reals(ps []string) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, Real(p))
	}
	return out
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// rootPaths are the folders to scan as the user wrote them: roots, or the
// usual code folders.
func (c Config) rootPaths() []string {
	if len(c.Roots) > 0 {
		return c.Roots
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		return nil
	}
	var out []string
	for _, n := range commonRoots {
		out = append(out, filepath.Join(home, filepath.FromSlash(n)))
	}
	return out
}

// ScanRoots returns every folder to scan that exists: the roots, the folders of
// the user's workspaces, and the learned folders, each once.
func (c Config) ScanRoots(learned []string) []Root {
	depth := c.ScanDepth
	if depth <= 0 {
		depth = DefaultDepth
	}
	seen := map[string]bool{}
	var out []Root
	add := func(p string, depth int) {
		if p = Real(p); !seen[p] && isDir(p) {
			seen[p] = true
			out = append(out, Root{Path: p, Depth: depth})
		}
	}
	for _, p := range c.rootPaths() {
		add(p, depth)
	}
	for _, w := range c.Workspaces {
		for _, f := range w.Folders {
			if isDir(f) {
				add(f, depth)
				continue
			}
			dirs, _ := filepath.Glob(f)
			for _, d := range dirs {
				add(d, depth)
			}
		}
	}
	for _, p := range learned {
		add(p, 3)
	}
	return out
}

// Layout is how places form workspaces with these settings.
func (c Config) Layout(learned []string) *place.Layout {
	l := &place.Layout{Markers: c.RootMarkers, Hide: reals(c.Hide)}
	for _, p := range c.rootPaths() {
		if isDir(p) {
			l.Roots = append(l.Roots, place.LayoutRoot{Path: Real(p)})
		}
	}
	chosen := len(l.Roots)
	for _, p := range learned {
		p = Real(p)
		// A learned folder inside a root is one of its workspaces.
		if !slices.ContainsFunc(l.Roots[:chosen], func(r place.LayoutRoot) bool { return place.Within(p, r.Path) }) {
			l.Roots = append(l.Roots, place.LayoutRoot{Path: p, Learned: true})
		}
	}
	for _, w := range c.Workspaces {
		l.Workspaces = append(l.Workspaces, place.Workspace{Name: w.Name, Folders: reals(w.Folders)})
	}
	return l
}

// ScanKey changes when a setting changes what a scan finds.
func (c Config) ScanKey() string {
	b, _ := json.Marshal([]any{c.Roots, c.ScanDepth, c.Hide, c.Workspaces, c.Ignore, c.RootMarkers})
	return fmt.Sprintf("%x", sha256.Sum256(b))[:16]
}

// Links maps each symlinked root's real path to the path as written (with ~),
// so the list shows the symlinked path rather than its resolved target.
func (c Config) Links() map[string]string {
	out := map[string]string{}
	for _, p := range c.rootPaths() {
		if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != p {
			out[resolved] = p
		}
	}
	return out
}

var hideSetting = regexp.MustCompile(`(?m)^hide[ \t]*=[ \t]*\[`)

// AddHide adds path to hide in config.toml and keeps the rest of the file as
// it is.
func AddHide(path string) error {
	b, err := os.ReadFile(File())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var before Config
	if _, err := toml.Decode(string(b), &before); err != nil {
		return err
	}
	if slices.Contains(before.Hide, path) {
		return nil
	}
	src, entry := string(b), strconv.Quote(path)
	if at := hideSetting.FindStringIndex(src); at != nil {
		if len(before.Hide) > 0 {
			entry += ", "
		}
		src = src[:at[1]] + entry + src[at[1]:]
	} else {
		// Above every [table], where it cannot end up belonging to one. A
		// "#:" line speaks to editors and stays first.
		head := ""
		if strings.HasPrefix(src, "#:") {
			if i := strings.IndexByte(src, '\n'); i >= 0 {
				head, src = src[:i+1], src[i+1:]
			}
		}
		src = head + "hide = [" + entry + "]\n" + src
	}
	var after Config
	if _, err := toml.Decode(src, &after); err != nil || len(after.Hide) != len(before.Hide)+1 || !slices.Contains(after.Hide, path) {
		return fmt.Errorf("could not edit %s; add %s to hide there", File(), entry)
	}
	if err := os.MkdirAll(ConfigDir(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(File(), []byte(src), 0o644)
}
