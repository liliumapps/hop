// Package config loads hop's configuration and resolves its XDG paths.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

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

	// KeepOpen stops esc from closing hop at the first screen; ctrl+c quits.
	// Either way esc first steps back: palette, diff focus, changes view,
	// search, changed-only filter, opened folders.
	KeepOpen bool `toml:"keep_open"`
	Workers  int  `toml:"workers"` // parallel git processes (default: CPU count)

	// LearnLevels is how far above a newly visited repo hop looks for sibling
	// repos to index (default 2). A level is used only if it holds other repos.
	LearnLevels int `toml:"learn_levels"`

	// RootMarkers are files or folders that mark a workspace root. "hop -w"
	// (and the --key shortcut) opens hop scoped to the nearest one.
	RootMarkers []string `toml:"root_markers"`

	// AutoFetch fetches repos you look at in the background when their last
	// fetch is older than this ("30m", "2h"), repeating while hop stays open.
	// Empty: never.
	AutoFetch string `toml:"auto_fetch"`

	// Theme is "auto" (default, asks the terminal), "dark", or "light".
	Theme string `toml:"theme"`

	// Compact leaves out the space around and between the panes.
	Compact bool `toml:"compact"`

	// Agent takes review feedback: "claude", "codex", "gemini", or a command
	// with {prompt}. Empty: every installed one is offered.
	Agent string `toml:"agent"`

	// Node is the node binary for JavaScript commands (default: node on PATH).
	Node string `toml:"node"`

	// File preview & explorer settings.
	FileIgnore  []string      `toml:"file_ignore"`  // extra junk globs/dirs hidden in Files view alongside .gitignore
	ShowIgnored bool          `toml:"show_ignored"` // start Files view showing gitignored/junk files
	PreviewWrap bool          `toml:"preview_wrap"` // soft-wrap long lines in code preview by default
	Previews    []PreviewRule `toml:"preview"`      // custom external previewers ([[preview]] blocks)

	// Views controls which view IDs appear in the top bar (1..9) and defines
	// custom built-in/on-demand/project-scoped views ([[view]] blocks).
	Views     []string   `toml:"views"`
	ViewSpecs []ViewSpec `toml:"view"`

	// Commands are custom palette commands ([[command]] blocks).
	Commands []Command `toml:"command"`

	// Unknown lists keys in config.toml that hop does not know (typos), and
	// problems with custom commands.
	Unknown []string `toml:"-"`
}

// Command is a custom palette command: a shell command (or a script in any
// language through a shebang) that hop runs with the current context in
// HOP_* environment variables.
type Command struct {
	Name     string `toml:"name"`     // shown in the palette
	Category string `toml:"category"` // default "Custom"
	Run      string `toml:"run"`      // run with sh -c
	// Where: "repo" (default) needs a repo and runs in it; "folder" runs once
	// in the opened or selected folder; "each" runs in every repo of that
	// folder; "any" always applies and runs in the repo, place, or cwd.
	Where string `toml:"where"`
	// Output: "status" (default) shows the last line in the status line;
	// "terminal" hands over the terminal (interactive tools); "silent".
	Output  string `toml:"output"`
	Confirm string `toml:"confirm"` // a question asked first; empty runs right away
	Key     string `toml:"key"`     // optional key, e.g. "^t" or "ctrl+t" (in the list, control keys only)
}

// PreviewRule maps a filename/path glob to an external command for rendering
// that file type in hop's preview pane.
type PreviewRule struct {
	Match string `toml:"match"` // glob matched against filename or relative path, e.g. "*.parquet"
	Run   string `toml:"run"`   // shell command; {file} {width} {height} filled in
}

// ViewSpec defines a custom view ([[view]] in config.toml or repo-local .hop.toml).
// By default bar = false so custom views stay off the top bar until opened on demand.
type ViewSpec struct {
	ID           string   `toml:"id"`
	Name         string   `toml:"name"`
	Kind         string   `toml:"kind"`          // "files" (default) | "grep"
	Bar          bool     `toml:"bar"`           // pin to top bar when matching (default: false)
	HideEmpty    bool     `toml:"hide_empty"`    // hide from top bar if 0 files match
	Repos        []string `toml:"repos"`         // repo name or path globs (supports ~ and **)
	ExcludeRepos []string `toml:"exclude_repos"` // exclude repo names or path globs
	Detect       []string `toml:"detect"`        // activate only if any of these files/dirs exist

	// kind = "files" options
	Include     []string `toml:"include"`      // path globs (supports **)
	Exclude     []string `toml:"exclude"`      // path globs
	Layout      string   `toml:"layout"`       // "" | "tree" | "flat"
	Sort        string   `toml:"sort"`         // "" | "tree" | "name" | "recent"
	ShowIgnored bool     `toml:"show_ignored"` // show gitignored/junk files in this view
	Preview     string   `toml:"preview"`      // "" | "rendered" | "raw"
	Follow      bool     `toml:"follow"`       // open preview in tail/follow mode

	// kind = "grep" options
	Query string `toml:"query"` // search pattern
	Regex bool   `toml:"regex"` // treat Query as a regular expression
}

// RepoConfig holds optional project-local view settings loaded from <root>/.hop.toml.
type RepoConfig struct {
	Views     []string   `toml:"views"`
	ViewSpecs []ViewSpec `toml:"view"`
}

var (
	viewKind    = map[string]bool{"": true, "files": true, "grep": true}
	viewLayout  = map[string]bool{"": true, "tree": true, "flat": true}
	viewSort    = map[string]bool{"": true, "tree": true, "name": true, "recent": true}
	viewPreview = map[string]bool{"": true, "rendered": true, "raw": true}
)

var (
	commandWhere  = map[string]bool{"": true, "repo": true, "folder": true, "each": true, "any": true}
	commandOutput = map[string]bool{"": true, "status": true, "terminal": true, "silent": true}
)

// DefaultLearnLevels is how many folders above a visited repo hop may learn.
const DefaultLearnLevels = 2

// AutoFetchEvery parses auto_fetch; 0 means off.
func (c Config) AutoFetchEvery() time.Duration {
	if strings.TrimSpace(c.AutoFetch) == "" {
		return 0
	}
	d, err := time.ParseDuration(strings.TrimSpace(c.AutoFetch))
	if err != nil || d < time.Minute {
		return 0
	}
	return d
}

// FindRoot returns the nearest folder at or above dir that holds one of the
// markers, or "" when there is none.
func FindRoot(dir string, markers []string) string {
	if len(markers) == 0 {
		return ""
	}
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		for _, mk := range markers {
			if mk = strings.TrimSpace(mk); mk == "" {
				continue
			}
			if _, err := os.Lstat(filepath.Join(d, mk)); err == nil {
				return d
			}
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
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

// CommandsDir holds JavaScript command files.
func CommandsDir() string { return filepath.Join(ConfigDir(), "commands") }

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
	md, err := toml.DecodeFile(File(), &c)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c, fmt.Errorf("%s: %w", File(), err)
	}
	for _, k := range md.Undecoded() {
		c.Unknown = append(c.Unknown, k.String())
	}
	if t := c.Theme; t != "" && t != "auto" && t != "dark" && t != "light" {
		c.Unknown = append(c.Unknown, fmt.Sprintf("theme = %q (use auto, dark, or light)", t))
	}
	if c.LearnLevels <= 0 {
		c.LearnLevels = DefaultLearnLevels
	}
	var cmds []Command
	for i, cmd := range c.Commands {
		label := cmd.Name
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		switch {
		case strings.TrimSpace(cmd.Name) == "" || strings.TrimSpace(cmd.Run) == "":
			c.Unknown = append(c.Unknown, "command "+label+" needs name and run")
			continue
		case !commandWhere[cmd.Where]:
			c.Unknown = append(c.Unknown, fmt.Sprintf("command %s: where = %q", label, cmd.Where))
			continue
		case !commandOutput[cmd.Output]:
			c.Unknown = append(c.Unknown, fmt.Sprintf("command %s: output = %q", label, cmd.Output))
			continue
		}
		cmds = append(cmds, cmd)
	}
	c.Commands = cmds
	var previews []PreviewRule
	for i, pr := range c.Previews {
		if strings.TrimSpace(pr.Match) == "" || strings.TrimSpace(pr.Run) == "" {
			c.Unknown = append(c.Unknown, fmt.Sprintf("preview #%d needs match and run", i+1))
			continue
		}
		previews = append(previews, pr)
	}
	c.Previews = previews
	var vspecs []ViewSpec
	for i, vs := range c.ViewSpecs {
		label := vs.ID
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		switch {
		case strings.TrimSpace(vs.ID) == "":
			c.Unknown = append(c.Unknown, "view "+label+" needs id")
			continue
		case !viewKind[vs.Kind]:
			c.Unknown = append(c.Unknown, fmt.Sprintf("view %s: kind = %q", label, vs.Kind))
			continue
		case !viewLayout[vs.Layout]:
			c.Unknown = append(c.Unknown, fmt.Sprintf("view %s: layout = %q", label, vs.Layout))
			continue
		case !viewSort[vs.Sort]:
			c.Unknown = append(c.Unknown, fmt.Sprintf("view %s: sort = %q", label, vs.Sort))
			continue
		case !viewPreview[vs.Preview]:
			c.Unknown = append(c.Unknown, fmt.Sprintf("view %s: preview = %q", label, vs.Preview))
			continue
		}
		vspecs = append(vspecs, vs)
	}
	c.ViewSpecs = vspecs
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

// LoadRepoConfig reads an optional .hop.toml inside dir. Missing or unreadable
// files return an empty RepoConfig.
func LoadRepoConfig(dir string) RepoConfig {
	var rc RepoConfig
	if dir == "" {
		return rc
	}
	if _, err := toml.DecodeFile(filepath.Join(dir, ".hop.toml"), &rc); err != nil {
		return RepoConfig{}
	}
	var valid []ViewSpec
	for _, vs := range rc.ViewSpecs {
		if strings.TrimSpace(vs.ID) == "" || !viewKind[vs.Kind] || !viewLayout[vs.Layout] || !viewSort[vs.Sort] || !viewPreview[vs.Preview] {
			continue
		}
		valid = append(valid, vs)
	}
	rc.ViewSpecs = valid
	return rc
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

// LearnedRoot picks the folder to scan around a newly visited repo: its
// parent, then up to levels folders above it, climbing only while the next
// folder holds other repos (so ~/work/product/app also finds ~/work/other/app,
// but a repo alone in ~/Documents does not make all of ~/Documents a root).
// It never returns the home folder or anything outside it.
func LearnedRoot(repo string, levels int) string {
	home, _ := os.UserHomeDir()
	under := func(d string) bool {
		return home != "" && d != home && strings.HasPrefix(d, home+string(filepath.Separator))
	}
	root := filepath.Dir(repo)
	if !under(root) {
		return ""
	}
	for i := 1; i < levels; i++ {
		next := filepath.Dir(root)
		if !under(next) || !holdsOtherRepos(next, root) {
			break
		}
		root = next
	}
	return root
}

// holdsOtherRepos reports whether dir has a repo among its children or
// grandchildren, other than inside except.
func holdsOtherRepos(dir, except string) bool {
	isRepo := func(d string) bool {
		_, err := os.Lstat(filepath.Join(d, ".git"))
		return err == nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for i, e := range entries {
		if i > 300 {
			break
		}
		child := filepath.Join(dir, e.Name())
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || child == except {
			continue
		}
		if isRepo(child) {
			return true
		}
		sub, err := os.ReadDir(child)
		if err != nil {
			continue
		}
		for j, s := range sub {
			if j > 300 {
				break
			}
			if s.IsDir() && !strings.HasPrefix(s.Name(), ".") && isRepo(filepath.Join(child, s.Name())) {
				return true
			}
		}
	}
	return false
}

// Template is a fully commented config.toml listing every setting.
const Template = `# hop settings. Everything is optional; the values shown are the defaults.
# hop reports unknown keys (typos) in the status line when it starts.

# Folder names never scanned.
# ignore = ["generated"]

# How many folders above a newly visited repo hop may learn as a scan root.
# A level is used only when it holds other repos.
# learn_levels = 2

# Files or folders that mark a workspace root. "hop -w" and the key bound with
# "hop init zsh --key '^G'" open hop scoped to the nearest marked folder, or
# the global list outside one.
# root_markers = []

# Editor for e (file at the line) and ^e: a preset (code, cursor, zed, subl,
# idea, goland, nvim, vim, hx, ...) or a command with {file} {line} {dir}.
# Unset: $VISUAL, then $EDITOR, then the first installed editor.
# editor = "code"

# Folder opener for o and ^o: finder, iterm, terminal, ghostty, warp, code,
# idea, yazi, ranger, lf, nnn, or a command with {dir}. Unset: the file manager.
# opener = "finder"

# Git tool for g and ^g: lazygit, gitui, tig, fork, tower, github, gitkraken,
# smerge, or a command with {dir}. Unset: the first of lazygit, gitui, tig.
# handoff = "lazygit"

# Diffs use the built-in viewer; side by side once the pane is wide_at columns.
# wide_at = 120
# An external renderer reading a plain diff on stdin ({width} = pane width):
# diff      = "delta --paging=never --line-numbers --width={width}"
# diff_wide = "delta --paging=never --side-by-side --width={width}"

# File browser & preview: respects .gitignore and hides common build/OS junk
# (node_modules, dist, build, target, vendor, .DS_Store, *.swp, ...) by default.
# Press "." in the Files view to temporarily reveal ignored files.
# file_ignore  = ["*.lock", "generated/"]
# show_ignored = false
# preview_wrap = false

# Custom previewers run before built-in renderers (Glamour Markdown, Chroma
# code, JSON/JSONL, CSV/TSV, logs, images, archives, PDF, SQLite, binary hex).
# {file}, {width}, and {height} are substituted (and set as HOP_PREVIEW_* env).
# [[preview]]
# match = "*.parquet"
# run   = "duckdb -c \"SELECT * FROM '{file}' LIMIT 50\""

# Top-bar tabs (1..9). Built-in views:
#   core:    changes, files, log, search
#   focused: docs, recent, configs, data, tests, assets (on-demand unless listed)
# views = ["changes", "files", "log", "search"]

# Custom views ([[view]]). bar defaults to false (on-demand via ^v / ^k); set
# bar = true to pin to the top bar whenever repos/detect match.
# [[view]]
# id           = "logs"
# name         = "Logs"
# kind         = "files"          # files (default) | grep
# include      = ["**/*.log", "**/*.jsonl"]
# show_ignored = true
# sort         = "recent"         # tree | name | recent
# layout       = "flat"           # tree | flat
# follow       = true
#
# [[view]]
# id    = "todos"
# name  = "TODOs"
# kind  = "grep"
# query = "TODO|FIXME|HACK"
# regex = true
#
# [[view]]
# id         = "specs"
# name       = "Specs"
# repos      = ["~/Projects/LiliumApps/**"]   # repo name or path glob
# detect     = ["docs/"]                      # optional file/dir markers
# bar        = true
# hide_empty = true
# include    = ["docs/**/*.md", "AGENTS.md", "CLAUDE.md"]

# Fetch repos you look at in the background when their last fetch is older
# than this ("30m", "2h"), and again every interval while hop stays open.
# Empty: never fetch on its own.
# auto_fetch = ""

# Esc steps back one level. At the first screen it quits, unless keep_open is
# true: then hop stays open and ctrl+c quits.
# keep_open = false

# Parallel git processes. Default: the number of CPUs.
# workers = 8

# Colours: auto asks the terminal for its background; or dark, light.
# theme = "auto"

# Fit more on screen by leaving out the space around and between the panes.
# Small terminals always do.
# compact = false

# Coding agent that gets your review feedback (a): claude, codex, gemini, or a
# command with {prompt}. Unset: hop offers the ones installed.
# agent = "claude"

# JavaScript commands: .mjs/.js files in ~/.config/hop/commands, run with your
# Node ("hop init js" writes types and an example). Default: node on PATH.
# node = "/opt/homebrew/bin/node"

# Custom commands appear in the / palette. run is a shell command (or a script
# in any language) run with these variables set:
#   HOP_REPO HOP_PATH HOP_FILE HOP_LINE HOP_BRANCH HOP_COMMIT HOP_FOLDER HOP_SCREEN
# where:   repo (default, runs in the repo) | folder (once in the opened folder)
#          | each (in every repo of the folder) | any (always)
# output:  status (default, last line in the status line) | terminal | silent
# key:     optional, e.g. "^t" (built-in keys win; in the list only control keys)
# Keep these after the plain settings above: keys after [[command]] belong to it.
# [[command]]
# name     = "Open pull request"
# category = "Branch"
# run      = "gh pr view --web || gh pr create --web"
#
# [[command]]
# name   = "Run tests"
# run    = "make test"
# output = "terminal"

# Extra folders to scan for repos, besides ~/code, ~/src, ~/projects, ...
# Keep these last: in TOML, keys after [[root]] belong to that root.
# [[root]]
# path  = "~/somewhere/else"
# depth = 4
`
