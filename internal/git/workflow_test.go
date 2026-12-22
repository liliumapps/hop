package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// clonePair makes a bare origin with one commit on main and a clone of it.
func clonePair(t *testing.T) (root, origin, a string, g func(dir string, args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root = t.TempDir()
	g = func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin, a = filepath.Join(root, "origin.git"), filepath.Join(root, "a")
	g(root, "init", "-q", "--bare", "-b", "main", origin)
	g(root, "clone", "-q", origin, a)
	g(a, "config", "user.email", "t@t")
	g(a, "config", "user.name", "t")
	write(t, a, "f.txt", "1\n2\n3\n")
	g(a, "add", ".")
	g(a, "commit", "-q", "-m", "base")
	g(a, "push", "-q", "-u", "origin", "HEAD:main")
	return root, origin, a, g
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBranchOps(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	ctx := context.Background()

	g(a, "switch", "-q", "-c", "topic")
	write(t, a, "t.txt", "topic\n")
	g(a, "add", ".")
	g(a, "commit", "-q", "-m", "topic work")
	if err := SwitchPrevious(ctx, a); err != nil || GetStatus(ctx, a).Branch != "main" {
		t.Fatalf("switch previous: %v", err)
	}
	if err := DeleteBranch(ctx, a, "topic", false); err == nil {
		t.Fatal("safe delete should refuse an unmerged branch")
	}
	if err := Merge(ctx, a, "topic"); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if err := DeleteBranch(ctx, a, "topic", false); err != nil {
		t.Fatalf("delete merged: %v", err)
	}
	if err := RenameBranch(ctx, a, "trunk"); err != nil || GetStatus(ctx, a).Branch != "trunk" {
		t.Fatalf("rename: %v", err)
	}
	g(a, "branch", "-m", "main")

	// Carry uncommitted changes across a switch.
	g(a, "branch", "other")
	write(t, a, "f.txt", "1\n2\nchanged\n")
	write(t, a, "new.txt", "untracked\n")
	if err := CheckoutCarrying(ctx, a, Branch{Name: "other", Local: "other"}); err != nil {
		t.Fatalf("carry: %v", err)
	}
	st := GetStatus(ctx, a)
	if _, mod, untracked, _ := st.Counts(); st.Branch != "other" || mod != 1 || untracked != 1 || st.Stashes != 0 {
		t.Fatalf("after carry = %+v", st)
	}
}

func TestStaleBranches(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	ctx := context.Background()
	g(a, "branch", "merged")
	g(a, "switch", "-q", "-c", "gone")
	g(a, "commit", "-q", "--allow-empty", "-m", "gone work")
	g(a, "push", "-q", "-u", "origin", "gone")
	g(a, "push", "-q", "origin", "--delete", "gone")
	g(a, "fetch", "-q", "--prune")
	g(a, "switch", "-q", "-c", "live", "main")
	g(a, "commit", "-q", "--allow-empty", "-m", "live work")

	got := StaleBranches(ctx, a, "live")
	if strings.Join(got, ",") != "gone,merged" {
		t.Fatalf("stale = %v", got)
	}
}

func TestCommitOps(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	ctx := context.Background()
	write(t, a, "f.txt", "1\n2\nthree\n")
	g(a, "commit", "-q", "-am", "edit three")
	head := g(a, "rev-parse", "--short", "HEAD")

	if msg := CommitMessage(ctx, a, head); msg != "edit three" {
		t.Fatalf("message = %q", msg)
	}
	if err := NewBranchAt(ctx, a, "from-base", "HEAD~1"); err != nil {
		t.Fatalf("branch at: %v", err)
	}
	g(a, "cherry-pick", head)
	if err := Revert(ctx, a, "HEAD"); err != nil {
		t.Fatalf("revert: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(a, "f.txt")); string(got) != "1\n2\n3\n" {
		t.Fatalf("after revert f.txt = %q", got)
	}
	if err := ResetTo(ctx, a, "HEAD~2", true); err != nil {
		t.Fatalf("reset: %v", err)
	}
	// Soft reset over a change and its revert leaves nothing staged.
	if s, m, _, _ := GetStatus(ctx, a).Counts(); s != 0 || m != 0 {
		t.Fatalf("after soft reset staged=%d modified=%d", s, m)
	}

	// A conflicting revert is aborted and nothing changes.
	g(a, "switch", "-q", "main")
	write(t, a, "f.txt", "1\n2\nfour\n")
	g(a, "commit", "-q", "-am", "edit four")
	before := g(a, "rev-parse", "HEAD")
	if err := Revert(ctx, a, head); err == nil || !strings.Contains(err.Error(), "aborted") {
		t.Fatalf("conflicting revert err = %v", err)
	}
	if g(a, "rev-parse", "HEAD") != before || InProgress(ctx, a) != "" {
		t.Fatal("conflicting revert should leave the repo unchanged")
	}

	// A conflicting merge stays in progress until aborted.
	g(a, "switch", "-q", "-c", "side", "HEAD~1")
	write(t, a, "f.txt", "1\n2\nside\n")
	g(a, "commit", "-q", "-am", "side")
	g(a, "switch", "-q", "main")
	if err := Merge(ctx, a, "side"); err == nil {
		t.Fatal("conflicting merge should fail")
	}
	if op := InProgress(ctx, a); op != "merge" {
		t.Fatalf("in progress = %q", op)
	}
	if err := AbortOp(ctx, a, "merge"); err != nil || InProgress(ctx, a) != "" {
		t.Fatalf("abort: %v", err)
	}
	if err := RebaseOnto(ctx, a, "side"); err == nil || !strings.Contains(err.Error(), "aborted") || InProgress(ctx, a) != "" {
		t.Fatalf("conflicting rebase err = %v", err)
	}
}

func TestSync(t *testing.T) {
	t.Parallel()
	root, origin, a, g := clonePair(t)
	ctx := context.Background()
	b := filepath.Join(root, "b")
	g(root, "clone", "-q", origin, b)
	g(b, "config", "user.email", "t@t")
	g(b, "config", "user.name", "t")

	r, err := Sync(ctx, b)
	if err != nil || r.Pulled != 0 || r.Note != "" {
		t.Fatalf("in sync = %+v, %v", r, err)
	}
	write(t, a, "f.txt", "1\n2\nupdated\n")
	g(a, "commit", "-q", "-am", "upstream")
	g(a, "push", "-q")
	r, err = Sync(ctx, b)
	if err != nil || r.Pulled != 1 {
		t.Fatalf("behind = %+v, %v", r, err)
	}

	g(a, "commit", "-q", "--allow-empty", "-m", "more")
	g(a, "push", "-q")
	write(t, b, "f.txt", "dirty\n")
	r, err = Sync(ctx, b)
	if err != nil || r.Pulled != 0 || !strings.Contains(r.Note, "local changes") {
		t.Fatalf("dirty = %+v, %v", r, err)
	}
	g(b, "checkout", "-q", "--", "f.txt")
	g(b, "commit", "-q", "--allow-empty", "-m", "local")
	r, err = Sync(ctx, b)
	if err != nil || !strings.Contains(r.Note, "diverged") {
		t.Fatalf("diverged = %+v, %v", r, err)
	}
	if err := RebaseOnto(ctx, b, "origin/main"); err != nil {
		t.Fatalf("rebase onto: %v", err)
	}
	if err := ForcePush(ctx, b); err != nil {
		t.Fatalf("force push: %v", err)
	}
}

func TestFetchNew(t *testing.T) {
	t.Parallel()
	root, origin, a, g := clonePair(t)
	ctx := context.Background()
	b := filepath.Join(root, "b")
	g(root, "clone", "-q", origin, b)
	if n, err := FetchNew(ctx, b); err != nil || n != 0 {
		t.Fatalf("nothing new = %d, %v", n, err)
	}
	g(a, "commit", "-q", "--allow-empty", "-m", "one")
	g(a, "commit", "-q", "--allow-empty", "-m", "two")
	g(a, "push", "-q")
	if n, err := FetchNew(ctx, b); err != nil || n != 2 {
		t.Fatalf("two new = %d, %v", n, err)
	}
}

func TestPullCount(t *testing.T) {
	t.Parallel()
	root, origin, a, g := clonePair(t)
	ctx := context.Background()
	b := filepath.Join(root, "b")
	g(root, "clone", "-q", origin, b)
	g(b, "config", "user.email", "t@t")
	g(b, "config", "user.name", "t")

	if n, err := PullCount(ctx, b, Pull); err != nil || n != 0 {
		t.Fatalf("up to date = %d, %v", n, err)
	}
	g(a, "commit", "-q", "--allow-empty", "-m", "one")
	g(a, "commit", "-q", "--allow-empty", "-m", "two")
	g(a, "push", "-q")
	if n, err := PullCount(ctx, b, Pull); err != nil || n != 2 {
		t.Fatalf("fast-forward = %d, %v", n, err)
	}

	// Rebase pull counts only the new upstream commits, not replayed local commits.
	write(t, a, "up.txt", "upstream\n")
	g(a, "add", "up.txt")
	g(a, "commit", "-q", "-m", "up")
	g(a, "push", "-q")
	write(t, b, "local.txt", "local\n")
	g(b, "add", "local.txt")
	g(b, "commit", "-q", "-m", "local")
	if n, err := PullCount(ctx, b, PullRebase); err != nil || n != 1 {
		t.Fatalf("rebase = %d, %v", n, err)
	}
}

func TestGrepRepos(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	root := filepath.Dir(a)
	b := filepath.Join(root, "b")
	g(root, "init", "-q", "-b", "main", b)
	write(t, a, "x.go", "needle in a\n")
	write(t, b, "y.go", "needle in b\n")
	write(t, b, ".gitignore", "skip.txt\n")
	write(t, b, "skip.txt", "needle ignored\n")
	g(a, "add", ".")
	g(b, "add", ".")
	ms, err := GrepRepos(context.Background(), root, []string{a, b}, GrepOptions{Query: "needle"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range ms {
		got = append(got, m.Path)
	}
	if strings.Join(got, ",") != "a/x.go,b/y.go" {
		t.Fatalf("matches = %v", got)
	}
}

func TestGrepReposPartial(t *testing.T) {
	t.Parallel()
	_, _, a, g := clonePair(t)
	root := filepath.Dir(a)
	missing := filepath.Join(root, "missing")
	write(t, a, "x.go", "needle in a\n")
	g(a, "add", ".")
	ms, errs := GrepReposPartial(context.Background(), root, []string{a, missing}, GrepOptions{Query: "needle"})
	if len(ms) != 1 || ms[0].Path != "a/x.go" {
		t.Fatalf("matches = %+v, want a/x.go", ms)
	}
	if len(errs) != 1 || errs[0].Repo != missing || errs[0].Err == nil {
		t.Fatalf("errs = %+v, want 1 error for %s", errs, missing)
	}
}

func TestDiscardUnstagedUnbornBranch(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	cmd := exec.Command("git", "-C", dir, "init", "-q", "-b", "main")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	untracked := filepath.Join(dir, "junk.txt")
	if err := os.WriteFile(untracked, []byte("tmp\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := DiscardUnstaged(context.Background(), dir, true); err != nil {
		t.Fatalf("DiscardUnstaged on unborn branch with untracked file failed: %v", err)
	}
	if _, err := os.Stat(untracked); !os.IsNotExist(err) {
		t.Fatalf("untracked file should have been removed")
	}
}
