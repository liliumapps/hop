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
	if got := segText(m.stateSegs(m.state("/r"), true)); !strings.Contains(got, "↓3") || strings.Contains(got, "new") {
		t.Fatalf("plain behind badge = %q", got)
	}
	m.noteNew("/r", 2)
	if got := segText(m.stateSegs(m.state("/r"), true)); !strings.Contains(got, "↓3 new") {
		t.Fatalf("new badge = %q", got)
	}
	m.markSeen("/r")
	if got := segText(m.stateSegs(m.state("/r"), true)); strings.Contains(got, "new") {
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
	m.Update(statusMsg{dir: repo, st: git.GetStatus(context.Background(), repo)})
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
	m.Update(statusMsg{dir: repo, st: git.GetStatus(context.Background(), repo)})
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
	m.Update(statusMsg{dir: repo, st: git.GetStatus(context.Background(), repo)})
	var names []string
	for _, c := range m.commands() {
		if c.cat == "Resolve" {
			names = append(names, c.name)
		}
	}
	// Conflicts remain, so Continue is not offered.
	if strings.Join(names, ",") != "Keep ours, theirs, or both…,Abort merge…" {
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

func TestPullAllContinuesOnRepoFailuresAndShowsDetails(t *testing.T) {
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

	good1 := filepath.Join(ws, "api")
	good2 := filepath.Join(ws, "cli")
	dirty := filepath.Join(ws, "dirty")
	bad1 := filepath.Join(ws, "diverged")
	bad2 := filepath.Join(ws, "noremote")
	for _, r := range []string{good1, good2, dirty, bad1} {
		g(root, "clone", "-q", origin, r)
	}
	os.MkdirAll(bad2, 0o755)
	g(bad2, "init", "-q", "-b", "main")
	g(bad2, "commit", "-q", "--allow-empty", "-m", "local only")

	// Diverge bad1 so fast-forward pull fails.
	g(bad1, "commit", "-q", "--allow-empty", "-m", "local diverge")
	// Make dirty repo dirty WITHOUT preloading m.states to verify on-disk cleanOnly check.
	os.WriteFile(filepath.Join(dirty, "untracked.txt"), []byte("dirty\n"), 0o644)

	// Push 2 new commits upstream for good1 and good2 to pull.
	g(up, "commit", "-q", "--allow-empty", "-m", "u1")
	g(up, "commit", "-q", "--allow-empty", "-m", "u2")
	g(up, "push", "-q")

	ix := place.NewIndex([]place.Place{
		{Path: ws, Name: "ws", Kind: place.Group},
		{Path: good1, Name: "api", Kind: place.Repo, Parent: ws},
		{Path: good2, Name: "cli", Kind: place.Repo, Parent: ws},
		{Path: dirty, Name: "dirty", Kind: place.Repo, Parent: ws},
		{Path: bad1, Name: "diverged", Kind: place.Repo, Parent: ws},
		{Path: bad2, Name: "noremote", Kind: place.Repo, Parent: ws},
	}, 1, nil)
	sc, _ := ix.Get(ws)
	m := newModel(Env{Index: ix, Usage: place.Usage{}, Scope: &sc})
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})

	cmd := m.pullAll(ws, false)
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

	// Both clean repos must have been pulled despite the two failing repos.
	for _, r := range []string{good1, good2} {
		if st := git.GetStatus(context.Background(), r); st.Behind != 0 {
			t.Fatalf("%s was not pulled (behind %d)", filepath.Base(r), st.Behind)
		}
		if m.state(r).jobErr != "" {
			t.Fatalf("%s should not have jobErr: %q", filepath.Base(r), m.state(r).jobErr)
		}
	}
	// Dirty repo should be skipped, not failed.
	if m.state(dirty).jobErr != "" {
		t.Fatalf("dirty repo should be skipped without error, got %q", m.state(dirty).jobErr)
	}
	// Both failing repos must record individual errors and appear in the summary and report.
	for _, r := range []string{bad1, bad2} {
		if m.state(r).jobErr == "" {
			t.Fatalf("%s should record its failure message", filepath.Base(r))
		}
	}
	if !strings.Contains(m.resultText, "pulled 2") || !strings.Contains(m.resultText, "2 failed") {
		t.Fatalf("unexpected resultText: %q", m.resultText)
	}
	if !strings.Contains(m.resultText, "diverged:") || !strings.Contains(m.resultText, "noremote:") {
		t.Fatalf("resultText should mention both failed repos: %q", m.resultText)
	}
	if !strings.Contains(m.resultText, "left alone: dirty (has local changes)") {
		t.Fatalf("resultText should note skipped dirty repo: %q", m.resultText)
	}
	if m.resultFailedAt == 0 {
		t.Fatalf("partial success should split success/failure styling (resultFailedAt=0)")
	}
	rep := m.wsJobs[ws]
	if rep == nil || rep.running || rep.done != 2 || rep.skipped != 1 || len(rep.failures) != 2 {
		t.Fatalf("unexpected wsJobReport: %+v", rep)
	}

	// Dashboard view shows failure marker on failing repos and header count.
	for _, r := range []string{good1, good2, dirty, bad1, bad2} {
		m.Update(statusMsg{dir: r, st: git.GetStatus(context.Background(), r)})
	}
	dashView := ansi.Strip(m.View())
	if !strings.Contains(dashView, "2 failed") || !strings.Contains(dashView, "✗") {
		t.Fatalf("dashboard should display failure indicator:\n%s", dashView)
	}

	// Selecting a failed repo displays its full error in the preview pane.
	for i, p := range m.items {
		if p.Path == bad1 {
			m.cur = i
			break
		}
	}
	if pv := ansi.Strip(m.View()); !strings.Contains(pv, "LAST ERROR") {
		t.Fatalf("selected failed repo preview should show Last error:\n%s", pv)
	}

	// Folder preview on parent list shows LAST RUN with both failed repos.
	wsPreview := ansi.Strip(strings.Join(m.wsPreviewBody(sc, 80, 30), "\n"))
	if !strings.Contains(wsPreview, "LAST RUN") || !strings.Contains(wsPreview, "✗ diverged") || !strings.Contains(wsPreview, "✗ noremote") {
		t.Fatalf("folder preview should list failed repos:\n%s", wsPreview)
	}

	// Clearing a single repo's error removes it from the workspace failure list.
	m.clearRepoJobErr(bad1)
	if m.state(bad1).jobErr != "" || len(m.wsJobs[ws].failures) != 1 {
		t.Fatalf("clearRepoJobErr did not update state: jobErr=%q failures=%+v", m.state(bad1).jobErr, m.wsJobs[ws].failures)
	}
	m.clearRepoJobErr(bad2)
	if m.wsJobs[ws] != nil {
		t.Fatalf("wsJobReport should be removed once all failures are cleared: %+v", m.wsJobs[ws])
	}
}

func TestLiveJobProgressShowsFailuresWhileRunning(t *testing.T) {
	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}})
	j, _ := m.startJob("Pulling 3 repos in ws", 3)
	j.dir = "/ws"
	m.wsJobs["/ws"] = &wsJobReport{label: "Pulling", total: 3, running: true}
	ch := make(chan jobStep)
	m.handleJobMsg(jobStep{id: j.id, repo: "/ws/api", ch: ch})
	m.handleJobMsg(jobStep{id: j.id, repo: "/ws/web", err: errors.New("not possible to fast-forward"), ch: ch})

	line := ansi.Strip(m.jobLine())
	if !strings.Contains(line, "2/3") || !strings.Contains(line, "1 ok") || !strings.Contains(line, "1 failed (web: not possible to fast-forward)") {
		t.Fatalf("live progress line = %q", line)
	}
}

func TestMultiRepoCommitPartialFailure(t *testing.T) {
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
	good := filepath.Join(root, "good")
	bad := filepath.Join(root, "bad")
	for _, r := range []string{good, bad} {
		os.MkdirAll(r, 0o755)
		g(r, "init", "-q", "-b", "main")
		g(r, "config", "user.email", "t@t")
		g(r, "config", "user.name", "t")
		os.WriteFile(filepath.Join(r, "a.txt"), []byte("v1\n"), 0o644)
		g(r, "add", "a.txt")
		g(r, "commit", "-q", "-m", "init")
	}
	// Stage a change only in good; leave bad with nothing staged so MakeCommit fails.
	os.WriteFile(filepath.Join(good, "a.txt"), []byte("v2\n"), 0o644)
	g(good, "add", "a.txt")

	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	cmd := m.forReposNoted("", []string{good, bad}, "Committing 2 repos", "Committing", "committed", false, func(ctx context.Context, r string) (stepOut, error) {
		hash, err := git.MakeCommit(ctx, r, "multi commit", false)
		if err != nil {
			return stepOut{}, err
		}
		return stepOut{note: hash}, nil
	})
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
	if !strings.Contains(m.resultText, "committed 1") || !strings.Contains(m.resultText, "good ") || !strings.Contains(m.resultText, "1 failed (bad:") {
		t.Fatalf("unexpected multi-commit result = %q", m.resultText)
	}
	if m.resultFailedAt == 0 {
		t.Fatal("partial multi-commit should split success/failure styling")
	}
	if m.state(bad).jobErr == "" || m.state(good).jobErr != "" {
		t.Fatalf("jobErr mismatch: good=%q bad=%q", m.state(good).jobErr, m.state(bad).jobErr)
	}
}

func TestCleanUpBranchesPartialFailure(t *testing.T) {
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
	repo := filepath.Join(root, "repo")
	os.MkdirAll(repo, 0o755)
	g(repo, "init", "-q", "-b", "main")
	g(repo, "commit", "-q", "--allow-empty", "-m", "base")
	g(repo, "branch", "merged-ok")
	g(repo, "branch", "merged-locked")
	// Check out merged-locked in a linked worktree so `git branch -D merged-locked` fails.
	g(repo, "worktree", "add", "-q", filepath.Join(root, "wt"), "merged-locked")

	ix := place.NewIndex([]place.Place{{Path: repo, Name: "repo", Kind: place.Repo}}, 1, nil)
	m := newModel(Env{Index: ix, Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.Update(statusMsg{dir: repo, st: git.GetStatus(context.Background(), repo)})

	m.cleanUpBranches(repo)
	if !m.prompt.active {
		t.Fatal("expected confirmation prompt for cleanUpBranches")
	}
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	drive(m, cmd)

	if !strings.Contains(m.resultText, "deleted 1 branch") || !strings.Contains(m.resultText, "1 failed (merged-locked:") {
		t.Fatalf("partial branch cleanup result = %q", m.resultText)
	}
	if m.resultFailedAt == 0 {
		t.Fatal("partial branch cleanup should split success/failure styling")
	}
}

func TestSearchPartialRepoErrorsVisible(t *testing.T) {
	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.mode = modeSearch
	m.sr.root = "/ws"
	m.sr.repoCount = 2
	m.sr.input.SetValue("needle")
	m.sr.matches = []git.GrepMatch{{Path: "api/main.go", Line: 10, Text: "needle"}}
	m.sr.repoErrs = []git.RepoError{{Repo: "/ws/broken", Err: errors.New("permission denied")}}
	m.rebuildSearchRows()

	side := ansi.Strip(strings.Join(m.searchSidebar(50, 20), "\n"))
	if !strings.Contains(side, "1 failed") || !strings.Contains(side, "broken: permission denied") || !strings.Contains(side, "needle") {
		t.Fatalf("search sidebar should show matches and partial repo failure:\n%s", side)
	}
}

func TestJSEachPartialFailureNotReportedAsDone(t *testing.T) {
	m := newModel(Env{Index: place.NewIndex(nil, 1, nil), Usage: place.Usage{}})
	j, _ := m.startJob("Sync script", 3)
	j.total, j.done, j.failed = 3, 2, 1
	j.failures = []repoFailure{{repo: "/ws/web", name: "web", err: "exit 1"}}
	m.jsRuns[1] = &jsRun{job: j.id, name: "Sync script"}

	m.finishJS(jsDoneMsg{run: 1})
	if !strings.Contains(m.resultText, "2 ok") || !strings.Contains(m.resultText, "1 failed (web: exit 1)") {
		t.Fatalf("finishJS partial failure result = %q", m.resultText)
	}
	if !m.resultFailed || m.resultFailedAt == 0 {
		t.Fatalf("expected partial failure flags: failed=%v failedAt=%d", m.resultFailed, m.resultFailedAt)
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
