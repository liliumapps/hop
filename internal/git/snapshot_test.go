package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func snapRepo(t *testing.T) (dir string, snaps Snapshots, put func(name, body string), get func(name string) string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) {
		if _, err := runIn(t.Context(), dir, "", append([]string{"-c", "user.name=t", "-c", "user.email=t@t"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return "<gone>"
		}
		return string(b)
	}
	git("init", "-q", "-b", "main")
	write("a.txt", "1\n2\n3\n4\n5\n6\n")
	write(".gitignore", "ignored\n")
	git("add", ".")
	git("commit", "-q", "-m", "init")
	return dir, SnapshotsFor(t.TempDir(), dir), write, read
}

func TestSnapshotDiffAndRestore(t *testing.T) {
	t.Parallel()
	dir, s, write, read := snapRepo(t)
	ctx := t.Context()
	write("a.txt", "1\ntwo\n3\n4\n5\n6\n")
	write("new.bin", "x\x00y")
	write("ignored", "secret")
	before, err := s.Take(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st := GetStatus(ctx, dir); len(st.Files) != 2 || st.Files[0].X != '.' {
		t.Fatalf("a snapshot must not touch the index: %+v", st.Files)
	}
	if err := DiscardUnstaged(ctx, dir, true); err != nil {
		t.Fatal(err)
	}
	after, err := s.Take(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := s.Changed(ctx, before, after); n != 2 {
		t.Errorf("changed = %d", n)
	}
	if p, _ := s.Diff(ctx, before, after); !strings.Contains(p, "-two") || strings.Contains(p, "secret") {
		t.Errorf("diff = %s", p)
	}
	// Changed since: refuse, and leave the newer edit alone.
	write("a.txt", "1\nnewer\n3\n4\n5\n6\n")
	if err := s.Restore(ctx, before, after); err == nil || read("a.txt") != "1\nnewer\n3\n4\n5\n6\n" || read("new.bin") != "<gone>" {
		t.Errorf("restore over newer edits: err %v, a.txt %q", err, read("a.txt"))
	}
	write("a.txt", "1\n2\n3\n4\n5\n6\n")
	if err := s.Restore(ctx, before, after); err != nil {
		t.Fatal(err)
	}
	if read("a.txt") != "1\ntwo\n3\n4\n5\n6\n" || read("new.bin") != "x\x00y" {
		t.Errorf("restored a.txt %q new.bin %q", read("a.txt"), read("new.bin"))
	}
	// Objects stay out of the repository.
	if _, err := runIn(ctx, dir, "", "cat-file", "-e", before); err == nil {
		t.Error("the snapshot leaked into the repository")
	}
}

func TestLinesPatch(t *testing.T) {
	t.Parallel()
	dir, _, write, read := snapRepo(t)
	ctx := t.Context()
	const now = "1\nTWO\nEXTRA\n3\n4\nFIVE\n6" // no newline at the end
	write("a.txt", now)
	diff := func(staged bool) string {
		d, err := Diff(ctx, dir, File{Path: "a.txt", X: '.', Y: 'M'}, staged, DiffOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return d.Raw
	}
	index := func() string { out, _ := run(ctx, dir, []string{"show", ":a.txt"}); return string(out) }
	// Lines: 0 " 1", 1 "-2", 2 "+TWO", 3 "+EXTRA", 4 " 3", 5 " 4", 6 "-5", 7 "-6", 8 "+FIVE", 9 "+6"
	p, err := LinesPatch(diff(false), map[int]map[int]bool{0: {3: true}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyHunk(ctx, dir, p, true, false); err != nil {
		t.Fatalf("%v\n%s", err, p)
	}
	if index() != "1\n2\nEXTRA\n3\n4\n5\n6\n" {
		t.Errorf("stage one line: %q", index())
	}
	// Unstage it again.
	p, err = LinesPatch(diff(true), map[int]map[int]bool{0: {2: true}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyHunk(ctx, dir, p, true, true); err != nil {
		t.Fatalf("%v\n%s", err, p)
	}
	if index() != "1\n2\n3\n4\n5\n6\n" || read("a.txt") != now {
		t.Errorf("unstage: index %q, file %q", index(), read("a.txt"))
	}
	// Discard only the TWO change from the work tree.
	p, err = LinesPatch(diff(false), map[int]map[int]bool{0: {1: true, 2: true}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := ApplyHunk(ctx, dir, p, false, true); err != nil {
		t.Fatalf("%v\n%s", err, p)
	}
	if read("a.txt") != "1\n2\nEXTRA\n3\n4\nFIVE\n6" {
		t.Errorf("discard: %q", read("a.txt"))
	}
	if _, err := LinesPatch(diff(false), map[int]map[int]bool{0: {0: true}}, false); err == nil {
		t.Error("only context lines selected: nothing to stage")
	}
}

func TestReadStatsAndStash(t *testing.T) {
	t.Parallel()
	dir, _, write, _ := snapRepo(t)
	ctx := t.Context()
	write("a.txt", "1\ntwo\n3\n4\n5\n6\n7\n")
	write("new.txt", "a\nb")
	st := ReadStats(ctx, dir, GetStatus(ctx, dir).Files)
	if st.Unstaged["a.txt"] != (LineStat{2, 1}) || st.Unstaged["new.txt"] != (LineStat{2, 0}) {
		t.Errorf("stats = %+v", st)
	}
	if _, err := runIn(ctx, dir, "", "-c", "user.name=t", "-c", "user.email=t@t", "stash"); err != nil {
		t.Fatal(err)
	}
	if got := GetStatus(ctx, dir); got.Stashes != 1 || got.LastCommit.IsZero() {
		t.Errorf("stashes %d, last commit %v", got.Stashes, got.LastCommit)
	}
}
