package tui

import (
	"slices"
	"strings"
	"testing"
)

// compareModel has main (init, big, on main; tag v1 at big) and feature,
// checked out, with two commits of its own.
func compareModel(t *testing.T) (m *model, repo string) {
	t.Helper()
	m, repo = reviewModel(t)
	gitIn(t, repo, "stash", "-q")
	gitIn(t, repo, "tag", "v1")
	gitIn(t, repo, "switch", "-q", "-c", "feature")
	for _, n := range []string{"one", "two"} {
		write(t, repo, n+".txt", n+"\n")
		gitIn(t, repo, "add", ".")
		gitIn(t, repo, "commit", "-q", "-m", "add "+n)
	}
	gitIn(t, repo, "switch", "-q", "main")
	write(t, repo, "main.txt", "main\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "on main")
	gitIn(t, repo, "switch", "-q", "feature")
	reload(m)
	return m, repo
}

func subjects(m *model) (out []string) {
	for _, r := range m.rows {
		if r.commit.Subject != "" {
			out = append(out, r.commit.Subject)
		}
	}
	return out
}

func diffFiles(m *model) (out []string) {
	for _, f := range m.dfiles {
		out = append(out, f.Path)
	}
	return out
}

func has(t *testing.T, m *model, wants ...string) {
	t.Helper()
	s := screenText(m)
	for _, w := range wants {
		if !strings.Contains(s, w) {
			t.Errorf("%q is not on screen:\n%s", w, s)
		}
	}
}

func TestCompareTwoRefs(t *testing.T) {
	m, repo := compareModel(t)
	runPalette(t, m, "compare two refs")
	if m.pal.shown[0].cat != "Current" || m.pal.shown[0].name != "feature" {
		t.Fatalf("source should start with the current branch: %+v", names(m.pal.shown))
	}
	has(t, m, "Compare: source", "v1", "Tag", "Commit")
	press(m, "enter")
	if m.pal.shown[0].cat != "Base" || m.pal.shown[0].name != "main" || slices.Contains(names(m.pal.shown), "feature") {
		t.Fatalf("destination: %+v", names(m.pal.shown))
	}
	press(m, "enter")
	if r, _ := m.currentRow(); m.mode != modeLog || r.cmp == nil {
		t.Fatalf("not on the comparison: %+v", r)
	}
	if got := subjects(m); !slices.Equal(got, []string{"add two", "add one"}) {
		t.Errorf("commits: %v", got)
	}
	if got := diffFiles(m); !slices.Equal(got, []string{"one.txt", "two.txt"}) {
		t.Errorf("files: %v", got)
	}
	has(t, m, "COMPARE  feature → main", "all changes", "since they split", "swap", "full log")

	press(m, "d")
	if got := diffFiles(m); !slices.Contains(got, "main.txt") {
		t.Errorf("direct files: %v", got)
	}
	press(m, "d", "s")
	if got := subjects(m); !slices.Equal(got, []string{"on main"}) {
		t.Errorf("swapped: %v", got)
	}
	has(t, m, "main → feature")

	// Actions that rewrite this branch are not offered on another's commits.
	press(m, "down", "o")
	if ns := strings.Join(names(m.pal.shown), "\n"); strings.Contains(ns, "Reset branch") || strings.Contains(ns, "Revert") || !strings.Contains(ns, "New branch from") {
		t.Errorf("commit menu: %s", ns)
	}
	press(m, "esc")

	// A moved ref shows on refresh, and the comparison outlives a tab switch.
	gitIn(t, repo, "branch", "-f", "main", "v1")
	press(m, "1", "3")
	has(t, m, "main → feature", "already has everything in main")
	if got := subjects(m); len(got) != 0 {
		t.Errorf("after main moved: %v", got)
	}
	press(m, "esc")
	if got := subjects(m); m.mode != modeLog || !slices.Contains(got, "init") {
		t.Errorf("full log: %v", got)
	}
}

func TestCompareTypedRefAndFromCommit(t *testing.T) {
	m, repo := compareModel(t)
	runPalette(t, m, "compare two refs")
	typeText(m, "nope")
	press(m, "enter")
	if !m.pal.open {
		t.Fatal("a bad ref should keep the picker open")
	}
	has(t, m, "nope is not a branch, tag, or commit here")
	for range "nope" {
		press(m, "backspace")
	}
	typeText(m, "HEAD~1")
	press(m, "enter")
	typeText(m, "v1")
	press(m, "enter")
	has(t, m, "HEAD~1 → v1")
	if got := subjects(m); !slices.Equal(got, []string{"add one"}) {
		t.Errorf("commits: %v", got)
	}
	runPalette(t, m, "show full branch history")
	if m.cmp[repo] != nil {
		t.Error("the comparison is still there")
	}

	openLog(t, m, "add one")
	press(m, "o")
	choose(t, m, "Compare")
	choose(t, m, "main")
	if c := m.cmp[repo]; c == nil || c.src != gitOut(t, repo, "rev-parse", "--short", "HEAD~1") || c.dst != "main" {
		t.Fatalf("from the commit: %+v", c)
	}
	drive(m, m.openCompareWithBase(repo))
	if r, _ := m.currentRow(); !r.base || r.cmp != nil || m.cmp[repo] != nil {
		t.Errorf("compare with base after a comparison: %+v", r)
	}
}
