// Package git reads repository state by running the user's git.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// MaxDiff caps diff output kept in memory.
const MaxDiff = 2 << 20

// File is one changed path.
type File struct {
	Path     string
	Orig     string // rename/copy source
	X, Y     byte   // index and work tree status ('.' unchanged)
	Untrack  bool
	Conflict bool
}

// Status is a repo's branch and change summary.
type Status struct {
	Branch   string
	Upstream string
	Ahead    int
	Behind   int
	Detached bool
	Stashes  int
	Files    []File
	Err      error

	LastCommit time.Time // zero without commits
	Touched    time.Time // last commit, or the last edit to a changed file
}

// Counts summarises Files.
func (s Status) Counts() (staged, modified, untracked, conflicts int) {
	for _, f := range s.Files {
		switch {
		case f.Conflict:
			conflicts++
		case f.Untrack:
			untracked++
		default:
			if f.X != '.' {
				staged++
			}
			if f.Y != '.' {
				modified++
			}
		}
	}
	return
}

// Dirty reports any change, conflict, or untracked file.
func (s Status) Dirty() bool { return len(s.Files) > 0 }

// Conflicted reports whether any file still has merge conflicts.
func (s Status) Conflicted() bool { _, _, _, c := s.Counts(); return c > 0 }

func command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks", "-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

// run executes git in dir and returns stdout; okCodes are exit codes that
// count as success besides 0.
func run(ctx context.Context, dir string, args []string, okCodes ...int) ([]byte, error) {
	var out, errb bytes.Buffer
	cmd := command(ctx, dir, args...)
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		for _, c := range okCodes {
			if ee.ExitCode() == c {
				return out.Bytes(), nil
			}
		}
		msg := strings.TrimSpace(errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return out.Bytes(), errors.New(firstLine(msg))
	}
	return out.Bytes(), err
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// touchedMax is how many changed files are checked for the last edit.
const touchedMax = 200

// GetStatus reads branch, changes, stash count, and the last commit time.
func GetStatus(ctx context.Context, dir string) Status {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	b, err := run(ctx, dir, []string{"status", "--porcelain=v2", "--branch", "--show-stash", "-z", "--untracked-files=all"})
	if err != nil {
		return Status{Err: err}
	}
	st := ParseStatus(b)
	if out, err := run(ctx, dir, []string{"log", "-1", "--format=%ct"}); err == nil {
		sec, _ := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if sec > 0 {
			st.LastCommit = time.Unix(sec, 0)
		}
	}
	st.Touched = st.LastCommit
	for _, f := range st.Files[:min(len(st.Files), touchedMax)] {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		fi, err := os.Lstat(p)
		if err != nil {
			fi, err = os.Stat(filepath.Dir(p)) // deleted: when its folder changed
		}
		if err == nil && fi.ModTime().After(st.Touched) {
			st.Touched = fi.ModTime()
		}
	}
	return st
}

// ParseStatus parses `git status --porcelain=v2 --branch -z`.
func ParseStatus(b []byte) Status {
	var st Status
	oid := ""
	toks := strings.Split(string(b), "\x00")
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case strings.HasPrefix(t, "# branch.head "):
			st.Branch = strings.TrimPrefix(t, "# branch.head ")
			if st.Branch == "(detached)" {
				st.Detached = true
			}
		case strings.HasPrefix(t, "# branch.oid "):
			oid = strings.TrimPrefix(t, "# branch.oid ")
		case strings.HasPrefix(t, "# branch.upstream "):
			st.Upstream = strings.TrimPrefix(t, "# branch.upstream ")
		case strings.HasPrefix(t, "# branch.ab "):
			var a, bh int
			fmt.Sscanf(strings.TrimPrefix(t, "# branch.ab "), "+%d -%d", &a, &bh)
			st.Ahead, st.Behind = a, bh
		case strings.HasPrefix(t, "# stash "):
			st.Stashes, _ = strconv.Atoi(strings.TrimPrefix(t, "# stash "))
		case strings.HasPrefix(t, "1 "):
			f := strings.SplitN(t, " ", 9)
			if len(f) == 9 {
				st.Files = append(st.Files, File{Path: f[8], X: f[1][0], Y: f[1][1]})
			}
		case strings.HasPrefix(t, "2 "):
			f := strings.SplitN(t, " ", 10)
			if len(f) == 10 {
				file := File{Path: f[9], X: f[1][0], Y: f[1][1]}
				if i+1 < len(toks) {
					i++
					file.Orig = toks[i]
				}
				st.Files = append(st.Files, file)
			}
		case strings.HasPrefix(t, "u "):
			f := strings.SplitN(t, " ", 11)
			if len(f) == 11 {
				st.Files = append(st.Files, File{Path: f[10], X: f[1][0], Y: f[1][1], Conflict: true})
			}
		case strings.HasPrefix(t, "? "):
			st.Files = append(st.Files, File{Path: t[2:], X: '?', Y: '?', Untrack: true})
		}
	}
	if st.Detached {
		st.Branch = oid
		if len(oid) > 7 {
			st.Branch = oid[:7]
		}
	}
	return st
}

// DiffOptions control how a diff is rendered.
type DiffOptions struct {
	// Filter is a shell command that reads a plain diff on stdin and prints a
	// rendered one (e.g. "delta --paging=never --width={width}"). Empty uses
	// git's own colours.
	Filter  string
	Width   int // pane width, substituted for {width}
	Context int // lines of context; 0 means git's default (3)
}

// DiffResult is a rendered diff and where its first change is.
type DiffResult struct {
	Raw  string // plain unified diff
	Text string // rendered by the filter (or git's colours when it failed); "" without a filter
	Line int    // first changed line in the new file (1 when unknown)
	Warn string // filter failure; Text then holds git's own rendering
}

// Diff renders one file's diff: the index against HEAD when staged, otherwise
// the work tree against the index (or /dev/null when untracked).
func Diff(ctx context.Context, dir string, f File, staged bool, opt DiffOptions) (DiffResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	args := []string{"diff", "--no-ext-diff"}
	if opt.Context > 0 {
		args = append(args, "-U"+strconv.Itoa(opt.Context))
	}
	var paths []string
	var ok []int
	switch {
	case f.Untrack:
		args = append(args, "--no-index")
		paths = []string{os.DevNull, f.Path}
		ok = []int{1}
	case staged:
		args = append(args, "--cached", "-M")
		if f.Orig != "" {
			paths = append(paths, f.Orig)
		}
		paths = append(paths, f.Path)
	default:
		paths = []string{f.Path}
	}
	plainArgs := append(append(append([]string{}, args...), "--no-color", "--"), paths...)
	raw, err := run(ctx, dir, plainArgs, ok...)
	if err != nil {
		return DiffResult{}, err
	}
	res := DiffResult{Raw: capText(raw), Line: firstChange(raw)}
	if opt.Filter == "" {
		return res, nil
	}
	if len(raw) > 0 {
		out, ferr := filter(ctx, dir, opt.Filter, opt.Width, raw)
		if ferr == nil {
			res.Text = capText(out)
			return res, nil
		}
		res.Warn = "diff filter failed: " + ferr.Error()
	}
	colour := append(append([]string{"-c", "color.ui=always"}, append(append([]string{}, args...), "--color=always", "--")...), paths...)
	out, err := run(ctx, dir, colour, ok...)
	res.Text = capText(out)
	return res, err
}

func filter(ctx context.Context, dir, cmdline string, width int, in []byte) ([]byte, error) {
	if width < 20 {
		width = 80
	}
	cmdline = strings.ReplaceAll(cmdline, "{width}", strconv.Itoa(width))
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdline)
	cmd.Dir = dir
	cmd.Stdin = bytes.NewReader(in)
	cmd.Env = append(os.Environ(), "COLUMNS="+strconv.Itoa(width), "PAGER=cat", "DELTA_PAGER=cat")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return nil, errors.New(firstLine(msg))
		}
		return nil, err
	}
	return out.Bytes(), nil
}

func capText(b []byte) string {
	if len(b) > MaxDiff {
		b = append(b[:MaxDiff:MaxDiff], []byte("\n… diff truncated …\n")...)
	}
	return string(b)
}

// firstChange returns the new-file line number of the first added or removed
// line in a plain unified diff.
func firstChange(raw []byte) int {
	line := 0
	inHunk := false
	for _, l := range strings.Split(string(raw), "\n") {
		switch {
		case strings.HasPrefix(l, "@@"):
			var a, b, c int
			if _, err := fmt.Sscanf(l, "@@ -%d,%d +%d", &a, &b, &c); err != nil {
				fmt.Sscanf(l, "@@ -%d +%d", &a, &c)
			}
			line, inHunk = c, true
		case !inHunk:
		case strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-"):
			return max(1, line)
		default:
			line++
		}
	}
	return 1
}

// Stage adds a path to the index.
func Stage(ctx context.Context, dir, path string) error {
	_, err := run(ctx, dir, []string{"add", "--", path})
	return err
}

// Unstage removes a path from the index, keeping the work tree.
func Unstage(ctx context.Context, dir string, f File) error {
	if _, err := run(ctx, dir, []string{"rev-parse", "--verify", "-q", "HEAD"}); err != nil {
		_, err = run(ctx, dir, []string{"rm", "--cached", "-q", "--", f.Path})
		return err
	}
	paths := []string{"restore", "--staged", "--", f.Path}
	if f.Orig != "" {
		paths = append(paths, f.Orig)
	}
	_, err := run(ctx, dir, paths)
	return err
}

// Fetch fetches the default remote(s) without prompting.
func Fetch(ctx context.Context, dir string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, err := run(ctx, dir, []string{"fetch", "--quiet", "--all", "--prune"})
	return err
}

// StatusAll reads the status of dirs with at most workers git processes at a
// time, calling fn (serially) as each finishes.
func StatusAll(ctx context.Context, dirs []string, workers int, fn func(dir string, st Status)) {
	if workers < 1 {
		workers = 1
	}
	sem := make(chan struct{}, workers)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, d := range dirs {
		wg.Add(1)
		go func(d string) {
			defer wg.Done()
			sem <- struct{}{}
			st := GetStatus(ctx, d)
			<-sem
			mu.Lock()
			fn(d, st)
			mu.Unlock()
		}(d)
	}
	wg.Wait()
}

// Commit is one log entry.
type Commit struct {
	Hash    string
	Subject string
	When    string // relative, e.g. "2 hours ago"
	Author  string
}

// Log returns the last n commits of HEAD, optionally limited to a path.
func Log(ctx context.Context, dir string, n int, path string) ([]Commit, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := []string{"log", "-n", strconv.Itoa(n), "--format=%h%x00%s%x00%cr%x00%an", "--no-color"}
	if path != "" {
		args = append(args, "--", path)
	}
	out, err := run(ctx, dir, args)
	if err != nil {
		if strings.Contains(err.Error(), "does not have any commits") {
			return nil, nil
		}
		return nil, err
	}
	var cs []Commit
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(l, "\x00")
		if len(f) == 4 {
			cs = append(cs, Commit{Hash: f[0], Subject: f[1], When: f[2], Author: f[3]})
		}
	}
	return cs, nil
}

// StageAll stages every change in the repo, including untracked files.
func StageAll(ctx context.Context, dir string) error {
	_, err := run(ctx, dir, []string{"add", "-A"})
	return err
}

// UnstageAll empties the index back to HEAD, keeping the work tree.
func UnstageAll(ctx context.Context, dir string) error {
	if _, err := run(ctx, dir, []string{"rev-parse", "--verify", "-q", "HEAD"}); err != nil {
		_, err = run(ctx, dir, []string{"rm", "-r", "--cached", "-q", "."})
		return err
	}
	_, err := run(ctx, dir, []string{"reset", "-q"})
	return err
}
