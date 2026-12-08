package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

func segText(segs []seg) string {
	var b strings.Builder
	for _, s := range segs {
		b.WriteString(s.text)
	}
	return b.String()
}

func TestNewUpstreamBadge(t *testing.T) {
	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}})
	rs := m.state("/r")
	rs.loaded, rs.st = true, git.Status{Branch: "main", Upstream: "origin/main", Behind: 3}
	if got := segText(m.badge("/r")); !strings.Contains(got, "↓3") || strings.Contains(got, "new") {
		t.Fatalf("plain behind badge = %q", got)
	}
	m.noteNew("/r", 2)
	if got := segText(m.badge("/r")); !strings.Contains(got, "↓3 new") {
		t.Fatalf("new badge = %q", got)
	}
	m.markSeen("/r")
	if got := segText(m.badge("/r")); strings.Contains(got, "new") {
		t.Fatalf("opened repo should drop the new mark, got %q", got)
	}
	// A pull that leaves nothing behind clears it too.
	m.noteNew("/r", 1)
	m.Update(statusMsg{dir: "/r", st: git.Status{Branch: "main", Upstream: "origin/main"}})
	if rs.newUp != 0 {
		t.Fatal("caught-up repo should drop the new mark")
	}
}

func TestWorkspaceJobNotes(t *testing.T) {
	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}})
	j, _ := m.startJob("Syncing", 3)
	ch := make(chan jobStep)
	m.handleJobMsg(jobStep{id: j.id, repo: "/w/api", note: "↓3", newUp: 3, ch: ch})
	m.handleJobMsg(jobStep{id: j.id, repo: "/w/web", skipped: true, note: "diverged ↑1 ↓2", newUp: 2, ch: ch})
	m.handleJobMsg(jobStep{id: j.id, repo: "/w/cli", ch: ch})
	m.handleJobMsg(jobStep{id: j.id, final: true, dir: "/w", doneLabel: "synced", repos: []string{"/w/api", "/w/web", "/w/cli"}})
	if want := "synced 2 · api ↓3 · left alone: web (diverged ↑1 ↓2)"; m.resultText != want {
		t.Fatalf("result = %q, want %q", m.resultText, want)
	}
	if m.state("/w/web").newUp != 2 {
		t.Fatal("fetched commits should mark the repo new")
	}
}

func TestSkipBecauseCarriesReason(t *testing.T) {
	err := skipBecause("no upstream")
	if !errors.Is(err, errSkip) || strings.TrimPrefix(err.Error(), errSkip.Error()+": ") != "no upstream" {
		t.Fatalf("skip = %v", err)
	}
}

func TestListHidesPlainKeyHints(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	m.Update(statusMsg{repo, git.GetStatus(context.Background(), repo)})
	for _, c := range m.commands() {
		if c.key != "" && !listKey(c.key) {
			t.Errorf("list palette shows plain key %q for %q", c.key, c.name)
		}
	}
}

func TestSwitchBlockedByChangesOffersCarry(t *testing.T) {
	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(opMsg{dir: "/r", what: "switched to topic", err: errCarry{git.Branch{Name: "topic", Local: "topic"}}})
	if !m.prompt.active || !strings.Contains(m.prompt.title, "Stash them, switch") {
		t.Fatalf("expected carry prompt, got %+v", m.prompt)
	}
}

func TestRepoGitActionsAndKeys(t *testing.T) {
	repo := gitRepo(t)
	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 50})
	drive(m, m.openChanges(repo))
	m.Update(statusMsg{repo, git.GetStatus(context.Background(), repo)})
	have := map[string]string{}
	for _, c := range m.commands() {
		have[c.name] = c.key
	}
	for name, key := range map[string]string{
		"Switch branch…":                     "B",
		"Switch to previous branch":          "-",
		"Stash changes…":                     "S",
		"Fetch":                              "f",
		"Pull (fast-forward only)":           "U",
		"Push and set upstream…":             "P",
		"Rename branch main…":                "",
		"Merge a branch into main…":          "",
		"Rebase main onto a branch…":         "",
		"Delete a branch…":                   "",
		"Clean up merged and gone branches…": "",
		"Copy branch name  main":             "",
	} {
		got, ok := have[name]
		if !ok {
			t.Errorf("Changes palette missing %q", name)
		} else if got != key {
			t.Errorf("%q key = %q, want %q", name, got, key)
		}
	}

	// B opens the branch picker (no other branches yet).
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("branch", "topic")
	m.gitInfo(repo).branches = nil // force a load
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("B")})
	drive(m, cmd)
	if !m.pal.open || m.pal.title != "Switch branch" || !strings.Contains(ansi.Strip(m.View()), "topic") {
		t.Fatalf("B should open the branch picker with topic:\n%s", ansi.Strip(m.View()))
	}
}

func TestResolveActionsDuringMerge(t *testing.T) {
	repo := gitRepo(t)
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "user.email=t@t", "-c", "user.name=t"}, args...)...)
		_, _ = cmd.CombinedOutput()
	}
	run("checkout", "--", "a.txt")
	run("switch", "-q", "-c", "side")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("side\n"), 0o644)
	run("commit", "-qam", "side")
	run("switch", "-q", "main")
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("main\n"), 0o644)
	run("commit", "-qam", "main")
	run("merge", "side")

	ix := place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 50})
	drive(m, m.openChanges(repo))
	m.Update(statusMsg{repo, git.GetStatus(context.Background(), repo)})
	var names []string
	for _, c := range m.commands() {
		if c.cat == "Resolve" {
			names = append(names, c.name)
		}
	}
	// Conflicts remain, so only Abort is offered.
	if strings.Join(names, ",") != "Abort merge…" {
		t.Fatalf("resolve actions = %v", names)
	}
}

func TestSyncAllWorkspace(t *testing.T) {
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
	origin, up := filepath.Join(root, "origin.git"), filepath.Join(root, "upstream")
	ws := filepath.Join(root, "ws")
	g(root, "init", "-q", "--bare", "-b", "main", origin)
	g(root, "clone", "-q", origin, up)
	g(up, "commit", "-q", "--allow-empty", "-m", "base")
	g(up, "push", "-q", "origin", "HEAD:main")
	api, web := filepath.Join(ws, "api"), filepath.Join(ws, "web")
	g(root, "clone", "-q", origin, api)
	g(root, "clone", "-q", origin, web)
	g(up, "commit", "-q", "--allow-empty", "-m", "new upstream")
	g(up, "push", "-q")
	os.WriteFile(filepath.Join(web, "dirty.txt"), []byte("x\n"), 0o644)

	ix := place.NewIndex([]place.Place{
		{Path: ws, Name: "ws", Kind: place.Group},
		{Path: api, Name: "api", Kind: place.Repo},
		{Path: web, Name: "web", Kind: place.Repo},
	}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	cmd := m.syncAll(ws)
	// Run the job to completion: each step re-arms the channel read.
	for msg := range collect(cmd) {
		if _, ok := msg.(jobStep); ok {
			for next := msg; next != nil; {
				c, _ := m.handleJobMsg(next)
				next = nil
				for msg2 := range collect(c) {
					if js, ok := msg2.(jobStep); ok {
						next = js
					}
				}
			}
		}
	}
	want := "synced 1 · api ↓1 · left alone: web (untracked: has local changes)"
	if !strings.HasPrefix(m.resultText, "synced 1 · api ↓1 · left alone: web (") || !strings.Contains(m.resultText, "local changes") {
		t.Fatalf("result = %q, want like %q", m.resultText, want)
	}
	if st := git.GetStatus(context.Background(), api); st.Behind != 0 {
		t.Fatalf("api should be fast-forwarded, behind %d", st.Behind)
	}
	if m.state(web).newUp != 1 {
		t.Fatal("web got a new upstream commit and should be marked new")
	}
}

// collect runs cmd (and nested batches) and returns the messages, skipping timers.
func collect(cmd tea.Cmd) <-chan tea.Msg {
	out := make(chan tea.Msg, 64)
	var walk func(c tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if b, ok := msg.(tea.BatchMsg); ok {
			for _, c := range b {
				walk(c)
			}
			return
		}
		switch msg.(type) {
		case nil, spinTick, resultClear:
			return
		}
		out <- msg
	}
	walk(cmd)
	close(out)
	return out
}
