// Package views defines hop's built-in and custom declarative views,
// repo/path/marker scoping, glob filtering, and top-bar resolution.
package views

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/filetree"
)

// Kind identifies which screen engine powers a view.
type Kind uint8

const (
	KindChanges Kind = iota // working tree: conflicts, unstaged, staged, stashes
	KindFiles               // file tree or filtered file list + rich preview
	KindLog                 // branch history + compare with base
	KindSearch              // persistent split-pane grep + live preview
)

// DefaultBar lists the views shown in the top bar out of the box.
var DefaultBar = []string{"changes", "files", "log", "search"}

// MaxBarTabs caps numbered top-bar slots (keys 1..9).
const MaxBarTabs = 9

// View is a resolved built-in or custom view applicable to a project.
type View struct {
	ID           string
	Name         string
	Kind         Kind
	BuiltIn      bool
	GitOnly      bool
	Bar          bool // default bar preference from custom [[view]]
	HideEmpty    bool
	Repos        []string
	ExcludeRepos []string
	Detect       []string

	// File-view filtering and presentation.
	Include     []string
	Exclude     []string
	Layout      string // "" | "tree" | "flat"
	Sort        string // "" | "tree" | "name" | "recent"
	ShowIgnored bool
	Preview     string // "" | "rendered" | "raw"
	Follow      bool

	// Grep-view options.
	Query string
	Regex bool
}

// BuiltIns returns the built-in view definitions in canonical order.
func BuiltIns() []View {
	return []View{
		{ID: "changes", Name: "Changes", Kind: KindChanges, BuiltIn: true, GitOnly: true},
		{ID: "files", Name: "Files", Kind: KindFiles, BuiltIn: true, Layout: "tree", Sort: "tree"},
		{ID: "log", Name: "Log", Kind: KindLog, BuiltIn: true, GitOnly: true},
		{ID: "search", Name: "Search", Kind: KindSearch, BuiltIn: true},

		// Focused file views (available on demand by default; pinnable anytime).
		{
			ID: "docs", Name: "Docs", Kind: KindFiles, BuiltIn: true,
			Layout: "flat", Sort: "name",
			Include: []string{
				"**/*.md", "**/*.mdx", "**/*.markdown", "**/*.rst", "**/*.adoc",
				"README*", "readme*", "CHANGELOG*", "CONTRIBUTING*", "AGENTS*", "CLAUDE*", "TODO*", "LICENSE*",
			},
		},
		{
			ID: "recent", Name: "Recent", Kind: KindFiles, BuiltIn: true,
			Layout: "flat", Sort: "recent",
		},
		{
			ID: "configs", Name: "Configs", Kind: KindFiles, BuiltIn: true,
			Layout: "flat", Sort: "name",
			Include: []string{
				"**/*.toml", "**/*.yaml", "**/*.yml", "**/*.ini", "**/*.conf",
				"**/Makefile", "**/Dockerfile*", "**/docker-compose*.yml", "**/docker-compose*.yaml",
				"**/.github/**", "**/go.mod", "**/package.json", "**/tsconfig*.json",
				"**/Cargo.toml", "**/pyproject.toml", "**/.gitignore", "**/.golangci.yml", "**/.goreleaser.yml",
			},
		},
		{
			ID: "data", Name: "Data", Kind: KindFiles, BuiltIn: true,
			Layout: "flat", Sort: "name",
			Include: []string{
				"**/*.json", "**/*.jsonl", "**/*.ndjson", "**/*.csv", "**/*.tsv",
				"**/*.log", "**/*.sql", "**/*.db", "**/*.sqlite", "**/*.sqlite3",
			},
		},
		{
			ID: "tests", Name: "Tests", Kind: KindFiles, BuiltIn: true,
			Layout: "flat", Sort: "name",
			Include: []string{
				"**/*_test.go", "**/*.test.*", "**/*.spec.*",
				"**/test_*.py", "**/*_test.py", "**/tests/**", "**/__tests__/**",
			},
		},
		{
			ID: "assets", Name: "Assets", Kind: KindFiles, BuiltIn: true,
			Layout: "flat", Sort: "name",
			Include: []string{
				"**/*.png", "**/*.jpg", "**/*.jpeg", "**/*.gif", "**/*.svg", "**/*.webp", "**/*.pdf",
			},
		},
	}
}

// FromSpec converts a config.ViewSpec into a View.
func FromSpec(s config.ViewSpec) View {
	id := strings.TrimSpace(s.ID)
	name := strings.TrimSpace(s.Name)
	if name == "" {
		name = strings.ToUpper(id[:1]) + id[1:]
	}
	kind := KindFiles
	if s.Kind == "grep" {
		kind = KindSearch
	}
	layout := s.Layout
	if layout == "" && kind == KindFiles {
		if len(s.Include) > 0 || s.Sort == "recent" {
			layout = "flat"
		} else {
			layout = "tree"
		}
	}
	return View{
		ID:           id,
		Name:         name,
		Kind:         kind,
		Bar:          s.Bar,
		HideEmpty:    s.HideEmpty,
		Repos:        s.Repos,
		ExcludeRepos: s.ExcludeRepos,
		Detect:       s.Detect,
		Include:      s.Include,
		Exclude:      s.Exclude,
		Layout:       layout,
		Sort:         s.Sort,
		ShowIgnored:  s.ShowIgnored,
		Preview:      s.Preview,
		Follow:       s.Follow,
		Query:        s.Query,
		Regex:        s.Regex,
	}
}

// Resolve builds the list of all applicable views for (root, isGit) and the
// ordered top-bar subset (at most MaxBarTabs).
//
// Top-bar precedence:
//  1. projectBar (per-project live override in state.json)
//  2. repoCfg.Views (.hop.toml)
//  3. globalStateBar (global live override in state.json)
//  4. globalCfgBar (config.toml views = [...])
//  5. DefaultBar
//
// Plus any applicable custom view with Bar == true (unless projectBar explicitly
// overrides the project's bar).
func Resolve(root string, isGit bool, globalCfgBar []string, globalSpecs []config.ViewSpec, repoCfg config.RepoConfig, globalStateBar, projectBar []string) (all, bar []View) {
	merged := BuiltIns()
	byIdx := make(map[string]int, len(merged))
	for i, v := range merged {
		byIdx[v.ID] = i
	}

	applySpec := func(sp config.ViewSpec) {
		v := FromSpec(sp)
		if idx, ok := byIdx[v.ID]; ok {
			// Allow overriding a built-in view while keeping its defaults when omitted.
			prev := merged[idx]
			if sp.Name == "" {
				v.Name = prev.Name
			}
			if sp.Kind == "" {
				v.Kind = prev.Kind
			}
			if len(sp.Include) == 0 {
				v.Include = prev.Include
			}
			if sp.Layout == "" {
				v.Layout = prev.Layout
			}
			if sp.Sort == "" {
				v.Sort = prev.Sort
			}
			v.GitOnly = prev.GitOnly
			merged[idx] = v
			return
		}
		byIdx[v.ID] = len(merged)
		merged = append(merged, v)
	}

	for _, sp := range globalSpecs {
		applySpec(sp)
	}
	for _, sp := range repoCfg.ViewSpecs {
		applySpec(sp)
	}

	// Filter to views that apply to this project.
	avail := make(map[string]View, len(merged))
	for _, v := range merged {
		if !applies(v, root, isGit) {
			continue
		}
		all = append(all, v)
		avail[v.ID] = v
	}

	var wanted []string
	explicitProject := len(projectBar) > 0
	switch {
	case explicitProject:
		wanted = projectBar
	case len(repoCfg.Views) > 0:
		wanted = repoCfg.Views
	case len(globalStateBar) > 0:
		wanted = globalStateBar
	case len(globalCfgBar) > 0:
		wanted = globalCfgBar
	default:
		wanted = DefaultBar
	}

	inBar := map[string]bool{}
	for _, id := range wanted {
		if v, ok := avail[id]; ok && !inBar[id] && len(bar) < MaxBarTabs {
			inBar[id] = true
			bar = append(bar, v)
		}
	}
	// Auto-append applicable custom views marked bar = true unless user explicitly set projectBar.
	if !explicitProject {
		for _, v := range all {
			if v.Bar && !inBar[v.ID] && len(bar) < MaxBarTabs {
				inBar[v.ID] = true
				bar = append(bar, v)
			}
		}
	}
	// Guarantee at least one tab (e.g. non-git folder if user only configured git-only tabs).
	if len(bar) == 0 && len(all) > 0 {
		for _, fallback := range []string{"files", "search"} {
			if v, ok := avail[fallback]; ok {
				bar = append(bar, v)
				break
			}
		}
		if len(bar) == 0 {
			bar = append(bar, all[0])
		}
	}
	return all, bar
}

func applies(v View, root string, isGit bool) bool {
	if v.GitOnly && !isGit {
		return false
	}
	if root == "" {
		return len(v.Repos) == 0 && len(v.Detect) == 0
	}
	if len(v.Repos) > 0 && !MatchesRepo(root, v.Repos) {
		return false
	}
	if len(v.ExcludeRepos) > 0 && MatchesRepo(root, v.ExcludeRepos) {
		return false
	}
	if len(v.Detect) > 0 && !detectAny(root, v.Detect) {
		return false
	}
	return true
}

// MatchesRepo reports whether root matches any pattern in patterns.
// Patterns without '/' match the folder's basename; patterns with '/' (or leading '~')
// match the normalized full path using **-aware globs.
func MatchesRepo(root string, patterns []string) bool {
	normRoot := filepath.ToSlash(filepath.Clean(root))
	base := path.Base(normRoot)
	for _, raw := range patterns {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		if strings.HasPrefix(pat, "~/") || pat == "~" {
			pat = config.ExpandHome(pat)
		}
		pat = filepath.ToSlash(pat)
		pat = strings.TrimSuffix(pat, "/")
		if !strings.Contains(pat, "/") {
			if ok, _ := path.Match(pat, base); ok {
				return true
			}
			continue
		}
		if pat == normRoot || MatchesGlob(pat, normRoot) {
			return true
		}
		// Allow "~/Projects/LiliumApps/**" to also match "~/Projects/LiliumApps" itself.
		if strings.HasSuffix(pat, "/**") {
			prefix := strings.TrimSuffix(pat, "/**")
			if normRoot == prefix || strings.HasPrefix(normRoot, prefix+"/") {
				return true
			}
		}
	}
	return false
}

func detectAny(root string, markers []string) bool {
	for _, mk := range markers {
		mk = strings.TrimSpace(mk)
		if mk == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(mk))); err == nil {
			return true
		}
	}
	return false
}

// HasFileFilter reports whether v restricts entries via Include or Exclude globs.
func (v View) HasFileFilter() bool {
	return len(v.Include) > 0 || len(v.Exclude) > 0
}

// FilterEntries returns the subset of entries matching v.Include and not matching v.Exclude.
func FilterEntries(v View, entries []filetree.Entry) []filetree.Entry {
	if !v.HasFileFilter() {
		return entries
	}
	var out []filetree.Entry
	for _, e := range entries {
		if len(v.Include) > 0 && !matchesAnyPath(v.Include, e.Path) {
			continue
		}
		if len(v.Exclude) > 0 && matchesAnyPath(v.Exclude, e.Path) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func matchesAnyPath(patterns []string, rel string) bool {
	rel = strings.TrimPrefix(path.Clean(rel), "./")
	base := path.Base(rel)
	for _, raw := range patterns {
		pat := strings.TrimSpace(raw)
		if pat == "" {
			continue
		}
		pat = strings.TrimPrefix(filepath.ToSlash(pat), "./")
		if !strings.Contains(pat, "/") {
			if ok, _ := path.Match(pat, base); ok {
				return true
			}
			continue
		}
		if MatchesGlob(pat, rel) {
			return true
		}
	}
	return false
}

// MatchesGlob matches slash-separated paths supporting "**" across zero or more segments.
func MatchesGlob(pat, target string) bool {
	if !strings.Contains(pat, "**") {
		ok, _ := path.Match(pat, target)
		return ok
	}
	return matchSegs(strings.Split(pat, "/"), strings.Split(target, "/"))
}

func matchSegs(p, t []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			p = p[1:]
			if len(p) == 0 {
				return true
			}
			for i := 0; i <= len(t); i++ {
				if matchSegs(p, t[i:]) {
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
