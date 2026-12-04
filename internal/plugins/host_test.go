package plugins

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startTest(t *testing.T, files map[string]string) *Host {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	dir := t.TempDir()
	for name, body := range files {
		os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644)
	}
	state := t.TempDir()
	h, err := Start(node, dir, state, filepath.Join(state, "commands.log"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.Close)
	return h
}

func TestHostLoadsListsAndRuns(t *testing.T) {
	h := startTest(t, map[string]string{
		"a.mjs": `export default (hop) => {
  hop.command({ name: "Greet", category: "Fun", async run(ctx) {
    const who = await hop.ask("Who?", { initial: "world" });
    await hop.notify("hello " + who + " on " + ctx.branch);
  }});
  hop.commands({ category: "Copy" }, [
    { name: "Copy one", run: () => {} },
    { name: "Copy two", when: (ctx) => ctx.branch === "main", run: () => {} },
  ]);
  hop.provide({ category: "npm", commands: (ctx) => (ctx.repo ? [{ name: "npm run test", run: () => {} }] : []) });
};`,
		"broken.mjs":    `export default () => { throw new Error("boom") }`,
		"lib/index.mjs": `export default (hop) => hop.command({ name: "From folder", run: () => {} })`,
		"_ignored.mjs":  `export default (hop) => hop.command({ name: "Should not load", run: () => {} })`,
	})
	_, errs, err := h.Ready(10 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(errs) != 1 || errs[0].File != "broken.mjs" || !strings.Contains(errs[0].Message, "boom") {
		t.Errorf("load errors = %+v", errs)
	}

	names := func(ctx Context) []string {
		cs, _, err := h.List(ctx, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range cs {
			out = append(out, c.Category+"/"+c.Name)
		}
		return out
	}
	got := strings.Join(names(Context{Screen: "list", Repo: "/r", Branch: "main"}), ", ")
	if got != "Fun/Greet, Copy/Copy one, Copy/Copy two, Custom/From folder, npm/npm run test" {
		t.Errorf("list = %s", got)
	}
	if got := strings.Join(names(Context{Screen: "list", Branch: "dev"}), ", "); strings.Contains(got, "Copy two") || strings.Contains(got, "npm run") {
		t.Errorf("when/provider ignored the context: %s", got)
	}

	// Run Greet: it asks, hop answers, it notifies.
	cs, _, _ := h.List(Context{Screen: "list", Repo: "/r", Branch: "main"}, 2*time.Second)
	run := h.NewRun()
	done := make(chan error, 1)
	go func() { done <- h.Run(run, cs[0].ID, Context{Screen: "list", Repo: "/r", Branch: "main"}) }()
	ask := <-h.Calls()
	if ask.Method != "ask" || ask.Run != run {
		t.Fatalf("first call = %+v", ask)
	}
	h.Reply(ask.CID, "hop")
	note := <-h.Calls()
	var p struct{ Text string }
	json.Unmarshal(note.Params, &p)
	if note.Method != "notify" || p.Text != "hello hop on main" {
		t.Errorf("notify = %s %s", note.Method, note.Params)
	}
	h.Reply(note.CID, nil)
	if err := <-done; err != nil {
		t.Errorf("run: %v", err)
	}
}

func TestHostReportsRunErrorsAndCancels(t *testing.T) {
	h := startTest(t, map[string]string{
		"x.mjs": `export default (hop) => {
  hop.command({ name: "Fail", run: () => { throw new Error("nope") } });
  hop.command({ name: "Slow", run: (ctx, { signal }) => new Promise((_, rej) => signal.addEventListener("abort", () => rej(new Error("aborted")))) });
};`,
	})
	if _, _, err := h.Ready(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	cs, _, _ := h.List(Context{Screen: "list", Repo: "/r"}, 2*time.Second)
	err := h.Run(h.NewRun(), cs[0].ID, Context{})
	if err == nil || !strings.Contains(err.Error(), "x.mjs: nope") || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("error = %v", err)
	}
	run := h.NewRun()
	done := make(chan error, 1)
	go func() { done <- h.Run(run, cs[1].ID, Context{}) }()
	time.Sleep(100 * time.Millisecond)
	h.Cancel(run)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "stopped") {
			t.Errorf("cancel = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not stop the command")
	}
}

func TestHasScriptsAndTypes(t *testing.T) {
	dir := t.TempDir()
	if HasScripts(dir) {
		t.Error("empty folder")
	}
	wrote, err := WriteTypes(dir)
	if err != nil || len(wrote) != 3 {
		t.Fatalf("wrote %v, %v", wrote, err)
	}
	if HasScripts(dir) {
		t.Error("_example.mjs and hop.d.ts must not count as scripts")
	}
	os.WriteFile(filepath.Join(dir, "mine.mjs"), []byte("export default () => {}"), 0o644)
	if !HasScripts(dir) {
		t.Error("mine.mjs is a script")
	}
}
