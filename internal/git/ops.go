package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// runIn runs git with stdin and returns trimmed stdout.
func runIn(ctx context.Context, dir, stdin string, args ...string) (string, error) {
	var out, errb bytes.Buffer
	cmd := command(ctx, dir, args...)
	cmd.Env = append(cmd.Env, "GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true", "GIT_MERGE_AUTOEDIT=no")
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = strings.TrimSpace(out.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return out.String(), errors.New(lastLine(msg))
	}
	return strings.TrimSpace(out.String()), nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "hint:") {
			return l
		}
	}
	return s
}

func quick(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, 30*time.Second)
}

// ---- hunks ----

// HunkPatch returns a patch holding the file header of a plain diff and only
// its i-th hunk, for git apply.
func HunkPatch(raw string, i int) (string, error) {
	lines := strings.SplitAfter(raw, "\n")
	var header strings.Builder
	var hunks []string
	var cur *strings.Builder
	for _, l := range lines {
		if strings.HasPrefix(l, "@@") {
			hunks = append(hunks, "")
			cur = &strings.Builder{}
		}
		if cur == nil {
			header.WriteString(l)
			continue
		}
		cur.WriteString(l)
		hunks[len(hunks)-1] = cur.String()
	}
	if i < 0 || i >= len(hunks) {
		return "", errors.New("no hunk here")
	}
	p := header.String() + hunks[i]
	if !strings.HasSuffix(p, "\n") {
		p += "\n"
	}
	return p, nil
}

// ApplyHunk applies a one-hunk patch: to the index (stage), reversed to the
// index (unstage), or reversed to the work tree (discard).
func ApplyHunk(ctx context.Context, dir, patch string, cached, reverse bool) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	args := []string{"apply", "--whitespace=nowarn"}
	if cached {
		args = append(args, "--cached")
	}
	if reverse {
		args = append(args, "-R")
	}
	_, err := runIn(ctx, dir, patch, append(args, "-")...)
	return err
}

// Discard throws away the work-tree changes of a file (deletes it when untracked).
func Discard(ctx context.Context, dir string, f File) error {
	if f.Untrack {
		return os.Remove(filepath.Join(dir, f.Path))
	}
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "restore", "--worktree", "--", f.Path)
	return err
}

// ---- commits ----

// MakeCommit commits the index with message (amending HEAD when amend is set).
func MakeCommit(ctx context.Context, dir, message string, amend bool) (string, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	args := []string{"commit", "-q", "-m", message}
	if amend {
		args = append(args, "--amend")
	}
	if _, err := runIn(ctx, dir, "", args...); err != nil {
		return "", err
	}
	return runIn(ctx, dir, "", "rev-parse", "--short", "HEAD")
}

// UndoCommit moves HEAD back one commit and keeps its changes staged.
func UndoCommit(ctx context.Context, dir string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "reset", "--soft", "HEAD~1")
	return err
}

// LastMessage returns HEAD's full commit message.
func LastMessage(ctx context.Context, dir string) string {
	out, _ := runIn(ctx, dir, "", "log", "-1", "--format=%B")
	return out
}

// Unpushed returns the short hashes of commits on HEAD that its upstream lacks
// (all commits when there is no upstream, capped).
func Unpushed(ctx context.Context, dir string) map[string]bool {
	out, err := runIn(ctx, dir, "", "rev-list", "--abbrev-commit", "--max-count=200", "@{upstream}..HEAD")
	if err != nil {
		return nil
	}
	m := map[string]bool{}
	for _, h := range strings.Fields(out) {
		m[h] = true
	}
	return m
}

// CommitInfo is a commit's header for the diff pane.
type CommitInfo struct {
	Hash, Author, When, Date string
	Message                  []string
}

// Show returns a commit's header and its plain patch.
func Show(ctx context.Context, dir, hash string) (CommitInfo, string, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	head, err := runIn(ctx, dir, "", "show", "-s", "--format=%h%x00%an%x00%ar%x00%ad%x00%B", "--date=format:%Y-%m-%d %H:%M", hash)
	if err != nil {
		return CommitInfo{}, "", err
	}
	f := strings.SplitN(head, "\x00", 5)
	info := CommitInfo{}
	if len(f) == 5 {
		info = CommitInfo{Hash: f[0], Author: f[1], When: f[2], Date: f[3], Message: strings.Split(strings.TrimSpace(f[4]), "\n")}
	}
	patch, err := run(ctx, dir, []string{"show", "--format=", "--no-color", "--no-ext-diff", "-M", hash})
	return info, capText(patch), err
}

// ---- stashes ----

// Stash is a stash entry.
type Stash struct {
	Index   int
	Message string
	When    string
}

// Stashes lists the stashes, newest first.
func Stashes(ctx context.Context, dir string) []Stash {
	out, err := runIn(ctx, dir, "", "stash", "list", "--format=%gs%x00%cr")
	if err != nil || out == "" {
		return nil
	}
	var st []Stash
	for i, l := range strings.Split(out, "\n") {
		f := strings.SplitN(l, "\x00", 2)
		s := Stash{Index: i, Message: f[0]}
		if len(f) == 2 {
			s.When = f[1]
		}
		s.Message = strings.TrimPrefix(strings.TrimPrefix(s.Message, "On "), "WIP on ")
		if j := strings.Index(s.Message, ": "); j >= 0 {
			s.Message = s.Message[j+2:]
		}
		st = append(st, s)
	}
	return st
}

// StashPatch returns the plain patch of a stash.
func StashPatch(ctx context.Context, dir string, i int) (string, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	b, err := run(ctx, dir, []string{"stash", "show", "-p", "--no-color", "--no-ext-diff", "stash@{" + strconv.Itoa(i) + "}"})
	return capText(b), err
}

// StashPush stashes changes: everything (with untracked) or the staged ones only.
func StashPush(ctx context.Context, dir, message string, stagedOnly bool) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	args := []string{"stash", "push"}
	if stagedOnly {
		args = append(args, "--staged")
	} else {
		args = append(args, "--include-untracked")
	}
	if message != "" {
		args = append(args, "-m", message)
	}
	_, err := runIn(ctx, dir, "", args...)
	return err
}

// StashDo runs pop, apply, or drop on stash i.
func StashDo(ctx context.Context, dir, verb string, i int) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "stash", verb, "-q", "stash@{"+strconv.Itoa(i)+"}")
	return err
}

// ---- branches and remotes ----

// Branch is a local branch or a remote-tracking branch.
type Branch struct {
	Name    string    // short name: "feature" or "origin/feature"
	Remote  string    // remote name for remote-tracking branches, "" for local
	Local   string    // the local name a checkout uses ("feature" for "origin/feature")
	When    time.Time // last commit time
	Subject string    // last commit subject
}

// AllBranches lists local branches, then remote-tracking branches that have
// no local branch of the same name, each group most recently committed first.
func AllBranches(ctx context.Context, dir string) ([]Branch, error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	out, err := runIn(ctx, dir, "", "for-each-ref", "--sort=-committerdate",
		"--format=%(refname)%00%(committerdate:unix)%00%(subject)", "refs/heads", "refs/remotes")
	if err != nil {
		return nil, err
	}
	return parseBranches(out), nil
}

func parseBranches(out string) []Branch {
	var local, remote []Branch
	have := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.SplitN(line, "\x00", 3)
		if len(f) < 3 {
			continue
		}
		var b Branch
		if sec, err := strconv.ParseInt(f[1], 10, 64); err == nil {
			b.When = time.Unix(sec, 0)
		}
		b.Subject = f[2]
		switch ref := f[0]; {
		case strings.HasPrefix(ref, "refs/heads/"):
			b.Name = strings.TrimPrefix(ref, "refs/heads/")
			b.Local = b.Name
			have[b.Name] = true
			local = append(local, b)
		case strings.HasPrefix(ref, "refs/remotes/"):
			b.Name = strings.TrimPrefix(ref, "refs/remotes/")
			rem, name, ok := strings.Cut(b.Name, "/")
			if !ok || name == "HEAD" {
				continue
			}
			b.Remote, b.Local = rem, name
			remote = append(remote, b)
		}
	}
	out2 := local
	seen := map[string]bool{}
	for _, b := range remote {
		if have[b.Local] || seen[b.Local] {
			continue
		}
		seen[b.Local] = true
		out2 = append(out2, b)
	}
	return out2
}

// Checkout switches to b. For a remote-tracking branch it switches to the
// local branch of the same name, creating it to track the remote when absent.
func Checkout(ctx context.Context, dir string, b Branch) error {
	if b.Remote == "" {
		return Switch(ctx, dir, b.Name, false)
	}
	ctx, cancel := quick(ctx)
	defer cancel()
	if _, err := runIn(ctx, dir, "", "show-ref", "--verify", "--quiet", "refs/heads/"+b.Local); err == nil {
		_, err = runIn(ctx, dir, "", "switch", "-q", b.Local)
		return err
	}
	_, err := runIn(ctx, dir, "", "switch", "-q", "-c", b.Local, "--track", b.Name)
	return err
}

// Switch checks out a branch, creating it when create is set.
func Switch(ctx context.Context, dir, branch string, create bool) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	args := []string{"switch", "-q"}
	if create {
		args = append(args, "-c")
	}
	_, err := runIn(ctx, dir, "", append(args, branch)...)
	return err
}

// Pull fast-forwards the current branch.
func Pull(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := runIn(ctx, dir, "", "pull", "--ff-only", "-q")
	return err
}

// Push pushes the current branch, setting its upstream when it has none.
func Push(ctx context.Context, dir string, setUpstream bool) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	args := []string{"push", "-q"}
	if setUpstream {
		args = append(args, "-u", "origin", "HEAD")
	}
	_, err := runIn(ctx, dir, "", args...)
	return err
}

// BaseDiff returns what the branch changed since it left its base (the
// upstream's default branch, else main/master), as a plain patch.
func BaseDiff(ctx context.Context, dir string) (patch, baseRef string, err error) {
	ctx, cancel := quick(ctx)
	defer cancel()
	base := BaseRef(ctx, dir)
	if base == "" {
		return "", "", errors.New("no base branch found")
	}
	b, err := run(ctx, dir, []string{"diff", "--no-color", "--no-ext-diff", "-M", base + "...HEAD"})
	return capText(b), base, err
}

// Blame returns who last changed line n of path and in which commit. rev ""
// blames the work tree; "HEAD" blames the committed file (for removed lines).
func Blame(ctx context.Context, dir, path string, n int, rev string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	args := []string{"blame", "--porcelain", "-L", fmt.Sprintf("%d,%d", n, n)}
	if rev != "" {
		args = append(args, rev)
	}
	out, err := runIn(ctx, dir, "", append(args, "--", path)...)
	if err != nil {
		return "", err
	}
	var hash, author, summary string
	var when int64
	for i, l := range strings.Split(out, "\n") {
		switch {
		case i == 0:
			hash = strings.Fields(l)[0]
		case strings.HasPrefix(l, "author "):
			author = strings.TrimPrefix(l, "author ")
		case strings.HasPrefix(l, "author-time "):
			when, _ = strconv.ParseInt(strings.TrimPrefix(l, "author-time "), 10, 64)
		case strings.HasPrefix(l, "summary "):
			summary = strings.TrimPrefix(l, "summary ")
		}
	}
	if strings.Trim(hash, "0") == "" {
		return "not committed yet", nil
	}
	return fmt.Sprintf("%s · %s · %s %s", author, Ago(time.Unix(when, 0)), hash[:7], summary), nil
}

// Ago formats a time as "3 weeks ago".
func Ago(t time.Time) string {
	d := time.Since(t)
	unit := func(n int, s string) string {
		if n == 1 {
			return "1 " + s + " ago"
		}
		return fmt.Sprintf("%d %ss ago", n, s)
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return unit(int(d.Minutes()), "minute")
	case d < 24*time.Hour:
		return unit(int(d.Hours()), "hour")
	case d < 14*24*time.Hour:
		return unit(int(d.Hours()/24), "day")
	case d < 60*24*time.Hour:
		return unit(int(d.Hours()/24/7), "week")
	case d < 365*24*time.Hour:
		return unit(int(d.Hours()/24/30), "month")
	}
	return unit(int(d.Hours()/24/365), "year")
}

// LastFetch returns when the repo last fetched (zero when never).
func LastFetch(ctx context.Context, dir string) time.Time {
	gd, err := runIn(ctx, dir, "", "rev-parse", "--git-common-dir")
	if err != nil {
		return time.Time{}
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	if fi, err := os.Stat(filepath.Join(gd, "FETCH_HEAD")); err == nil {
		return fi.ModTime()
	}
	return time.Time{}
}

var scpLike = regexp.MustCompile(`^(?:[\w.-]+@)?([\w.-]+):(.+)$`)

// RemoteURL returns a browser URL for path at line on the origin remote
// (GitHub, GitLab, Bitbucket), or the repo page when path is "".
func RemoteURL(ctx context.Context, dir, path string, line int) (string, error) {
	raw, err := runIn(ctx, dir, "", "remote", "get-url", "origin")
	if err != nil {
		return "", errors.New("no origin remote")
	}
	host, repo := "", ""
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		host, repo = u.Hostname(), strings.TrimPrefix(u.Path, "/")
	} else if m := scpLike.FindStringSubmatch(raw); m != nil {
		host, repo = m[1], m[2]
	}
	repo = strings.TrimSuffix(repo, ".git")
	if host == "" || repo == "" {
		return "", fmt.Errorf("unrecognised remote %q", raw)
	}
	rev, _ := runIn(ctx, dir, "", "rev-parse", "HEAD")
	switch {
	case strings.Contains(host, "gitlab"):
		u := "https://" + host + "/" + repo
		if path != "" {
			u += "/-/blob/" + rev + "/" + path
			if line > 0 {
				u += fmt.Sprintf("#L%d", line)
			}
		}
		return u, nil
	case strings.Contains(host, "bitbucket"):
		u := "https://" + host + "/" + repo
		if path != "" {
			u += "/src/" + rev + "/" + path
			if line > 0 {
				u += fmt.Sprintf("#lines-%d", line)
			}
		}
		return u, nil
	}
	u := "https://" + host + "/" + repo
	if path != "" {
		u += "/blob/" + rev + "/" + path
		if line > 0 {
			u += fmt.Sprintf("#L%d", line)
		}
	}
	return u, nil
}

// OpenURL opens a URL in the browser.
func OpenURL(u string) error {
	for _, c := range []string{"open", "xdg-open"} {
		if _, err := exec.LookPath(c); err == nil {
			return exec.Command(c, u).Start()
		}
	}
	return errors.New("no browser opener found")
}

// PullRebase pulls and replays local commits on top. On a conflict it aborts
// the rebase so the repo is never left half-rebased, and says so.
func PullRebase(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := runIn(ctx, dir, "", "pull", "--rebase", "-q")
	if err == nil {
		return nil
	}
	if rebasing(ctx, dir) {
		_, _ = runIn(context.Background(), dir, "", "rebase", "--abort")
		return errors.New("conflicts: rebase aborted, nothing changed")
	}
	return err
}

// rebasing reports whether a rebase is in progress.
func rebasing(ctx context.Context, dir string) bool {
	for _, p := range []string{"rebase-merge", "rebase-apply"} {
		path, err := runIn(ctx, dir, "", "rev-parse", "--git-path", p)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// Editor returns the editor git uses for commit messages (core.editor,
// $GIT_EDITOR, $VISUAL, $EDITOR, then vi).
func Editor(ctx context.Context, dir string) string {
	if e, err := runIn(ctx, dir, "", "var", "GIT_EDITOR"); err == nil && strings.TrimSpace(e) != "" {
		return strings.TrimSpace(e)
	}
	return "vi"
}

// CleanMessage drops comment lines and surrounding blank lines from an
// edited commit message.
func CleanMessage(s string) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(l, "#") {
			keep = append(keep, strings.TrimRight(l, " \t"))
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

// Clone clones remote into parent/name and returns the new repo's path.
func Clone(ctx context.Context, parent, remote string) (string, error) {
	name := RepoName(remote)
	if name == "" {
		return "", fmt.Errorf("cannot tell the repo name from %q", remote)
	}
	dest := filepath.Join(parent, name)
	if _, err := os.Stat(dest); err == nil {
		return "", fmt.Errorf("%s already exists", dest)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "clone", "--quiet", "--", remote, dest)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(lastLine(msg))
	}
	return dest, nil
}

// RepoName is the folder a clone of remote goes into: "git@host:o/r.git" -> "r".
func RepoName(remote string) string {
	u := strings.TrimRight(strings.TrimSpace(remote), "/")
	u = strings.TrimSuffix(u, ".git")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	if u == "" || u == "." || u == ".." || strings.ContainsAny(u, `\ `) {
		return ""
	}
	return u
}

// DiscardUnstaged throws away every unstaged change to tracked files,
// keeping what is staged. With untracked set it also deletes untracked files
// and folders (ignored files are kept).
func DiscardUnstaged(ctx context.Context, dir string, untracked bool) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, restoreErr := runIn(ctx, dir, "", "restore", "--worktree", "--", ":/")
	if !untracked {
		return restoreErr
	}
	// On an unborn branch or repo with no tracked modifications, restore fails
	// even when untracked files can still be cleaned. Always attempt clean and
	// ignore a spurious restore error if no tracked modifications exist.
	if restoreErr != nil {
		if st := GetStatus(ctx, dir); st.Err == nil {
			if _, mo, _, _ := st.Counts(); mo == 0 {
				restoreErr = nil
			}
		}
	}
	_, cleanErr := runIn(ctx, dir, "", "clean", "-fdq", "--", ":/")
	switch {
	case restoreErr != nil && cleanErr != nil:
		return fmt.Errorf("restore: %w; clean: %w", restoreErr, cleanErr)
	case restoreErr != nil:
		return fmt.Errorf("deleted untracked files, but restore failed: %w", restoreErr)
	case cleanErr != nil:
		return fmt.Errorf("restored tracked files, but clean failed: %w", cleanErr)
	default:
		return nil
	}
}

// ---- worktrees ----

// UserName is who commits in dir are by, "" when not set.
func UserName(ctx context.Context, dir string) string {
	ctx, cancel := quick(ctx)
	defer cancel()
	out, _ := runIn(ctx, dir, "", "config", "user.name")
	return strings.TrimSpace(out)
}

// Worktree describes one git worktree attached to a repository.
type Worktree struct {
	Path     string
	Head     string
	Branch   string // short branch name, or "" if detached/bare
	Bare     bool
	Detached bool
	Main     bool // first entry from git worktree list
}

// Worktrees returns all worktrees belonging to dir's repository.
func Worktrees(ctx context.Context, dir string) []Worktree {
	ctx, cancel := quick(ctx)
	defer cancel()
	out, err := runIn(ctx, dir, "", "worktree", "list", "--porcelain")
	if err != nil || out == "" {
		return nil
	}
	var list []Worktree
	var cur *Worktree
	flush := func() {
		if cur != nil && cur.Path != "" {
			if r, err := filepath.EvalSymlinks(cur.Path); err == nil {
				cur.Path = r
			}
			cur.Main = len(list) == 0
			list = append(list, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &Worktree{Path: strings.TrimPrefix(line, "worktree ")}
		case cur == nil:
		case strings.HasPrefix(line, "HEAD "):
			h := strings.TrimPrefix(line, "HEAD ")
			if len(h) > 7 {
				h = h[:7]
			}
			cur.Head = h
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case line == "detached":
			cur.Detached = true
		}
	}
	flush()
	return list
}

// WorktreeAdd creates a linked worktree at dest on branch (creating the branch
// when it does not exist locally yet).
func WorktreeAdd(ctx context.Context, dir, dest, branch string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	// If branch already exists locally, check it out directly; else create -b.
	if _, err := runIn(ctx, dir, "", "show-ref", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
		_, err = runIn(ctx, dir, "", "worktree", "add", dest, branch)
		return err
	}
	_, err := runIn(ctx, dir, "", "worktree", "add", "-b", branch, dest)
	return err
}

// WorktreeRemove removes a linked worktree at dest.
func WorktreeRemove(ctx context.Context, dir, dest string) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	_, err := runIn(ctx, dir, "", "worktree", "remove", dest)
	return err
}

// HasWorktrees reports whether dir's repository has linked worktrees, or dir
// is one, without starting git.
func HasWorktrees(dir string) bool {
	p := filepath.Join(dir, ".git")
	fi, err := os.Lstat(p)
	if err != nil {
		return false
	}
	if !fi.IsDir() {
		b, _ := os.ReadFile(p)
		return strings.Contains(filepath.ToSlash(string(b)), "/worktrees/")
	}
	es, _ := os.ReadDir(filepath.Join(p, "worktrees"))
	return len(es) > 0
}

// Beyond counts the commits of dir's HEAD that ref does not have.
func Beyond(ctx context.Context, dir, ref string) int {
	ctx, cancel := quick(ctx)
	defer cancel()
	out, err := runIn(ctx, dir, "", "rev-list", "--count", ref+"..HEAD")
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(out))
	return n
}
