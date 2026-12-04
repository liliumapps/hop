// Package config loads hop's configuration and resolves its XDG paths.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// DefaultDepth is how deep a root is scanned when its depth is unset.
const DefaultDepth = 4

// Root is a directory scanned for repositories.
type Root struct {
	Path  string `toml:"path"`
	Depth int    `toml:"depth"`
}

// Config is the contents of config.toml.
type Config struct {
	Roots   []Root   `toml:"root"`
	Ignore  []string `toml:"ignore"`  // extra directory names never descended into
	Handoff string   `toml:"handoff"` // git tool for g: preset (lazygit, gitui, tig, fork, ...) or command with {dir}
	Editor  string   `toml:"editor"`  // editor for e: preset (code, idea, nvim, ...) or command with {file} {line} {dir}
	Opener  string   `toml:"opener"`  // folder opener for o: preset (finder, code, yazi, iterm, ...) or command with {dir}

	Diff     string `toml:"diff"`      // diff filter reading a plain diff on stdin, {width} filled in (e.g. delta)
	DiffWide string `toml:"diff_wide"` // filter used when the diff pane is at least wide_at columns
	WideAt   int    `toml:"wide_at"`   // default 120

	Screen string `toml:"screen"` // "full" (default): full screen with a preview; "inline": compact list under the prompt

	// KeepOpen stops esc from closing hop at the first screen; ctrl+c quits.
	// Either way esc first steps back: palette, diff focus, changes view,
	// search, changed-only filter, opened folders.
	KeepOpen bool `toml:"keep_open"`
	Workers  int  `toml:"workers"` // parallel git processes (default: CPU count)
}

// DefaultIgnore lists directory names discovery never descends into.
var DefaultIgnore = []string{
	"node_modules", "build", "target", "dist", "vendor", "out",
	"Pods", "DerivedData", "__pycache__", "venv",
}

func xdg(env, fallback string) string {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return filepath.Join(v, "hop")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, fallback, "hop")
}

// ConfigDir holds config.toml.
func ConfigDir() string { return xdg("XDG_CONFIG_HOME", ".config") }

// DataDir holds the index, usage, and aliases.
func DataDir() string { return xdg("XDG_DATA_HOME", filepath.Join(".local", "share")) }

// StateDir holds per-shell navigation stacks.
func StateDir() string { return xdg("XDG_STATE_HOME", filepath.Join(".local", "state")) }

// File is the path of config.toml.
func File() string { return filepath.Join(ConfigDir(), "config.toml") }

// ExpandHome expands a leading ~ and cleans the path.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, p[1:])
	}
	return filepath.Clean(p)
}

// Load reads config.toml. A missing file is an empty config.
func Load() (Config, error) {
	var c Config
	_, err := toml.DecodeFile(File(), &c)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c, fmt.Errorf("%s: %w", File(), err)
	}
	if c.WideAt <= 0 {
		c.WideAt = 120
	}
	for i := range c.Roots {
		c.Roots[i].Path = ExpandHome(c.Roots[i].Path)
		if c.Roots[i].Depth <= 0 {
			c.Roots[i].Depth = DefaultDepth
		}
	}
	return c, nil
}

// IgnoreSet merges the default and configured ignore lists.
func (c Config) IgnoreSet() map[string]bool {
	m := make(map[string]bool, len(DefaultIgnore)+len(c.Ignore))
	for _, n := range DefaultIgnore {
		m[n] = true
	}
	for _, n := range c.Ignore {
		m[n] = true
	}
	return m
}

// commonRoots are folders people keep code in; the ones that exist are
// scanned without any configuration.
var commonRoots = []string{
	"code", "src", "dev", "projects", "Projects", "repos", "git", "github",
	"workspace", "work", "Developer", "go/src",
	"Documents/GitHub", "Documents/code", "Documents/projects",
}

// AllRoots returns the configured roots, the common code folders that exist,
// and the learned roots, without duplicates.
func (c Config) AllRoots(learned []string) []Root {
	home, _ := os.UserHomeDir()
	seen := map[string]bool{}
	var out []Root
	add := func(r Root) {
		if r.Depth <= 0 {
			r.Depth = DefaultDepth
		}
		// Index real paths so they match the (resolved) working directory.
		if resolved, err := filepath.EvalSymlinks(r.Path); err == nil {
			r.Path = resolved
		}
		if seen[r.Path] {
			return
		}
		if fi, err := os.Stat(r.Path); err != nil || !fi.IsDir() {
			return
		}
		seen[r.Path] = true
		out = append(out, r)
	}
	for _, r := range c.Roots {
		add(r)
	}
	if home != "" {
		for _, n := range commonRoots {
			add(Root{Path: filepath.Join(home, filepath.FromSlash(n))})
		}
	}
	for _, p := range learned {
		add(Root{Path: p, Depth: 3})
	}
	return out
}

// Links maps each symlinked root's real path to the path as written (with ~),
// so the list shows the symlinked path rather than its resolved target.
func (c Config) Links() map[string]string {
	home, _ := os.UserHomeDir()
	out := map[string]string{}
	var paths []string
	for _, r := range c.Roots {
		paths = append(paths, r.Path)
	}
	if home != "" {
		for _, n := range commonRoots {
			paths = append(paths, filepath.Join(home, filepath.FromSlash(n)))
		}
	}
	for _, p := range paths {
		if resolved, err := filepath.EvalSymlinks(p); err == nil && resolved != p {
			out[resolved] = p
		}
	}
	return out
}

// LearnedRoot picks the folder to scan around a newly visited repo: its parent,
// or its grandparent when that is still below the home directory (so
// ~/work/product/app also finds ~/work/other/app). Returns "" for repos
// directly in home or outside it.
func LearnedRoot(repo string) string {
	home, _ := os.UserHomeDir()
	parent := filepath.Dir(repo)
	if home == "" || parent == home || !strings.HasPrefix(parent, home+string(filepath.Separator)) {
		return ""
	}
	if gp := filepath.Dir(parent); gp != home {
		return gp
	}
	return parent
}
