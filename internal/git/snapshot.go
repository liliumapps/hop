package git

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Snapshots record a whole work tree (tracked and untracked files, not
// ignored ones) as a git tree. They power "since your last look" and undoing
// a discard. Objects go to hop's own store, never to the user's repository,
// and the user's index is only copied.

// MaxSnapshotFiles caps changed files for automatic snapshots, so a stray
// build folder is not copied over and over.
const MaxSnapshotFiles = 2000

// Snapshots keeps the objects for one repository in Store.
type Snapshots struct {
	Repo  string
	Store string // folder for this repository's snapshot objects
}

// SnapshotsFor returns the store of repo below base.
func SnapshotsFor(base, repo string) Snapshots {
	sum := sha256.Sum256([]byte(repo))
	return Snapshots{Repo: repo, Store: filepath.Join(base, hex.EncodeToString(sum[:8]))}
}

func (s Snapshots) git(ctx context.Context, index, stdin string, args ...string) (string, error) {
	common, err := runIn(ctx, s.Repo, "", "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return "", err
	}
	cmd := command(ctx, s.Repo, args...)
	alt := common
	if have := os.Getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES"); have != "" {
		alt += string(os.PathListSeparator) + have
	}
	cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+s.Store, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+alt)
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return "", errors.New(lastLine(msg))
		}
		return "", err
	}
	return out.String(), nil
}

// Take records the work tree and returns its tree id.
func (s Snapshots) Take(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := os.MkdirAll(s.Store, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "hop-index-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	index := filepath.Join(tmp, "index")
	from, err := runIn(ctx, s.Repo, "", "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	if err := copyFile(from, index); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	top, err := runIn(ctx, s.Repo, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	at := s
	at.Repo = top // add -A from the top, whatever folder repo names
	if _, err := at.git(ctx, index, "", "add", "-A"); err != nil {
		return "", err
	}
	tree, err := at.git(ctx, index, "", "write-tree")
	return strings.TrimSpace(tree), err
}

// Diff is the patch from one snapshot to another.
func (s Snapshots) Diff(ctx context.Context, from, to string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := s.git(ctx, "", "", "diff", "--no-ext-diff", "--no-color", "-M", from, to)
	return capText([]byte(out)), err
}

// Changed counts the files that differ between two snapshots.
func (s Snapshots) Changed(ctx context.Context, from, to string) (int, error) {
	if from == to {
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := s.git(ctx, "", "", "diff", "--no-ext-diff", "--name-only", "-z", from, to)
	return strings.Count(out, "\x00"), err
}

// Restore undoes the step from before to after in the work tree. It refuses,
// changing nothing, when those files have changed again since.
func (s Snapshots) Restore(ctx context.Context, before, after string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	patch, err := s.git(ctx, "", "", "diff", "--no-ext-diff", "--no-color", "--no-renames", "--binary", "--full-index", after, before)
	if err != nil {
		return err
	}
	if patch == "" {
		return errors.New("nothing to restore")
	}
	top, err := runIn(ctx, s.Repo, "", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	at := s
	at.Repo = top
	if _, err := at.git(ctx, "", patch, "apply", "--whitespace=nowarn", "-"); err != nil {
		return fmt.Errorf("those files changed since: %w", err)
	}
	return nil
}

// Clear deletes the store.
func (s Snapshots) Clear() error { return os.RemoveAll(s.Store) }

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// git trusts cached stat data only for files older than the index.
	return os.Chtimes(to, fi.ModTime(), fi.ModTime())
}

// Fingerprint identifies a file's current contents. Very large files are
// identified by size and time instead of being read.
func Fingerprint(dir, path string) string {
	abs := filepath.Join(dir, filepath.FromSlash(path))
	fi, err := os.Lstat(abs)
	switch {
	case err != nil:
		return "gone"
	case fi.Mode()&os.ModeSymlink != 0:
		to, _ := os.Readlink(abs)
		return "link:" + to
	case !fi.Mode().IsRegular():
		return "dir"
	case fi.Size() > 16<<20:
		return fmt.Sprintf("big:%d:%d", fi.Size(), fi.ModTime().UnixNano())
	}
	f, err := os.Open(abs)
	if err != nil {
		return "unreadable"
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "unreadable"
	}
	return hex.EncodeToString(sum.Sum(nil)[:16])
}

// ---- line counts ----

// LineStat is how many lines a file gained and lost.
type LineStat struct{ Added, Removed int }

// Stats are the line counts of a repository's changed files.
type Stats struct {
	Unstaged, Staged map[string]LineStat
}

const maxCounted = 400 // untracked files read to count their lines

// ReadStats counts added and removed lines per file; untracked files count as
// unstaged additions.
func ReadStats(ctx context.Context, dir string, files []File) Stats {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	st := Stats{Unstaged: map[string]LineStat{}, Staged: map[string]LineStat{}}
	staged, unstaged, counted := false, false, 0
	for _, f := range files {
		if f.Untrack {
			if counted < maxCounted {
				counted++
				if n, ok := countLines(filepath.Join(dir, filepath.FromSlash(f.Path))); ok {
					st.Unstaged[f.Path] = LineStat{Added: n}
				}
			}
			continue
		}
		staged = staged || f.X != '.'
		unstaged = unstaged || f.Y != '.'
	}
	if unstaged {
		if out, err := run(ctx, dir, []string{"diff", "--no-ext-diff", "--numstat", "-z"}); err == nil {
			parseNumstat(string(out), st.Unstaged)
		}
	}
	if staged {
		if out, err := run(ctx, dir, []string{"diff", "--no-ext-diff", "--cached", "-M", "--numstat", "-z"}); err == nil {
			parseNumstat(string(out), st.Staged)
		}
	}
	return st
}

// parseNumstat reads "3\t1\tpath\0", or "3\t1\t\0old\0new\0" for a rename.
func parseNumstat(out string, into map[string]LineStat) {
	toks := strings.Split(out, "\x00")
	for i := 0; i < len(toks); i++ {
		f := strings.SplitN(toks[i], "\t", 3)
		if len(f) != 3 {
			continue
		}
		path := f[2]
		if path == "" && i+2 < len(toks) {
			path = toks[i+2]
			i += 2
		}
		a, err1 := strconv.Atoi(f[0])
		r, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil { // "-" for binary files
			into[path] = LineStat{a, r}
		}
	}
}

func countLines(path string) (int, bool) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return 0, false
	}
	b, err := os.ReadFile(path)
	if err != nil || strings.IndexByte(string(b[:min(len(b), 8000)]), 0) >= 0 {
		return 0, false
	}
	n := strings.Count(string(b), "\n")
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n, true
}

// ---- partial hunks ----

// LinesPatch keeps only the chosen changed lines of a one-file diff (hunk
// index -> line indexes, not counting "\ No newline" markers). reverse builds
// the patch for git apply -R: lines left out then stay as they are now
// instead of as they were.
func LinesPatch(raw string, pick map[int]map[int]bool, reverse bool) (string, error) {
	lines := strings.SplitAfter(raw, "\n")
	var out strings.Builder
	i := 0
	for ; i < len(lines) && !strings.HasPrefix(lines[i], "@@"); i++ {
		out.WriteString(lines[i])
	}
	picked := 0
	for h := 0; i < len(lines); h++ {
		header := lines[i]
		i++
		var a, b int
		if _, err := fmt.Sscanf(header, "@@ -%d", &a); err != nil {
			return "", errors.New("unreadable hunk header")
		}
		if j := strings.IndexByte(header, '+'); j >= 0 {
			fmt.Sscanf(header[j:], "+%d", &b)
		}
		var body strings.Builder
		oldN, newN, n, idx, kept := 0, 0, 0, 0, true
		for ; i < len(lines) && !strings.HasPrefix(lines[i], "@@"); i++ {
			l := lines[i]
			if l == "" {
				continue
			}
			if l[0] == '\\' {
				if kept {
					body.WriteString(l)
				}
				continue
			}
			sel := pick[h][idx]
			idx++
			kept = true
			switch {
			case l[0] == '+' && sel:
				newN++
				n++
			case l[0] == '-' && sel:
				oldN++
				n++
			case l[0] == '+' && reverse, l[0] == '-' && !reverse:
				l = " " + l[1:]
				oldN++
				newN++
			case l[0] == '+' || l[0] == '-':
				kept = false
				continue
			default:
				oldN++
				newN++
			}
			body.WriteString(l)
		}
		if n == 0 {
			continue
		}
		picked += n
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n%s", a, oldN, b, newN, body.String())
	}
	if picked == 0 {
		return "", errors.New("no changed lines selected")
	}
	p := out.String()
	if !strings.HasSuffix(p, "\n") {
		p += "\n"
	}
	return p, nil
}
