package tui

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
)

func extModel(t *testing.T, env Env) (m *model, repo string) {
	t.Helper()
	repo = gitRepo(t)
	env.Index = place.NewIndex([]place.Place{{Path: repo, Name: "demo", Kind: place.Repo}}, 1, nil)
	env.Usage = place.Usage{}
	m = newModel(env)
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	drive(m, cmd)
	return m, repo
}

func TestCatalogMatchesRegistry(t *testing.T) {
	have := map[string]bool{"view.log": true, "view.search": true} // made per project
	for _, a := range registry {
		have[a.id] = true
		if !config.IsBuiltin(a.id) {
			t.Errorf("%q is not in config.BuiltinActions", a.id)
		}
	}
	seen := map[string]bool{}
	for _, a := range config.BuiltinActions {
		if !have[a.ID] || a.Title == "" || seen[a.ID] {
			t.Errorf("catalog entry %q has no action or title, or is there twice", a.ID)
		}
		seen[a.ID] = true
	}
}

func TestRebindHideSuggest(t *testing.T) {
	m, repo := extModel(t, Env{
		Keys:    map[string]config.StringList{"stage.toggle": {"T"}, "hop.sidebar": {}},
		Actions: config.Actions{Hide: []string{"stash.*"}, Suggest: []string{"copy.patch"}},
		Commands: []config.Command{
			{ID: "my.c", Name: "Mine", Run: "echo mine", Key: "c"},
		},
	})
	drive(m, m.openChanges(repo))
	staged := func() int { s, _, _, _ := git.GetStatus(t.Context(), repo).Counts(); return s }
	press(m, "space")
	if staged() != 0 {
		t.Error("the old key still stages")
	}
	press(m, "T")
	if staged() != 1 {
		t.Error("the new key does not stage")
	}
	press(m, "b")
	if m.hideSide {
		t.Error("an unbound key still works")
	}
	press(m, "c")
	if m.resultText != "mine" || m.prompt.active {
		t.Errorf("the user's key should win: %q", m.resultText)
	}
	m.resultText = ""
	if v := screenText(m); strings.Contains(v, "commit 1 staged") || !strings.Contains(v, "T unstage") {
		t.Errorf("the footer should follow the keys:\n%s", v)
	}
	press(m, "?")
	if v := screenText(m); !strings.Contains(v, "Yours") || !strings.Contains(v, "Mine") {
		t.Errorf("help should list the user's keys:\n%s", v)
	}
	press(m, "esc")
	m.openPalette()
	for _, c := range m.pal.shown {
		if c.cat == "Stash" {
			t.Errorf("hidden action listed: %s", c.name)
		}
		if c.name == "Copy diff as a patch" && !c.suggest {
			t.Error("not suggested")
		}
	}
}

func TestCommandConditionsAndNames(t *testing.T) {
	yes, no := true, false
	m, repo := extModel(t, Env{Commands: []config.Command{
		{Name: "On {branch} of {repo}", Run: "true"},
		{Name: "needs file", Run: "true", When: &config.When{Files: config.StringList{"a.*"}}},
		{Name: "missing file", Run: "true", When: &config.When{Files: config.StringList{"nope.*"}}},
		{Name: "dirty", Run: "true", When: &config.When{Dirty: &yes}},
		{Name: "clean", Run: "true", When: &config.When{Dirty: &no}},
		{Name: "other branch", Run: "true", When: &config.When{Branch: config.StringList{"release/*"}}},
		{Name: "log only", Run: "true", On: config.StringList{"log"}},
	}})
	var got []string
	for _, c := range m.commands() {
		if c.cat == "Custom" {
			got = append(got, c.name)
		}
	}
	if want := []string{"On main of " + filepath.Base(repo), "needs file", "dirty"}; !slices.Equal(got, want) {
		t.Errorf("offered %q, want %q", got, want)
	}
}

func TestKeyProblems(t *testing.T) {
	cfg := config.Config{Keys: map[string]config.StringList{"place.pin": {"p"}, "git.fetch": {"P"}}}
	cmds := []config.Command{{ID: "my.a", Name: "A", Key: "^x", Target: "repo"}, {ID: "my.b", Name: "B", Key: "ctrl+x", Target: "repo"}}
	problems, notes := KeyProblems(cfg, cmds)
	all := strings.Join(problems, "\n")
	if len(problems) != 2 || !strings.Contains(all, "place.pin") || !strings.Contains(all, `my.a and my.b both use "^x"`) {
		t.Errorf("problems = %s", all)
	}
	if !strings.Contains(strings.Join(notes, "\n"), `git.fetch takes "P" from git.push`) {
		t.Errorf("notes = %v", notes)
	}
	if p, n := KeyProblems(config.Config{}, nil); len(p)+len(n) != 0 {
		t.Errorf("defaults: %v %v", p, n)
	}
}

func TestProjectCommandsAskForTrust(t *testing.T) {
	m, repo := extModel(t, Env{})
	out := filepath.Join(t.TempDir(), "ran")
	write(t, repo, config.RepoFile, "[[command]]\nname = \"Build it\"\nrun = 'echo x >> "+out+"'\nkey = \"c\"\nsuggest = true\n")
	ran := func() int { b, _ := os.ReadFile(out); return strings.Count(string(b), "x") }
	start := func() { runPalette(t, m, "build it") }

	start()
	if !m.pal.open || !strings.Contains(m.pal.title, "Trust it?") || ran() != 0 {
		t.Fatalf("should ask first: %q, ran %d", m.pal.title, ran())
	}
	press(m, "esc")
	start()
	press(m, "down", "down", "enter")
	if ran() != 0 {
		t.Fatal("ran after no")
	}
	start()
	press(m, "down", "enter")
	if ran() != 1 {
		t.Fatalf("trusting should run it: %d", ran())
	}
	start()
	if m.pal.open || ran() != 2 {
		t.Errorf("trusted: runs right away, ran %d", ran())
	}
	write(t, repo, config.RepoFile, "[[command]]\nname = \"Build it\"\nrun = 'echo xx >> "+out+"'\n")
	start()
	if !m.pal.open || ran() != 2 {
		t.Error("a changed file must ask again")
	}
	press(m, "esc")
	// A project never takes a key hop uses.
	drive(m, m.openChanges(repo))
	press(m, "c")
	if m.pal.open || !m.prompt.active {
		t.Error("c should still commit")
	}
}

func TestShellHooks(t *testing.T) {
	out := filepath.Join(t.TempDir(), "log")
	hook := func(on string) config.Hook {
		return config.Hook{On: on, Run: `echo "$HOP_EVENT $(basename "$HOP_REPO") $HOP_BRANCH $HOP_COMMAND $HOP_OK" >> ` + out}
	}
	m, repo := extModel(t, Env{
		Hooks:    []config.Hook{hook("repo.opened"), hook("command.done"), hook("repo.removed")},
		Commands: []config.Command{{ID: "my.fail", Name: "Fail", Run: "exit 3", Key: "^x"}},
	})
	seen := func() string { b, _ := os.ReadFile(out); return string(b) }
	base := filepath.Base(repo)
	press(m, "ctrl+x")
	if want := "command.done " + base + " main my.fail 0\n"; seen() != want {
		t.Errorf("log = %q, want %q", seen(), want)
	}
	press(m, "right")
	if want := "repo.opened " + base + " main  1\n"; !strings.HasSuffix(seen(), want) || strings.Count(seen(), "opened") != 1 {
		t.Errorf("log = %q", seen())
	}
	press(m, "0")
	os.RemoveAll(repo)
	drive(m, m.refreshNow(false))
	drive(m, func() tea.Msg { return hookMsg{} })
	if !strings.Contains(seen(), "repo.removed "+base) {
		t.Errorf("log = %q", seen())
	}
}

// pump returns a program loop: it runs cmd and what follows, with Node's
// calls arriving on time, until done.
func pump(t *testing.T, m *model) func(cmd tea.Cmd, done func() bool) {
	ch := make(chan tea.Msg, 100)
	start := func(c tea.Cmd) {
		if c != nil {
			go func() { ch <- c() }()
		}
	}
	return func(cmd tea.Cmd, done func() bool) {
		t.Helper()
		start(cmd)
		limit := time.After(10 * time.Second)
		for !done() {
			select {
			case msg := <-ch:
				switch msg := msg.(type) {
				case tea.BatchMsg:
					for _, c := range msg {
						start(c)
					}
				case nil, spinTick, resultClear, flashClear, refreshTick:
				default:
					_, next := m.Update(msg)
					start(next)
				}
			case <-limit:
				t.Fatalf("timed out: result %q flash %q", m.resultText, m.flash)
			}
		}
	}
}

func TestJSDrivesHop(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir, state := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(dir, "x.mjs"), []byte(`export default (hop) => {
  hop.command({ id: "my.all", name: "All", key: "c", target: "any", suggest: true, async run() {
    const places = await hop.places();
    const n = await hop.rescan();
    let err = "";
    try { await hop.run("git.nope"); } catch (e) { err = e.message; }
    const gone = await hop.trash(places[0].path);
    await hop.notify([places.length, places[0].branch, n, err, gone].join("|"));
  }});
  hop.command({ name: "bad", target: "nowhere", run() {} });
  let done = 0;
  hop.on("command.done", async (e) => { done++; await hop.run("my.quiet"); await hop.notify("done " + e.command + " " + done); });
  hop.command({ id: "my.quiet", name: "Quiet", target: "any", output: "silent", run() {} });
  hop.command({ id: "my.each", name: "Each", target: "each", async run(ctx) { if (!ctx.repo || ctx.branch !== "main") throw new Error("no context"); } });
};`), 0o644)
	var m *model
	trashed := ""
	m, repo := extModel(t, Env{
		StartJS: func() (*plugins.Host, error) { return plugins.Start(node, dir, state, filepath.Join(state, "log")) },
		Rescan:  func() *place.Index { return m.ix },
		Trash:   func(p string) error { trashed = p; return nil },
	})
	run := pump(t, m)
	run(m.startJS(), func() bool { return m.js != nil })
	t.Cleanup(func() { m.js.Close() })
	if !strings.Contains(m.resultText, `command "bad": target = "nowhere"`) {
		t.Errorf("the same checks as config.toml: %q", m.resultText)
	}
	cmd, err := m.runByID("my.all", false)
	if err != nil {
		t.Fatal(err)
	}
	run(cmd, func() bool { return m.prompt.active })
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("y")})
	result := ""
	run(cmd, func() bool {
		if strings.Contains(m.resultText, "|") {
			result = m.resultText
		}
		return strings.HasPrefix(m.flash, "done ")
	})
	if want := `1|main|1|no action "git.nope"|true`; result != want {
		t.Errorf("result = %q, want %q", result, want)
	}
	if trashed != repo {
		t.Errorf("trashed %q", trashed)
	}
	// What the listener ran caused no second event.
	run(nil, func() bool { return len(m.jsRuns) == 0 })
	if m.flash != "done my.all 1" {
		t.Errorf("flash = %q", m.flash)
	}

	// target "each" gets every repo's own context.
	ws := filepath.Dir(repo)
	m.ix = place.NewIndex([]place.Place{{Path: ws, Name: "ws", Kind: place.Group}, {Path: repo, Name: "demo", Kind: place.Repo, Parent: ws}}, 1, nil)
	run(m.requestStatus(repo, true), func() bool { return m.states[repo] != nil && m.states[repo].loaded })
	m.rebuild()
	for i, p := range m.items {
		if p.Path == ws {
			m.cur = i
		}
	}
	m.flash = ""
	cmd, err = m.runByID("my.each", true)
	if err != nil {
		t.Fatal(err)
	}
	run(cmd, func() bool { return len(m.jsRuns) == 0 })
	if m.resultFailed || m.resultText != "Each done" {
		t.Errorf("each: %q", m.resultText)
	}
}
