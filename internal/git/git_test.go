package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseStatus(t *testing.T) {
	t.Parallel()
	raw := strings.Join([]string{
		"# branch.oid 0123456789abcdef",
		"# branch.head main",
		"# branch.upstream origin/main",
		"# branch.ab +2 -1",
		"1 M. N... 100644 100644 100644 aaa bbb staged.go",
		"1 .M N... 100644 100644 100644 aaa bbb work tree.go",
		"2 R. N... 100644 100644 100644 aaa bbb R100 new.go",
		"old.go",
		"u UU N... 100644 100644 100644 100644 a b c conflict.go",
		"? new file.txt",
		"",
	}, "\x00")
	st := ParseStatus([]byte(raw))
	if st.Branch != "main" || st.Upstream != "origin/main" || st.Ahead != 2 || st.Behind != 1 {
		t.Fatalf("branch info = %+v", st)
	}
	if len(st.Files) != 5 {
		t.Fatalf("files = %d, want 5: %+v", len(st.Files), st.Files)
	}
	if f := st.Files[1]; f.Path != "work tree.go" || f.Y != 'M' {
		t.Errorf("path with space = %+v", f)
	}
	if f := st.Files[2]; f.Path != "new.go" || f.Orig != "old.go" {
		t.Errorf("rename = %+v", f)
	}
	s, m, u, c := st.Counts()
	if s != 2 || m != 1 || u != 1 || c != 1 {
		t.Errorf("counts = %d %d %d %d", s, m, u, c)
	}
}

func TestParseDetached(t *testing.T) {
	t.Parallel()
	st := ParseStatus([]byte("# branch.oid 0123456789abcdef\x00# branch.head (detached)\x00"))
	if !st.Detached || st.Branch != "0123456" {
		t.Errorf("detached = %+v", st)
	}
}

func TestFirstChange(t *testing.T) {
	t.Parallel()
	raw := "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -10,6 +12,7 @@ func\n ctx\n ctx\n-old\n+new\n"
	if got := firstChange([]byte(raw)); got != 14 {
		t.Errorf("first change = %d, want 14", got)
	}
	if got := firstChange([]byte("@@ -0,0 +1 @@\n+only\n")); got != 1 {
		t.Errorf("new file = %d", got)
	}
}

func TestRealRepo(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	g := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	g("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o644)
	g("add", "a.txt")
	g("commit", "-q", "-m", "init")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "b.txt"), []byte("new\n"), 0o644)

	ctx := context.Background()
	st := GetStatus(ctx, dir)
	if st.Err != nil || st.Branch != "main" {
		t.Fatalf("status = %+v", st)
	}
	_, m, u, _ := st.Counts()
	if m != 1 || u != 1 {
		t.Fatalf("modified %d untracked %d", m, u)
	}
	d, err := Diff(ctx, dir, File{Path: "a.txt", X: '.', Y: 'M'}, false, DiffOptions{})
	if err != nil || !strings.Contains(d.Raw, "+two") || d.Text != "" || d.Line != 1 {
		t.Fatalf("diff = %+v, %v", d, err)
	}
	d, err = Diff(ctx, dir, File{Path: "b.txt", Untrack: true}, false, DiffOptions{})
	if err != nil || !strings.Contains(d.Raw, "+new") {
		t.Fatalf("untracked diff = %+v, %v", d, err)
	}
	// A filter gets the plain diff on stdin and {width} filled in.
	d, err = Diff(ctx, dir, File{Path: "a.txt", X: '.', Y: 'M'}, false, DiffOptions{Filter: "echo w={width}; cat", Width: 77})
	if err != nil || !strings.HasPrefix(d.Text, "w=77\n") || !strings.Contains(d.Text, "+two") || strings.Contains(d.Text, "\x1b[") {
		t.Fatalf("filtered diff = %q, %v", d.Text, err)
	}
	// A failing filter falls back to git's colours and says why.
	d, err = Diff(ctx, dir, File{Path: "a.txt", X: '.', Y: 'M'}, false, DiffOptions{Filter: "echo boom >&2; exit 3"})
	if err != nil || d.Warn == "" || !strings.Contains(d.Warn, "boom") || !strings.Contains(d.Text, "two") {
		t.Fatalf("fallback = %+v, %v", d, err)
	}
	if err := Stage(ctx, dir, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if s, _, _, _ := GetStatus(ctx, dir).Counts(); s != 1 {
		t.Fatalf("staged = %d after stage", s)
	}
	if err := Unstage(ctx, dir, File{Path: "a.txt"}); err != nil {
		t.Fatal(err)
	}
	if s, _, _, _ := GetStatus(ctx, dir).Counts(); s != 0 {
		t.Fatalf("staged = %d after unstage", s)
	}
}

func TestPullRebase(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	g := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	origin, a, b := filepath.Join(root, "origin.git"), filepath.Join(root, "a"), filepath.Join(root, "b")
	g(root, "init", "-q", "--bare", "-b", "main", origin)
	g(root, "clone", "-q", origin, a)
	os.WriteFile(filepath.Join(a, "f.txt"), []byte("1\n2\n3\n"), 0o644)
	g(a, "add", ".")
	g(a, "commit", "-q", "-m", "base")
	g(a, "push", "-q", "origin", "HEAD:main")
	g(root, "clone", "-q", origin, b)
	for _, d := range []string{a, b} {
		g(d, "config", "user.email", "t@t")
		g(d, "config", "user.name", "t")
	}

	// Diverge without conflict: b changes line 1, a pushes line 3.
	os.WriteFile(filepath.Join(a, "f.txt"), []byte("1\n2\nthree\n"), 0o644)
	g(a, "commit", "-qam", "a: line 3")
	g(a, "push", "-q")
	os.WriteFile(filepath.Join(b, "f.txt"), []byte("one\n2\n3\n"), 0o644)
	g(b, "commit", "-qam", "b: line 1")
	ctx := context.Background()
	if err := Pull(ctx, b); err == nil {
		t.Fatal("fast-forward pull should refuse a diverged branch")
	}
	if err := PullRebase(ctx, b); err != nil {
		t.Fatalf("rebase pull: %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(b, "f.txt")); string(got) != "one\n2\nthree\n" {
		t.Errorf("after rebase f.txt = %q", got)
	}
	if log, _ := Log(ctx, b, 1, ""); log[0].Subject != "b: line 1" {
		t.Errorf("local commit should be on top, got %q", log[0].Subject)
	}

	// Conflict: both change line 2. The rebase is aborted and nothing changes.
	os.WriteFile(filepath.Join(a, "f.txt"), []byte("1\nA\nthree\n"), 0o644)
	g(a, "commit", "-qam", "a: line 2")
	g(a, "push", "-q")
	os.WriteFile(filepath.Join(b, "f.txt"), []byte("one\nB\nthree\n"), 0o644)
	g(b, "commit", "-qam", "b: line 2")
	err := PullRebase(ctx, b)
	if err == nil || !strings.Contains(err.Error(), "rebase aborted") {
		t.Fatalf("conflict err = %v", err)
	}
	if rebasing(ctx, b) {
		t.Error("rebase left in progress")
	}
	if got, _ := os.ReadFile(filepath.Join(b, "f.txt")); string(got) != "one\nB\nthree\n" {
		t.Errorf("work tree changed after abort: %q", got)
	}
}

func TestRepoName(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"git@github.com:liliumapps/hop.git":  "hop",
		"https://github.com/liliumapps/hop":  "hop",
		"https://github.com/liliumapps/hop/": "hop",
		"ssh://host/team/api-server.git":     "api-server",
		"/local/path/repo":                   "repo",
		"..":                                 "",
	} {
		if got := RepoName(in); got != want {
			t.Errorf("RepoName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDiscardUnstaged(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	w := func(name, body string) {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
	read := func(name string) string { b, _ := os.ReadFile(filepath.Join(dir, name)); return string(b) }
	g("init", "-q", "-b", "main")
	w("a.txt", "a\n")
	w("b.txt", "b\n")
	w(".gitignore", "*.log\n")
	g("add", ".")
	g("commit", "-qm", "init")

	w("a.txt", "staged\n")
	g("add", "a.txt")
	w("a.txt", "staged then edited\n") // unstaged on top of staged
	w("b.txt", "edited\n")             // unstaged only
	w("sub/new.txt", "new\n")          // untracked
	w("debug.log", "keep\n")           // ignored
	ctx := context.Background()

	if err := DiscardUnstaged(ctx, dir, false); err != nil {
		t.Fatal(err)
	}
	if read("a.txt") != "staged\n" || read("b.txt") != "b\n" {
		t.Errorf("tracked files: a=%q b=%q", read("a.txt"), read("b.txt"))
	}
	if read("sub/new.txt") != "new\n" {
		t.Error("untracked file should stay")
	}
	if s, _, _, _ := GetStatus(ctx, dir).Counts(); s != 1 {
		t.Errorf("staged change should stay, staged = %d", s)
	}

	if err := DiscardUnstaged(ctx, dir, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sub")); !os.IsNotExist(err) {
		t.Error("untracked folder should be deleted")
	}
	if read("debug.log") != "keep\n" {
		t.Error("ignored file must be kept")
	}
	if read("a.txt") != "staged\n" {
		t.Error("staged content must stay")
	}
}

func TestGrepBackendsGlobAndCase(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	g := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	w := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g("init", "-q", "-b", "main")
	w("root.go", "package main\n// UniqueToken in root\n")
	w("src/app.go", "package app\n// UniqueToken in nested\n")
	w("README.md", "# UniqueToken in docs\n")
	g("add", ".")
	g("commit", "-qm", "init")

	ctx := context.Background()
	backends := []struct {
		name string
		run  func(query string, caseSens bool, inc []string) ([]GrepMatch, error)
	}{
		{
			name: "grepGit",
			run: func(q string, cs bool, inc []string) ([]GrepMatch, error) {
				return grepGit(ctx, dir, q, false, cs, inc, 50)
			},
		},
		{
			name: "grepWalk",
			run: func(q string, cs bool, inc []string) ([]GrepMatch, error) {
				return grepWalk(ctx, dir, q, false, cs, inc, 50)
			},
		},
		{
			name: "Grep",
			run: func(q string, cs bool, inc []string) ([]GrepMatch, error) {
				return Grep(ctx, dir, true, GrepOptions{Query: q, CaseSensitive: cs, Include: inc, Limit: 50})
			},
		},
	}

	for _, b := range backends {
		t.Run(b.name, func(t *testing.T) {
			got, err := b.run("UniqueToken", false, []string{"*.go"})
			if err != nil {
				t.Fatalf("*.go error: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("*.go expected 2 matches (root.go & src/app.go), got %+v", got)
			}
			got, err = b.run("UniqueToken", false, []string{"!*.md"})
			if err != nil {
				t.Fatalf("!*.md error: %v", err)
			}
			if len(got) != 2 {
				t.Fatalf("!*.md expected 2 matches, got %+v", got)
			}
			got, err = b.run("uniquetoken", true, []string{"*.go"})
			if err != nil {
				t.Fatalf("case-sensitive error: %v", err)
			}
			if len(got) != 0 {
				t.Fatalf("case-sensitive lowercase expected 0 matches, got %+v", got)
			}
		})
	}
}

func TestAllBranchesAndRemoteCheckout(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	g := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	origin, a, b := filepath.Join(root, "origin.git"), filepath.Join(root, "a"), filepath.Join(root, "b")
	g(root, "init", "-q", "--bare", "-b", "main", origin)
	g(root, "clone", "-q", origin, a)
	os.WriteFile(filepath.Join(a, "f.txt"), []byte("1\n"), 0o644)
	g(a, "add", ".")
	g(a, "commit", "-q", "-m", "base")
	g(a, "push", "-q", "origin", "HEAD:main")
	g(a, "switch", "-q", "-c", "feature")
	g(a, "commit", "-q", "--allow-empty", "-m", "feature work")
	g(a, "push", "-q", "origin", "feature")
	g(root, "clone", "-q", origin, b)

	ctx := context.Background()
	bs, err := AllBranches(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var feature Branch
	for _, br := range bs {
		names = append(names, br.Name)
		if br.Local == "feature" {
			feature = br
		}
	}
	// origin/main is hidden behind local main; origin/HEAD is skipped.
	if strings.Join(names, ",") != "main,origin/feature" {
		t.Fatalf("branches = %v", names)
	}
	if feature.Remote != "origin" || feature.Subject != "feature work" || feature.When.IsZero() {
		t.Fatalf("feature = %+v", feature)
	}
	if err := Checkout(ctx, b, feature); err != nil {
		t.Fatalf("checkout remote: %v", err)
	}
	st := GetStatus(ctx, b)
	if st.Branch != "feature" || st.Upstream != "origin/feature" {
		t.Fatalf("after checkout = %+v", st)
	}
	// Checking out the remote again reuses the local branch.
	g(b, "switch", "-q", "main")
	if err := Checkout(ctx, b, feature); err != nil {
		t.Fatalf("checkout existing: %v", err)
	}
	if st := GetStatus(ctx, b); st.Branch != "feature" {
		t.Fatalf("second checkout = %+v", st)
	}
}

func TestGrepGitFindsNewFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("init: %v %s", err, out)
	}
	for name, text := range map[string]string{
		".gitignore": "ignored.txt\n", "new.txt": "needle\n", "ignored.txt": "needle\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ms, err := grepGit(context.Background(), dir, "needle", false, false, nil, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Path != "new.txt" {
		t.Errorf("matches = %+v, want only new.txt", ms)
	}
}
