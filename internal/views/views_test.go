package views

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/filetree"
)

func TestResolveProjectScopingAndBarVisibility(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	liliumRepo := filepath.Join(home, "Projects", "LiliumApps", "hop")
	otherRepo := filepath.Join(home, "Projects", "Other", "api")
	os.MkdirAll(filepath.Join(liliumRepo, ".github", "workflows"), 0o755)
	os.MkdirAll(otherRepo, 0o755)

	specs := []config.ViewSpec{
		// Global on-demand (bar defaults false)
		{ID: "todos", Name: "TODOs", Kind: "grep", Query: "TODO|FIXME", Regex: true},
		// Project-matched by path with bar = true
		{ID: "specs", Name: "Specs", Repos: []string{"~/Projects/LiliumApps/**"}, Bar: true, Include: []string{"docs/**/*.md"}},
		// Auto-detected by marker, on-demand
		{ID: "ci", Name: "CI", Detect: []string{".github/workflows"}, Include: []string{".github/workflows/*.yml"}},
	}

	// Inside LiliumApps/hop: specs is in top bar; todos & ci are available on demand (not in bar).
	all, bar := Resolve(liliumRepo, true, nil, specs, config.RepoConfig{}, nil, nil)
	hasAll := map[string]bool{}
	hasBar := map[string]bool{}
	for _, v := range all {
		hasAll[v.ID] = true
	}
	for _, v := range bar {
		hasBar[v.ID] = true
	}
	for _, want := range []string{"changes", "files", "log", "search", "docs", "todos", "specs", "ci"} {
		if !hasAll[want] {
			t.Errorf("lilium all missing %q", want)
		}
	}
	for _, wantBar := range []string{"changes", "files", "log", "search", "specs"} {
		if !hasBar[wantBar] {
			t.Errorf("lilium bar missing %q", wantBar)
		}
	}
	for _, notBar := range []string{"todos", "ci", "docs", "configs"} {
		if hasBar[notBar] {
			t.Errorf("%q should be on-demand, not in top bar", notBar)
		}
	}

	// Inside Other/api: specs (wrong path) and ci (no .github/workflows) must NOT appear at all.
	all2, bar2 := Resolve(otherRepo, true, nil, specs, config.RepoConfig{}, nil, nil)
	for _, v := range all2 {
		if v.ID == "specs" || v.ID == "ci" {
			t.Errorf("other repo should not include %q", v.ID)
		}
	}
	if len(bar2) != 4 {
		t.Errorf("other repo bar len = %d, want 4", len(bar2))
	}

	// Non-git folder drops git-only views (changes, log).
	all3, bar3 := Resolve(otherRepo, false, nil, specs, config.RepoConfig{}, nil, nil)
	for _, v := range all3 {
		if v.ID == "changes" || v.ID == "log" {
			t.Errorf("non-git folder should not include %q", v.ID)
		}
	}
	if len(bar3) != 2 || bar3[0].ID != "files" || bar3[1].ID != "search" {
		t.Errorf("non-git bar = %+v", bar3)
	}
}

func TestFilterEntriesGlobs(t *testing.T) {
	entries := []filetree.Entry{
		{Path: "README.md"},
		{Path: "docs/plan.md"},
		{Path: "docs/archive/old.md"},
		{Path: "internal/tui/model.go"},
		{Path: "internal/tui/model_test.go"},
		{Path: ".github/workflows/ci.yml"},
	}

	v := FromSpec(config.ViewSpec{
		ID:      "plans",
		Include: []string{"**/*.md"},
		Exclude: []string{"docs/archive/**"},
	})
	got := FilterEntries(v, entries)
	if len(got) != 2 || got[0].Path != "README.md" || got[1].Path != "docs/plan.md" {
		t.Errorf("FilterEntries = %+v", got)
	}
}
