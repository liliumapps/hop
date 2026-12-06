package filetree

import (
	"bufio"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// DefaultJunkDirs are build, dependency, VCS, cache, and IDE directories kept
// out of the file tree by default (revealed when the user toggles hidden/ignored).
var DefaultJunkDirs = map[string]bool{
	".git":             true,
	".hg":              true,
	".svn":             true,
	"node_modules":     true,
	"bower_components": true,
	"vendor":           true,
	"dist":             true,
	"build":            true,
	"out":              true,
	"target":           true,
	".next":            true,
	".nuxt":            true,
	".svelte-kit":      true,
	".turbo":           true,
	".cache":           true,
	".parcel-cache":    true,
	".webpack":         true,
	"__pycache__":      true,
	".pytest_cache":    true,
	".mypy_cache":      true,
	".ruff_cache":      true,
	".tox":             true,
	".venv":            true,
	"venv":             true,
	"Pods":             true,
	"DerivedData":      true,
	".gradle":          true,
	".idea":            true,
	".vscode":          true,
	"coverage":         true,
	".nyc_output":      true,
	".zig-cache":       true,
	"zig-out":          true,
	".terraform":       true,
	".direnv":          true,
}

// DefaultJunkFiles are exact filenames hidden by default.
var DefaultJunkFiles = map[string]bool{
	".DS_Store":   true,
	"Thumbs.db":   true,
	"desktop.ini": true,
	".localized":  true,
}

// DefaultJunkGlobs are file globs hidden by default.
var DefaultJunkGlobs = []string{
	"*.swp",
	"*.swo",
	"*~",
	"*.pyc",
	"*.pyo",
	"*.class",
	"*.o",
	"*.obj",
	"*.a",
	"*.so",
	"*.dylib",
	"*.dll",
	"*.exe",
	"*.pid",
	"*.min.js.map",
	"*.min.css.map",
}

// IsJunkDir reports whether a directory name is excluded by default or extra patterns.
func IsJunkDir(name string, extra []string) bool {
	if DefaultJunkDirs[name] {
		return true
	}
	for _, pat := range extra {
		p := strings.TrimSuffix(strings.TrimSpace(pat), "/")
		if p == "" {
			continue
		}
		if p == name {
			return true
		}
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

// IsJunkPath reports whether a slash-separated relative path is junk or matches
// any extra ignore pattern.
func IsJunkPath(rel string, extra []string) bool {
	rel = strings.TrimPrefix(path.Clean(rel), "./")
	if rel == "" || rel == "." {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, dir := range parts[:len(parts)-1] {
		if DefaultJunkDirs[dir] {
			return true
		}
	}
	base := parts[len(parts)-1]
	if DefaultJunkFiles[base] {
		return true
	}
	for _, g := range DefaultJunkGlobs {
		if ok, _ := path.Match(g, base); ok {
			return true
		}
	}
	for _, raw := range extra {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		dirOnly := strings.HasSuffix(pat, "/")
		pat = strings.TrimSuffix(pat, "/")
		pat = strings.TrimPrefix(pat, "/")
		if dirOnly {
			for _, dir := range parts[:len(parts)-1] {
				if ok, _ := path.Match(pat, dir); ok {
					return true
				}
			}
			continue
		}
		if strings.Contains(pat, "/") {
			if matchGlob(pat, rel) {
				return true
			}
			continue
		}
		// Plain segment pattern matches any directory segment or basename.
		for _, seg := range parts {
			if ok, _ := path.Match(pat, seg); ok {
				return true
			}
		}
	}
	return false
}

// gitIgnoreRule is one parsed line of a .gitignore file.
type gitIgnoreRule struct {
	base     string // slash-separated directory where the .gitignore lives ("" for root)
	pattern  string
	negate   bool
	dirOnly  bool
	anchored bool
}

// ignoreMatcher evaluates stacked .gitignore files for non-git directories.
type ignoreMatcher struct {
	rules []gitIgnoreRule
}

func (m *ignoreMatcher) loadFile(filePath, base string) {
	f, err := os.Open(filePath)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		r := gitIgnoreRule{base: base}
		if strings.HasPrefix(line, "!") {
			r.negate = true
			line = line[1:]
		}
		if strings.HasSuffix(line, "/") {
			r.dirOnly = true
			line = strings.TrimSuffix(line, "/")
		}
		if strings.HasPrefix(line, "/") {
			r.anchored = true
			line = strings.TrimPrefix(line, "/")
		} else if strings.Contains(line, "/") {
			r.anchored = true
		}
		if line == "" {
			continue
		}
		r.pattern = line
		m.rules = append(m.rules, r)
	}
}

func (m *ignoreMatcher) clone() *ignoreMatcher {
	cp := &ignoreMatcher{rules: make([]gitIgnoreRule, len(m.rules))}
	copy(cp.rules, m.rules)
	return cp
}

// ignored reports whether rel (slash-separated from scan root) is ignored.
func (m *ignoreMatcher) ignored(rel string, isDir bool) bool {
	ignored := false
	for _, r := range m.rules {
		target := rel
		if r.base != "" {
			prefix := r.base + "/"
			if !strings.HasPrefix(rel, prefix) {
				continue
			}
			target = strings.TrimPrefix(rel, prefix)
		}
		if r.dirOnly && !isDir {
			// A dirOnly rule also ignores everything inside a matching directory.
			parts := strings.Split(target, "/")
			matched := false
			for i := 0; i < len(parts)-1; i++ {
				sub := strings.Join(parts[:i+1], "/")
				if matchRule(r, sub) {
					matched = true
					break
				}
			}
			if matched {
				ignored = !r.negate
			}
			continue
		}
		if matchRule(r, target) {
			ignored = !r.negate
		}
	}
	return ignored
}

func matchRule(r gitIgnoreRule, rel string) bool {
	if r.anchored {
		return matchGlob(r.pattern, rel)
	}
	if ok, _ := path.Match(r.pattern, path.Base(rel)); ok {
		return true
	}
	return matchGlob(r.pattern, rel)
}

// matchGlob matches patterns including "**" segments against slash-separated paths.
func matchGlob(pat, target string) bool {
	if !strings.Contains(pat, "**") {
		ok, _ := path.Match(pat, target)
		return ok
	}
	pParts := strings.Split(pat, "/")
	tParts := strings.Split(target, "/")
	return matchParts(pParts, tParts)
}

func matchParts(p, t []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			p = p[1:]
			if len(p) == 0 {
				return true
			}
			for i := 0; i <= len(t); i++ {
				if matchParts(p, t[i:]) {
					return true
				}
			}
			return false
		}
		if len(t) == 0 {
			return false
		}
		if ok, _ := path.Match(p[0], t[0]); !ok {
			return false
		}
		p, t = p[1:], t[1:]
	}
	return len(t) == 0
}

// loadGlobalGitIgnore loads the user's global gitignore if present.
func loadGlobalGitIgnore() *ignoreMatcher {
	m := &ignoreMatcher{}
	home, err := os.UserHomeDir()
	if err != nil {
		return m
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	for _, p := range []string{
		filepath.Join(xdg, "git", "ignore"),
		filepath.Join(home, ".gitignore_global"),
	} {
		if _, err := os.Stat(p); err == nil {
			m.loadFile(p, "")
		}
	}
	return m
}
