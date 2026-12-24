package git

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Work on one commit from the log: bring back a file, copy the commit to
// another branch, or add to it.

// VersionAt is the commit whose version of path to restore for commit: itself,
// or its parent when commit deleted the file.
func VersionAt(ctx context.Context, dir, commit, path string) (rev string, deleted bool, err error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	for _, r := range []string{commit, commit + "^"} {
		if _, err := runIn(ctx, dir, "", "cat-file", "-e", r+":./"+path); err == nil {
			return r, r != commit, nil
		}
	}
	return "", false, errors.New(path + " is not in " + commit)
}

// RestoreFile puts the version of path from rev in the work tree. The index
// stays as it is.
func RestoreFile(ctx context.Context, dir, rev, path string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "restore", "--source="+rev, "--worktree", "--", path)
	return err
}

// CherryPick copies commit onto the current branch, aborting on conflicts.
func CherryPick(ctx context.Context, dir, commit string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "cherry-pick", commit)
	if err == nil || InProgress(context.Background(), dir) != "cherry-pick" {
		return err
	}
	left, _ := runIn(context.Background(), dir, "", "ls-files", "-u")
	_, _ = runIn(context.Background(), dir, "", "cherry-pick", "--abort")
	if left == "" {
		return errors.New("its changes are already here")
	}
	return errConflicts("cherry-pick")
}

// CherryPickTo switches to b and copies commit there. When that fails it goes
// back to where it was.
func CherryPickTo(ctx context.Context, dir, commit string, b Branch) error {
	full, err := runIn(ctx, dir, "", "rev-parse", commit)
	if err != nil {
		return err
	}
	back := []string{"switch", "-q", "--detach", "HEAD"}
	if name, err := runIn(ctx, dir, "", "symbolic-ref", "-q", "--short", "HEAD"); err == nil {
		back = []string{"switch", "-q", name}
	} else if at, err := runIn(ctx, dir, "", "rev-parse", "HEAD"); err == nil {
		back[3] = at
	}
	if err := Checkout(ctx, dir, b); err != nil {
		return err
	}
	if err := CherryPick(ctx, dir, full); err != nil {
		if _, berr := runIn(context.Background(), dir, "", back...); berr != nil {
			return errors.New(err.Error() + ", and you are still on " + b.Local)
		}
		return err
	}
	return nil
}

// CommitsOnlyIn lists up to n commits of ref whose changes HEAD lacks, newest
// first, without merges.
func CommitsOnlyIn(ctx context.Context, dir, ref string, n int) ([]Commit, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	out, err := run(ctx, dir, []string{"log", "-n", strconv.Itoa(n), "--no-color", logFormat,
		"--no-merges", "--cherry-pick", "--right-only", "HEAD..." + ref, "--"})
	if err != nil {
		return nil, err
	}
	return parseLog(out), nil
}

// Fixup commits the staged files as a correction to commit, for FoldFixups.
func Fixup(ctx context.Context, dir, commit string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "commit", "-q", "--fixup="+commit)
	return err
}

// FoldFixups rewrites the branch from commit on so that fixup commits become
// part of the commits they correct. On conflicts nothing is rewritten.
func FoldFixups(ctx context.Context, dir, commit string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	from, since := commit+"^", commit+"^..HEAD"
	if _, err := runIn(ctx, dir, "", "rev-parse", "-q", "--verify", from); err != nil {
		from, since = "--root", "HEAD"
	}
	merges, err := runIn(ctx, dir, "", "rev-list", "--merges", "--max-count=1", since)
	if err != nil {
		return err
	}
	if merges != "" {
		return errors.New("there is a merge after " + commit + ", so it was not rewritten; the fixup commit is on top")
	}
	_, err = runIn(ctx, dir, "", "rebase", "-q", "-i", "--autosquash", "--autostash", from)
	if err != nil && rebasing(context.Background(), dir) {
		_, _ = runIn(context.Background(), dir, "", "rebase", "--abort")
		return errors.New("it conflicts with later commits, so nothing was rewritten; the fixup commit is on top")
	}
	return err
}

const logFormat = "--format=%h%x00%s%x00%cr%x00%an"

func parseLog(out []byte) []Commit {
	var cs []Commit
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(l, "\x00")
		if len(f) == 4 {
			cs = append(cs, Commit{Hash: f[0], Subject: f[1], When: f[2], Author: f[3]})
		}
	}
	return cs
}
