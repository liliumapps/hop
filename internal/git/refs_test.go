package git

import (
	"context"
	"strings"
	"testing"
)

func TestCompareRefs(t *testing.T) {
	_, _, a, g := clonePair(t)
	ctx := context.Background()
	g(a, "tag", "v1")
	g(a, "tag", "-a", "v2", "-m", "annotated")
	g(a, "switch", "-q", "-c", "feature")
	write(t, a, "new.txt", "new\n")
	g(a, "add", ".")
	g(a, "commit", "-q", "-m", "add new")
	g(a, "switch", "-q", "main")
	write(t, a, "main.txt", "main\n")
	g(a, "add", ".")
	g(a, "commit", "-q", "-m", "on main")
	g(a, "tag", "feature") // the same name as a branch
	g(a, "remote", "set-head", "origin", "main")

	refs, err := Refs(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]RefKind{}
	for _, r := range refs {
		got[r.Name] = r.Kind
		if r.When.IsZero() {
			t.Errorf("%s has no time", r.Name)
		}
	}
	want := map[string]RefKind{"main": RefLocal, "heads/feature": RefLocal, "origin/main": RefRemote, "v1": RefTag, "v2": RefTag, "tags/feature": RefTag}
	for n, k := range want {
		if g, ok := got[n]; !ok || g != k {
			t.Errorf("%s: got %v %v, want %v in %v", n, g, ok, k, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("refs: %v", got)
	}

	cs, err := CompareLog(ctx, a, "heads/feature", "main", 10)
	if err != nil || len(cs) != 1 || cs[0].Subject != "add new" {
		t.Fatalf("log: %v %+v", err, cs)
	}
	split, _, err := CompareDiff(ctx, a, "heads/feature", "main", false)
	if err != nil || !strings.Contains(split, "new.txt") || strings.Contains(split, "main.txt") {
		t.Errorf("since the split: %v\n%s", err, split)
	}
	direct, _, err := CompareDiff(ctx, a, "heads/feature", "main", true)
	if err != nil || !strings.Contains(direct, "new.txt") || !strings.Contains(direct, "main.txt") {
		t.Errorf("direct: %v\n%s", err, direct)
	}
	if p, note, err := CompareDiff(ctx, a, "v2", "main", false); err != nil || p != "" || !strings.Contains(note, "already has everything in v2") {
		t.Errorf("nothing new: %q %q %v", p, note, err)
	}
	if _, note, _ := CompareDiff(ctx, a, "v2", "v1", true); !strings.Contains(note, "same files") {
		t.Errorf("same: %q", note)
	}

	g(a, "checkout", "-q", "--orphan", "island")
	g(a, "commit", "-q", "-m", "alone")
	if _, _, err := CompareDiff(ctx, a, "island", "main", false); err == nil || !strings.Contains(err.Error(), "share no history") {
		t.Errorf("no common history: %v", err)
	}
	if _, _, err := CompareDiff(ctx, a, "island", "main", true); err != nil {
		t.Errorf("direct without common history: %v", err)
	}
	for _, bad := range []string{"", "nope", "--all", "main:f.txt"} {
		if _, err := ResolveCommit(ctx, a, bad); err == nil {
			t.Errorf("%q resolved", bad)
		}
	}
	if _, err := ResolveCommit(ctx, a, "main~1"); err != nil {
		t.Error(err)
	}
}
