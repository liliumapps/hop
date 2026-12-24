package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRestoreFileFromCommit(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	ctx := context.Background()
	first := g(a, "rev-parse", "--short", "HEAD")
	write(t, a, "f.txt", "new\n")
	g(a, "commit", "-qam", "change")
	g(a, "rm", "-q", "f.txt")
	g(a, "commit", "-qm", "drop")
	drop := g(a, "rev-parse", "--short", "HEAD")

	rev, deleted, err := VersionAt(ctx, a, drop, "f.txt")
	if err != nil || !deleted {
		t.Fatalf("a commit that deletes it: %q %v %v", rev, deleted, err)
	}
	if err := RestoreFile(ctx, a, rev, "f.txt"); err != nil || read(t, a, "f.txt") != "new\n" {
		t.Fatalf("restored the version before: %v", err)
	}
	rev, deleted, err = VersionAt(ctx, a, first, "f.txt")
	if err != nil || deleted || rev != first {
		t.Fatalf("%q %v %v", rev, deleted, err)
	}
	if err := RestoreFile(ctx, a, rev, "f.txt"); err != nil || read(t, a, "f.txt") != "1\n2\n3\n" {
		t.Fatalf("restored: %v", err)
	}
	if _, _, err := VersionAt(ctx, a, first, "none.txt"); err == nil {
		t.Error("a file that never was")
	}
}

func TestCherryPick(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	ctx := context.Background()
	g(a, "switch", "-qc", "topic")
	write(t, a, "t.txt", "topic\n")
	g(a, "add", ".")
	g(a, "commit", "-qm", "add t")
	write(t, a, "f.txt", "1\ntopic\n3\n")
	g(a, "commit", "-qam", "change f")
	g(a, "switch", "-q", "main")

	cs, err := CommitsOnlyIn(ctx, a, "topic", 50)
	if err != nil || len(cs) != 2 || cs[0].Subject != "change f" {
		t.Fatalf("commits = %+v %v", cs, err)
	}
	if err := CherryPick(ctx, a, cs[1].Hash); err != nil || read(t, a, "t.txt") != "topic\n" {
		t.Fatalf("pick: %v", err)
	}
	if left, _ := CommitsOnlyIn(ctx, a, "topic", 50); len(left) != 1 {
		t.Errorf("picked commits are not offered again: %+v", left)
	}
	if err := CherryPick(ctx, a, cs[1].Hash); err == nil || !strings.Contains(err.Error(), "already here") {
		t.Errorf("twice: %v", err)
	}

	write(t, a, "f.txt", "1\nmain\n3\n")
	g(a, "commit", "-qam", "main f")
	if err := CherryPick(ctx, a, cs[0].Hash); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Errorf("conflict: %v", err)
	}
	if InProgress(ctx, a) != "" || GetStatus(ctx, a).Dirty() {
		t.Error("a conflict leaves nothing behind")
	}

	// To another branch: stays there when it works, comes back when not.
	mainF := g(a, "rev-parse", "--short", "HEAD")
	if err := CherryPickTo(ctx, a, mainF, Branch{Name: "topic", Local: "topic"}); err == nil || GetStatus(ctx, a).Branch != "main" {
		t.Errorf("should be back on main: %v, on %s", err, GetStatus(ctx, a).Branch)
	}
	write(t, a, "m.txt", "m\n")
	g(a, "add", ".")
	g(a, "commit", "-qm", "add m")
	if err := CherryPickTo(ctx, a, "HEAD", Branch{Name: "topic", Local: "topic"}); err != nil || GetStatus(ctx, a).Branch != "topic" || read(t, a, "m.txt") != "m\n" {
		t.Errorf("copied to topic: %v", err)
	}
}

func TestFixupAndFold(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	ctx := context.Background()
	write(t, a, "one.txt", "one\n")
	g(a, "add", ".")
	g(a, "commit", "-qm", "one")
	one := g(a, "rev-parse", "--short", "HEAD")
	write(t, a, "two.txt", "two\n")
	g(a, "add", ".")
	g(a, "commit", "-qm", "two")

	write(t, a, "one.txt", "one, fixed\n")
	g(a, "add", ".")
	write(t, a, "two.txt", "not staged\n")
	if err := Fixup(ctx, a, one); err != nil || g(a, "log", "-1", "--format=%s") != "fixup! one" {
		t.Fatalf("fixup: %v", err)
	}
	if err := FoldFixups(ctx, a, one); err != nil {
		t.Fatal(err)
	}
	if got := g(a, "log", "--format=%s"); got != "two\none\nbase" {
		t.Errorf("log = %q", got)
	}
	if g(a, "show", "HEAD~1:one.txt") != "one, fixed" || read(t, a, "two.txt") != "not staged\n" {
		t.Error("the fix is in the commit, and other edits stay")
	}

	// A fix that later commits conflict with: the fixup stays on top.
	base := g(a, "rev-parse", "--short", "HEAD~2")
	g(a, "restore", "two.txt")
	write(t, a, "f.txt", "x\n2\n3\n")
	g(a, "commit", "-qam", "later")
	write(t, a, "f.txt", "y\n2\n3\n")
	g(a, "add", ".")
	if err := Fixup(ctx, a, base); err != nil {
		t.Fatal(err)
	}
	if err := FoldFixups(ctx, a, base); err == nil || InProgress(ctx, a) != "" || g(a, "log", "-1", "--format=%s") != "fixup! base" {
		t.Errorf("conflict: %v", err)
	}
}

func conflicted(t *testing.T) (dir string, g func(string, ...string) string) {
	_, _, a, g := clonePair(t)
	write(t, a, "f.txt", "a\nb\nc\nd\ne\nf\ng\nh\n")
	write(t, a, "gone.txt", "x\n")
	g(a, "add", ".")
	g(a, "commit", "-qm", "start")
	g(a, "switch", "-qc", "topic")
	write(t, a, "f.txt", "a\nT1\nc\nd\ne\nf\nT2\nh\n")
	write(t, a, "gone.txt", "topic\n")
	g(a, "commit", "-qam", "topic")
	g(a, "switch", "-q", "main")
	write(t, a, "f.txt", "a\nM1\nc\nd\ne\nf\nM2\nh\n")
	g(a, "rm", "-q", "gone.txt")
	g(a, "commit", "-qam", "main")
	if err := Merge(context.Background(), a, "topic"); err == nil {
		t.Fatal("expected conflicts")
	}
	return a, g
}

func TestConflicts(t *testing.T) {
	t.Parallel()
	a, _ := conflicted(t)
	ctx := context.Background()
	cs := FileConflicts(a, "f.txt")
	if len(cs) != 2 || cs[0].Ours != "HEAD" || cs[0].Theirs != "topic" || cs[0].Start != 2 || cs[0].End != 6 {
		t.Fatalf("conflicts = %+v", cs)
	}
	res, err := Diff(ctx, a, File{Path: "f.txt", X: 'U', Y: 'U', Conflict: true}, false, DiffOptions{})
	if err != nil || strings.Contains(res.Raw, "@@@") || !strings.Contains(res.Raw, "\n+<<<<<<< HEAD") {
		t.Errorf("the diff has two sides: %v\n%s", err, res.Raw)
	}
	if err := TakeConflict(a, "f.txt", cs[0], Both); err != nil {
		t.Fatal(err)
	}
	if err := TakeConflict(a, "f.txt", cs[1], Ours); err == nil {
		t.Error("its lines moved, so it must be read again")
	}
	if err := TakeConflict(a, "f.txt", FileConflicts(a, "f.txt")[0], Theirs); err != nil {
		t.Fatal(err)
	}
	if got := read(t, a, "f.txt"); got != "a\nM1\nT1\nc\nd\ne\nf\nT2\nh\n" {
		t.Errorf("got %q", got)
	}

	if err := TakeFile(ctx, a, "f.txt", Ours); err != nil || read(t, a, "f.txt") != "a\nM1\nc\nd\ne\nf\nM2\nh\n" {
		t.Errorf("ours: %v", err)
	}
	if err := TakeFile(ctx, a, "gone.txt", Theirs); err != nil || read(t, a, "gone.txt") != "topic\n" {
		t.Errorf("theirs: %v", err)
	}
	if err := TakeFile(ctx, a, "gone.txt", Ours); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(a, "gone.txt")); err == nil {
		t.Error("our side deleted it")
	}
	if !GetStatus(ctx, a).Conflicted() {
		t.Error("staging marks it as resolved, not taking a side")
	}
	for _, f := range []string{"f.txt", "gone.txt"} {
		if err := Stage(ctx, a, f); err != nil {
			t.Fatal(err)
		}
	}
	if GetStatus(ctx, a).Conflicted() {
		t.Error("resolved")
	}
}

func TestConflictWithBaseAndCRLF(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "x", "a\r\n<<<<<<< HEAD\r\nours\r\n||||||| base\r\nold\r\n=======\r\ntheirs\r\n>>>>>>> b\r\nz")
	c := FileConflicts(dir, "x")
	if len(c) != 1 {
		t.Fatalf("%+v", c)
	}
	if err := TakeConflict(dir, "x", c[0], Both); err != nil || read(t, dir, "x") != "a\r\nours\r\ntheirs\r\nz" {
		t.Errorf("%v %q", err, read(t, dir, "x"))
	}
}

func TestIgnore(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	self, folders, kind := IgnorePatterns("a/b/x[1] .log")
	if self != `/a/b/x\[1] .log` || !slices.Equal(folders, []string{"/a/b/", "/a/"}) || kind != "*.log" {
		t.Errorf("%q %q %q", self, folders, kind)
	}
	if _, _, kind := IgnorePatterns(".env"); kind != "" {
		t.Errorf(".env has no type: %q", kind)
	}
	names := []string{"#odd !name", "star*[x]?.txt", "trailing ", `back\slash`}
	write(t, a, ".gitignore", "*.tmp") // no newline at the end
	var ps []string
	for _, n := range names {
		write(t, a, n, "")
		p, _, _ := IgnorePatterns(n)
		ps = append(ps, p)
	}
	write(t, a, "starx.txt", "")
	for range 2 { // the second time adds nothing
		if err := AddIgnore(a, ps); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(read(t, a, ".gitignore"), "\n"); n != 5 {
		t.Errorf("%d lines:\n%s", n, read(t, a, ".gitignore"))
	}
	if got := g(a, "status", "--porcelain", "-uall"); got != "?? .gitignore\n?? starx.txt" {
		t.Errorf("status:\n%s", got)
	}
}
