package git

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// Compare any two refs: branches, tags, commits, or whatever git can resolve.

// RefKind says what a Ref is.
type RefKind uint8

const (
	RefLocal RefKind = iota
	RefRemote
	RefTag
)

// Ref is a branch or a tag.
type Ref struct {
	Kind RefKind
	Name string // the shortest name that means only this ref
	When time.Time
}

// Refs lists local branches, remote branches, and tags, each newest first.
// Unlike AllBranches it keeps a remote branch that has a local one, since the
// two can differ.
func Refs(ctx context.Context, dir string) ([]Ref, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	out, err := runIn(ctx, dir, "", "for-each-ref", "--sort=-creatordate",
		"--format=%(refname)%00%(refname:short)%00%(symref)%00%(creatordate:unix)", "refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return nil, err
	}
	var kinds [3][]Ref
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\x00")
		if len(f) != 4 || strings.HasPrefix(f[0], "refs/remotes/") && f[2] != "" {
			continue // origin/HEAD is another name for a branch listed anyway
		}
		r := Ref{Name: f[1]}
		switch {
		case strings.HasPrefix(f[0], "refs/remotes/"):
			r.Kind = RefRemote
		case strings.HasPrefix(f[0], "refs/tags/"):
			r.Kind = RefTag
		}
		if sec, err := strconv.ParseInt(f[3], 10, 64); err == nil {
			r.When = time.Unix(sec, 0)
		}
		kinds[r.Kind] = append(kinds[r.Kind], r)
	}
	return append(append(kinds[RefLocal], kinds[RefRemote]...), kinds[RefTag]...), nil
}

// ResolveCommit is the full hash of the commit that ref names.
func ResolveCommit(ctx context.Context, dir, ref string) (string, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	if ref != "" && !strings.HasPrefix(ref, "-") {
		if h, err := runIn(ctx, dir, "", "rev-parse", "-q", "--verify", ref+"^{commit}"); err == nil && h != "" {
			return h, nil
		}
	}
	return "", errors.New(ref + " is not a branch, tag, or commit here")
}

func resolveBoth(ctx context.Context, dir, src, dst string) (from, to string, err error) {
	if from, err = ResolveCommit(ctx, dir, src); err != nil {
		return "", "", err
	}
	to, err = ResolveCommit(ctx, dir, dst)
	return from, to, err
}

// CompareLog lists up to n commits of src that dst lacks, newest first.
func CompareLog(ctx context.Context, dir, src, dst string, n int) ([]Commit, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	from, to, err := resolveBoth(ctx, dir, src, dst)
	if err != nil {
		return nil, err
	}
	out, err := run(ctx, dir, []string{"log", "-n", strconv.Itoa(n), "--no-color", logFormat, to + ".." + from, "--"})
	if err != nil {
		return nil, err
	}
	return parseLog(out), nil
}

// CompareDiff returns what src changed since it split from dst or, when
// direct, every difference between the two, as a plain patch. note explains
// an empty one.
func CompareDiff(ctx context.Context, dir, src, dst string, direct bool) (patch, note string, err error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	from, to, err := resolveBoth(ctx, dir, src, dst)
	if err != nil {
		return "", "", err
	}
	old := to
	if !direct {
		if old, err = runIn(ctx, dir, "", "merge-base", to, from); err != nil {
			if ctx.Err() != nil {
				return "", "", err
			}
			return "", "", errors.New(src + " and " + dst + " share no history; d shows every difference between them")
		}
	}
	b, err := run(ctx, dir, []string{"diff", "--no-color", "--no-ext-diff", "-M", old, from, "--"})
	switch {
	case err != nil:
		return "", "", err
	case len(b) > 0:
	case direct:
		note = src + " and " + dst + " have the same files"
	case old == from:
		note = dst + " already has everything in " + src + " · s to swap"
	default:
		note = src + " has changed no files since it split from " + dst
	}
	return capText(b), note, nil
}
