// Package config loads hop's configuration and resolves its XDG paths.
package config

import (
	"crypto/sha256"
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

	// Start is what "hop" alone opens: "everywhere" (default, every place) or
	// "here" (what "hop ." opens).
	Start string `toml:"start"`

	Workers int `toml:"workers"` // parallel git processes (default: CPU count)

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

	// Hooks run in the background when something happens ([[hook]] blocks).
	Hooks []Hook `toml:"hook"`

	// Keys rebinds actions by ID; an empty key removes the binding.
	Keys map[string]StringList `toml:"keys"`

	// Actions hides or suggests actions in the palette.
	Actions Actions `toml:"actions"`

	// Problems describes unknown keys (typos) and settings hop cannot use.
	Problems []string `toml:"-"`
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

	// Commands run only after the user trusts the file (see Trust).
	Commands []Command `toml:"command"`

	Hash     string   `toml:"-"` // of the file's contents; "" without a file
	Problems []string `toml:"-"`
}

var (
	viewKind    = map[string]bool{"": true, "files": true, "grep": true}
	viewLayout  = map[string]bool{"": true, "tree": true, "flat": true}
	viewSort    = map[string]bool{"": true, "tree": true, "name": true, "recent": true}
	viewPreview = map[string]bool{"": true, "rendered": true, "raw": true}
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
		c.Problems = append(c.Problems, "unknown setting "+k.String())
	}
	if t := c.Theme; t != "" && t != "auto" && t != "dark" && t != "light" {
		c.Problems = append(c.Problems, fmt.Sprintf("theme = %q (use auto, dark, or light)", t))
	}
	if s := c.Start; s != "" && s != "everywhere" && s != "here" {
		c.Problems = append(c.Problems, fmt.Sprintf("start = %q (use everywhere or here)", s))
	}
	if c.LearnLevels <= 0 {
		c.LearnLevels = DefaultLearnLevels
	}
	var problems []string
	c.Commands, problems = checkCommands(c.Commands, "custom")
	c.Problems = append(c.Problems, problems...)
	c.Hooks, problems = checkHooks(c.Hooks)
	c.Problems = append(append(c.Problems, problems...), c.checkKeys()...)
	var previews []PreviewRule
	for i, pr := range c.Previews {
		if strings.TrimSpace(pr.Match) == "" || strings.TrimSpace(pr.Run) == "" {
			c.Problems = append(c.Problems, fmt.Sprintf("preview #%d needs match and run", i+1))
			continue
		}
		previews = append(previews, pr)
	}
	c.Previews = previews
	c.ViewSpecs, problems = checkViews(c.ViewSpecs)
	c.Problems = append(c.Problems, problems...)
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

func checkViews(in []ViewSpec) (out []ViewSpec, problems []string) {
	for i, vs := range in {
		label := vs.ID
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		bad := ""
		switch {
		case strings.TrimSpace(vs.ID) == "":
			bad = " needs id"
		case !viewKind[vs.Kind]:
			bad = fmt.Sprintf(": kind = %q (use files or grep)", vs.Kind)
		case !viewLayout[vs.Layout]:
			bad = fmt.Sprintf(": layout = %q (use tree or flat)", vs.Layout)
		case !viewSort[vs.Sort]:
			bad = fmt.Sprintf(": sort = %q (use tree, name, or recent)", vs.Sort)
		case !viewPreview[vs.Preview]:
			bad = fmt.Sprintf(": preview = %q (use rendered or raw)", vs.Preview)
		}
		if bad != "" {
			problems = append(problems, "view "+label+bad)
			continue
		}
		out = append(out, vs)
	}
	return out, problems
}

// LoadRepoConfig reads an optional .hop.toml inside dir. A missing file is an
// empty RepoConfig; Problems says what in the file cannot be used.
func LoadRepoConfig(dir string) RepoConfig {
	var rc RepoConfig
	if dir == "" {
		return rc
	}
	b, err := os.ReadFile(filepath.Join(dir, RepoFile))
	if errors.Is(err, fs.ErrNotExist) {
		return rc
	}
	if err != nil {
		return RepoConfig{Problems: []string{err.Error()}}
	}
	md, err := toml.Decode(string(b), &rc)
	if err != nil {
		return RepoConfig{Problems: []string{err.Error()}}
	}
	rc.Hash = fmt.Sprintf("%x", sha256.Sum256(b))
	for _, k := range md.Undecoded() {
		rc.Problems = append(rc.Problems, "unknown setting "+k.String())
	}
	var problems []string
	rc.ViewSpecs, problems = checkViews(rc.ViewSpecs)
	rc.Problems = append(rc.Problems, problems...)
	cmds, problems := checkCommands(rc.Commands, "x")
	rc.Problems = append(rc.Problems, problems...)
	rc.Commands = nil
	for _, c := range cmds {
		if c.Target == "folder" || c.Target == "each" {
			rc.Problems = append(rc.Problems, fmt.Sprintf("command %q: target = %q (a project's commands use repo or any)", c.Name, c.Target))
			continue
		}
		// Marked as the project's, so they never pass for the user's own.
		c.ID = "project." + strings.TrimPrefix(c.ID, "x.")
		if c.Category == "Custom" {
			c.Category = "Project"
		}
		rc.Commands = append(rc.Commands, c)
	}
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
const Template = `#:schema ./config.schema.json
# hop settings. Everything is optional; the values shown are the defaults.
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

# What "hop" alone opens: everywhere (every place), or here (the repo or folder
# you are in, like "hop ."). "hop -a" always opens every place.
# start = "everywhere"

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

# Keep everything below after the plain settings above: in TOML, a setting
# after a [section] belongs to that section.

# Keys, by action id ("hop actions" lists every id and key). One key, a list,
# or "" for none. Your keys win over built-in ones. Enter, esc, tab, arrows,
# digits, and the vim movement keys stay as they are. In the list, only ^,
# alt+, and function keys work, because letters type into the filter.
# [keys]
# "place.trash"      = "^x"
# "git.fetch"        = ["f", "f5"]
# "review.mark-all"  = ""

# Palette order, by action id or pattern. Hidden actions keep their keys.
# [actions]
# hide    = ["git.force-push", "agent.*"]
# suggest = ["custom.run-tests"]

# Custom commands. Only name and run are needed.
# run:     a shell command (or a script in any language), given these variables:
#          HOP_REPO HOP_PATH HOP_FOLDER HOP_BRANCH HOP_UPSTREAM HOP_AHEAD
#          HOP_BEHIND HOP_FILE HOP_LINE HOP_COMMIT HOP_SCREEN HOP_REPOS
# id:      for [keys] and [actions] (default: custom.<name>)
# target:  repo (default, runs in the repo) | folder (once in the opened folder)
#          | each (in every repo of the folder) | any (always)
# on:      screens: list, changes, log, files, search (default: all)
# when:    repos, files, branch (globs), dirty (true/false); all must match
# output:  status (default, last line in the status line) | terminal | silent
# name and confirm can use {repo} {branch} {folder} {path} {file} {line} {commit};
# run cannot: use the variables, quoted, so odd names are safe.
# [[command]]
# name     = "Open pull request for {branch}"
# category = "Branch"
# run      = "gh pr view --web || gh pr create --web"
#
# [[command]]
# id      = "my.deploy"
# name    = "Deploy {repo}"
# run     = "./deploy.sh"
# key     = "^y"
# on      = ["list", "changes"]
# when    = { files = "deploy.sh", branch = ["main", "release/*"], dirty = false }
# confirm = "Deploy {repo} from {branch}?"
# output  = "terminal"

# Hooks run in the background: repo.opened, repo.fetched, repo.removed, and
# command.done (a custom command ended). They get the variables above, and
# HOP_EVENT, HOP_NEW (commits a fetch brought), HOP_COMMAND, HOP_OK (1 or 0).
# [[hook]]
# on   = "repo.fetched"
# run  = 'test "$HOP_NEW" -gt 0 && say "new commits in $(basename "$HOP_REPO")"'
# when = { repos = "~/work/**" }

# A project can have its own [[view]] and [[command]] blocks in .hop.toml. hop
# asks before it runs a command from there, and again when the file changes.

# Extra folders to scan for repos, besides ~/code, ~/src, ~/projects, ...
# Keep these last: in TOML, keys after [[root]] belong to that root.
# [[root]]
# path  = "~/somewhere/else"
# depth = 4
`
