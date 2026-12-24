package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Conflict is one conflict in a file: the lines from "<<<<<<<" to ">>>>>>>",
// counted from 1, and what git calls each side.
type Conflict struct {
	Start, End   int
	Ours, Theirs string
}

// Side is what to keep of a conflict.
type Side uint8

const (
	Ours   Side = iota // the branch you are on
	Theirs             // what is being merged in
	Both               // ours, then theirs
)

// FileConflicts finds the conflicts left in a file (none when it is gone).
func FileConflicts(dir, path string) []Conflict {
	b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(path)))
	if err != nil {
		return nil
	}
	return conflictsIn(strings.SplitAfter(string(b), "\n"))
}

func marker(line, mark string) (label string, ok bool) {
	line = strings.TrimRight(line, "\r\n")
	if line == mark {
		return "", true
	}
	return strings.CutPrefix(line, mark+" ")
}

func conflictsIn(lines []string) []Conflict {
	var out []Conflict
	var c Conflict
	split := false
	for i, l := range lines {
		if label, ok := marker(l, "<<<<<<<"); ok {
			c, split = Conflict{Start: i + 1, Ours: label}, false
			continue
		}
		if c.Start == 0 {
			continue
		}
		if _, ok := marker(l, "======="); ok {
			split = true
		} else if label, ok := marker(l, ">>>>>>>"); ok && split {
			c.End, c.Theirs = i+1, label
			out = append(out, c)
			c = Conflict{}
		}
	}
	return out
}

// TakeConflict keeps one side of the conflict c and removes its markers.
func TakeConflict(dir, path string, c Conflict, side Side) error {
	abs := filepath.Join(dir, filepath.FromSlash(path))
	b, err := os.ReadFile(abs)
	if err != nil {
		return err
	}
	lines := strings.SplitAfter(string(b), "\n")
	found := false
	for _, x := range conflictsIn(lines) {
		found = found || x == c
	}
	if !found {
		return errors.New("the file changed since, look at the conflict again")
	}
	const ours, base, theirs = 0, 1, 2
	part := ours
	var keep []string
	for _, l := range lines[c.Start : c.End-1] {
		if _, ok := marker(l, "|||||||"); ok && part == ours {
			part = base
			continue
		}
		if _, ok := marker(l, "======="); ok && part != theirs {
			part = theirs
			continue
		}
		if part == ours && side != Theirs || part == theirs && side != Ours {
			keep = append(keep, l)
		}
	}
	text := strings.Join(lines[:c.Start-1], "") + strings.Join(keep, "") + strings.Join(lines[c.End:], "")
	return os.WriteFile(abs, []byte(text), 0o644) // keeps the file's own mode
}

// TakeFile puts one side's whole version of a conflicted file in the work
// tree, or removes the file when that side deleted it. The file still counts
// as conflicted until it is staged.
func TakeFile(ctx context.Context, dir, path string, side Side) error {
	ctx, cancel := quick(ctx)
	defer cancel()
	stage, flag := "2", "--ours"
	if side == Theirs {
		stage, flag = "3", "--theirs"
	}
	out, err := runIn(ctx, dir, "", "ls-files", "-u", "-z", "--", path)
	if err != nil {
		return err
	}
	if out == "" {
		return errors.New("no conflict in " + path)
	}
	for _, e := range strings.Split(out, "\x00") {
		meta, _, _ := strings.Cut(e, "\t") // mode, hash, stage
		if f := strings.Fields(meta); len(f) == 3 && f[2] == stage {
			_, err := runIn(ctx, dir, "", "checkout", "-q", flag, "--", path)
			return err
		}
	}
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(path))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
