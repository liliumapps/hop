package git

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Everyday branch, commit, and sync operations behind hop's git actions.
// Operations that can stop on conflicts (rebase, revert) abort and report,
// so hop never leaves a repo half-done; merge keeps its conflicts for the
// editor, and AbortOp backs out of anything in progress.

// errConflicts is reported when an operation was undone because of conflicts.
func errConflicts(what string) error {
	return errors.New("conflicts: " + what + " aborted, nothing changed")
}

// gitPath resolves a path inside the repo's git dir (worktree-aware).
func gitPath(ctx context.Context, dir, name string) string {
	p, err := runIn(ctx, dir, "", "rev-parse", "--git-path", name)
	if err != nil || p == "" {
		return ""
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	return p
}

func exists(p string) bool {
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// InProgress names the operation the repo is in the middle of ("rebase",
// "merge", "cherry-pick", "revert"), or "" when there is none.
func InProgress(ctx context.Context, dir string) string {
	ctx, cancel := quick(ctx)
	defer cancel()
	switch {
	case exists(gitPath(ctx, dir, "rebase-merge")), exists(gitPath(ctx, dir, "rebase-apply")):
		return "rebase"
	case exists(gitPath(ctx, dir, "MERGE_HEAD")):
		return "merge"
	case exists(gitPath(ctx, dir, "CHERRY_PICK_HEAD")):
		return "cherry-pick"
	case exists(gitPath(ctx, dir, "REVERT_HEAD")):
		return "revert"
	}
	return ""
}

// AbortOp aborts the operation in progress (see InProgress).
func AbortOp(ctx context.Context, dir, op string) error {
	if op == "" {
		return errors.New("nothing in progress")
	}
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", op, "--abort")
	return err
}

// ContinueOp continues the operation in progress once conflicts are staged.
func ContinueOp(ctx context.Context, dir, op string) error {
	if op == "" {
		return errors.New("nothing in progress")
	}
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", op, "--continue")
	return err
}

// ---- branches ----

// SwitchPrevious switches back to the branch checked out before this one.
func SwitchPrevious(ctx context.Context, dir string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "switch", "-q", "-")
	return err
}

// CheckoutCarrying switches to b taking uncommitted changes along: it stashes
// them (untracked files included), switches, and reapplies them. When they
// do not apply cleanly the stash is kept and the error says so.
func CheckoutCarrying(ctx context.Context, dir string, b Branch) error {
	sctx, cancel := quick(ctx)
	_, err := runIn(sctx, dir, "", "stash", "push", "-q", "-u", "-m", "hop: switching to "+b.Local)
	cancel()
	if err != nil {
		return fmt.Errorf("stash: %w", err)
	}
	if err := Checkout(ctx, dir, b); err != nil {
		pctx, cancel := quick(ctx)
		defer cancel()
		if _, perr := runIn(pctx, dir, "", "stash", "pop", "-q"); perr != nil {
			return fmt.Errorf("%w (your changes are in stash@{0})", err)
		}
		return err
	}
	pctx, cancel := quick(ctx)
	defer cancel()
	if _, err := runIn(pctx, dir, "", "stash", "pop", "-q"); err != nil {
		return errors.New("switched, but your changes conflict here; they are kept in stash@{0}")
	}
	return nil
}

// DeleteBranch deletes a local branch; force deletes it even when unmerged.
func DeleteBranch(ctx context.Context, dir, name string, force bool) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	flag := "-d"
	if force {
		flag = "-D"
	}
	_, err := runIn(ctx, dir, "", "branch", flag, name)
	return err
}

// RenameBranch renames the current branch.
func RenameBranch(ctx context.Context, dir, name string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "branch", "-m", name)
	return err
}

// Merge merges ref into the current branch. Conflicts are left in the working
// tree to resolve (then commit, or AbortOp "merge").
func Merge(ctx context.Context, dir, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := runIn(ctx, dir, "", "merge", "--no-edit", "-q", ref)
	if err != nil && InProgress(context.Background(), dir) == "merge" {
		return errors.New("merge has conflicts: resolve and commit, or abort the merge")
	}
	return err
}

// RebaseOnto rebases the current branch onto ref, aborting on conflicts.
func RebaseOnto(ctx context.Context, dir, ref string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := runIn(ctx, dir, "", "rebase", "-q", ref)
	if err != nil && rebasing(context.Background(), dir) {
		_, _ = runIn(context.Background(), dir, "", "rebase", "--abort")
		return errConflicts("rebase")
	}
	return err
}

// ForcePush pushes the current branch with --force-with-lease, so it only
// overwrites the remote when nobody else pushed since the last fetch.
func ForcePush(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := runIn(ctx, dir, "", "push", "-q", "--force-with-lease")
	return err
}

// BaseRef finds the branch this one grew from: origin's default branch, else
// a main/mainline/master branch. "" when there is none.
func BaseRef(ctx context.Context, dir string) string {
	if ref, err := runIn(ctx, dir, "", "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); err == nil && ref != "" {
		return ref
	}
	for _, b := range []string{"origin/main", "origin/mainline", "origin/master", "main", "mainline", "master"} {
		if _, err := runIn(ctx, dir, "", "rev-parse", "--verify", "-q", b); err == nil {
			return b
		}
	}
	return ""
}

// StaleBranches lists local branches that are safe to clean up: merged into
// the base branch, or whose upstream was deleted on the remote. The current
// branch and the base's own local branch are never listed.
func StaleBranches(ctx context.Context, dir, current string) []string {
	ctx, cancel := quick(ctx)
	defer cancel()
	base := BaseRef(ctx, dir)
	keep := map[string]bool{current: true, "main": true, "mainline": true, "master": true}
	if base != "" {
		keep[base[strings.Index(base, "/")+1:]] = true
	}
	stale := map[string]bool{}
	var order []string
	add := func(b string) {
		if b != "" && !keep[b] && !stale[b] {
			stale[b] = true
			order = append(order, b)
		}
	}
	if out, err := runIn(ctx, dir, "", "for-each-ref", "--format=%(refname:short)%00%(upstream:track)", "refs/heads"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if name, track, ok := strings.Cut(line, "\x00"); ok && track == "[gone]" {
				add(name)
			}
		}
	}
	if base != "" {
		if out, err := runIn(ctx, dir, "", "for-each-ref", "--merged", base, "--format=%(refname:short)", "refs/heads"); err == nil {
			for _, name := range strings.Split(out, "\n") {
				add(strings.TrimSpace(name))
			}
		}
	}
	return order
}

// ---- commits ----

// NewBranchAt creates a branch at commit and switches to it.
func NewBranchAt(ctx context.Context, dir, name, commit string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "switch", "-q", "-c", name, commit)
	return err
}

// Revert commits the inverse of commit, aborting on conflicts.
func Revert(ctx context.Context, dir, commit string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "revert", "--no-edit", commit)
	if err != nil && InProgress(context.Background(), dir) == "revert" {
		_, _ = runIn(context.Background(), dir, "", "revert", "--abort")
		return errConflicts("revert")
	}
	return err
}

// ResetTo moves the current branch to commit. soft keeps the undone commits'
// changes staged; otherwise they stay in the working tree unstaged. Nothing
// in the working tree is ever discarded.
func ResetTo(ctx context.Context, dir, commit string, soft bool) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	mode := "--mixed"
	if soft {
		mode = "--soft"
	}
	_, err := runIn(ctx, dir, "", "reset", "-q", mode, commit)
	return err
}

// CommitMessage returns a commit's full message.
func CommitMessage(ctx context.Context, dir, commit string) string {
	out, _ := runIn(ctx, dir, "", "log", "-1", "--format=%B", commit)
	return strings.TrimSpace(out)
}

// ---- sync ----

// SyncResult is what Sync did to a repo.
type SyncResult struct {
	New    int    // commits that arrived on the upstream
	Pulled int    // commits fast-forwarded
	Note   string // why it was left alone, when it was
}

// Sync fetches the repo, then fast-forwards the current branch when it is
// clean and only behind. Dirty, diverged, detached, or untracked branches
// are fetched but left alone, with a note saying why.
func Sync(ctx context.Context, dir string) (SyncResult, error) {
	n, err := FetchNew(ctx, dir)
	if err != nil {
		return SyncResult{}, err
	}
	r := SyncResult{New: n}
	st := GetStatus(ctx, dir)
	switch {
	case st.Err != nil:
		return r, st.Err
	case st.Detached:
		r.Note = "detached HEAD"
	case st.Upstream == "":
		r.Note = "no upstream"
	case st.Behind == 0:
	case st.Ahead > 0:
		r.Note = fmt.Sprintf("diverged ↑%d ↓%d", st.Ahead, st.Behind)
	case st.Dirty():
		r.Note = fmt.Sprintf("↓%d behind, has local changes", st.Behind)
	default:
		if err := Pull(ctx, dir); err != nil {
			return r, err
		}
		r.Pulled = st.Behind
	}
	return r, nil
}

// FetchNew fetches the repo and counts the commits that arrived on the
// current branch's upstream. 0 when it has no upstream or nothing changed.
func FetchNew(ctx context.Context, dir string) (int, error) {
	upstream := func() string {
		out, _ := runIn(ctx, dir, "", "rev-parse", "-q", "--verify", "@{upstream}")
		return out
	}
	before := upstream()
	if err := Fetch(ctx, dir); err != nil {
		return 0, err
	}
	after := upstream()
	if before == "" || after == "" || before == after {
		return 0, nil
	}
	out, err := runIn(ctx, dir, "", "rev-list", "--count", before+".."+after)
	if err != nil {
		return 0, nil
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n, nil
}

// PullCount runs pullFn (Pull or PullRebase) and returns how many new upstream
// commits arrived on HEAD. Returns 0 when HEAD did not move or cannot be counted.
func PullCount(ctx context.Context, dir string, pullFn func(context.Context, string) error) (int, error) {
	head := func() string {
		out, _ := runIn(ctx, dir, "", "rev-parse", "-q", "--verify", "HEAD")
		return out
	}
	before := head()
	if err := pullFn(ctx, dir); err != nil {
		return 0, err
	}
	after := head()
	if before == "" || after == "" || before == after {
		return 0, nil
	}
	out, err := runIn(ctx, dir, "", "rev-list", "--count", "--cherry-pick", "--right-only", before+"..."+after)
	if err != nil {
		return 0, nil
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n, nil
}
