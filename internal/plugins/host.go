// Package plugins runs JavaScript commands with the installed Node. hop
// starts one Node helper per session (only when the commands folder has
// scripts), and talks to it over two pipes with one JSON message per line.
package plugins

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed runtime.mjs
var runtimeJS []byte

//go:embed hop.d.ts
var typesTS []byte

// Command is a JS command as the palette needs it.
type Command struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Where    string `json:"where"`
	Output   string `json:"output"`
	Confirm  string `json:"confirm"`
	Key      string `json:"key"`
	File     string `json:"file"`
}

// LoadError is a command file that failed to load.
type LoadError struct {
	File    string `json:"file"`
	Message string `json:"message"`
}

func (e LoadError) String() string { return e.File + ": " + e.Message }

// Call is a request from a running command for hop's UI (ask, pick, ...).
type Call struct {
	Run    int             `json:"run"`
	CID    int             `json:"cid"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Context describes the selection to a command (the "ctx" argument).
type Context struct {
	Screen   string   `json:"screen"`
	Repo     string   `json:"repo,omitempty"`
	Path     string   `json:"path,omitempty"`
	Folder   string   `json:"folder,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Upstream string   `json:"upstream,omitempty"`
	Ahead    int      `json:"ahead"`
	Behind   int      `json:"behind"`
	Files    []File   `json:"files"`
	File     string   `json:"file,omitempty"`
	Line     int      `json:"line,omitempty"`
	Commit   *Commit  `json:"commit,omitempty"`
	Repos    []string `json:"repos,omitempty"`
}

// File is a changed file in Context.
type File struct {
	Path      string `json:"path"`
	Status    string `json:"status"`
	Staged    bool   `json:"staged"`
	Untracked bool   `json:"untracked"`
}

// Commit is the selected history row in Context.
type Commit struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	Author  string `json:"author"`
	When    string `json:"when"`
}

type message struct {
	Type   string          `json:"type,omitempty"`
	ID     int             `json:"id,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
	Errors []LoadError     `json:"errors,omitempty"`
	Node   string          `json:"node,omitempty"`
	Call
}

// Host is a running Node helper.
type Host struct {
	cmd     *exec.Cmd
	toNode  *os.File
	mu      sync.Mutex
	nextID  int
	nextRun int
	waiting map[int]chan message
	calls   chan Call
	ready   chan message
	dead    chan struct{}
	err     error
}

// HasScripts reports whether dir holds command files.
func HasScripts(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		n := e.Name()
		if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") || n == "node_modules" {
			continue
		}
		if !e.IsDir() && (strings.HasSuffix(n, ".mjs") || strings.HasSuffix(n, ".js")) {
			return true
		}
		if e.IsDir() {
			for _, idx := range []string{"index.mjs", "index.js"} {
				if _, err := os.Stat(filepath.Join(dir, n, idx)); err == nil {
					return true
				}
			}
		}
	}
	return false
}

// FindNode returns the node binary: the configured one, else node on PATH.
func FindNode(configured string) (string, error) {
	if configured != "" {
		if _, err := os.Stat(configured); err != nil {
			return "", fmt.Errorf("node %q not found", configured)
		}
		return configured, nil
	}
	p, err := exec.LookPath("node")
	if err != nil {
		return "", errors.New("JavaScript commands need Node: install it or set node in config.toml")
	}
	return p, nil
}

// Start launches Node with the runtime on the commands in dir. Output from
// the commands (console.log) goes to logPath.
func Start(node, dir, stateDir, logPath string) (*Host, error) {
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		return nil, err
	}
	rt := filepath.Join(stateDir, "plugin-runtime.mjs")
	if b, err := os.ReadFile(rt); err != nil || !bytes.Equal(b, runtimeJS) {
		if err := os.WriteFile(rt, runtimeJS, 0o644); err != nil {
			return nil, err
		}
	}
	fromNodeR, fromNodeW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	toNodeR, toNodeW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(node, "--no-warnings", rt, dir)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.ExtraFiles = []*os.File{fromNodeW, toNodeR} // fd 3, fd 4 in Node
	cmd.Env = append(os.Environ(), "HOP_PLUGINS=1")
	if err := cmd.Start(); err != nil {
		logf.Close()
		return nil, err
	}
	fromNodeW.Close()
	toNodeR.Close()
	h := &Host{cmd: cmd, toNode: toNodeW, waiting: map[int]chan message{},
		calls: make(chan Call, 16), ready: make(chan message, 1), dead: make(chan struct{})}
	go h.read(fromNodeR)
	go func() {
		err := cmd.Wait()
		logf.Close()
		h.mu.Lock()
		h.err = err
		for _, ch := range h.waiting {
			close(ch)
		}
		h.waiting = map[int]chan message{}
		h.mu.Unlock()
		close(h.dead)
	}()
	return h, nil
}

func (h *Host) read(r *os.File) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<16), 16<<20)
	defer close(h.calls)
	for sc.Scan() {
		var msg message
		if json.Unmarshal(sc.Bytes(), &msg) != nil {
			continue
		}
		switch {
		case msg.Type == "ready":
			h.ready <- msg
		case msg.Type == "call":
			h.calls <- msg.Call
		case msg.ID != 0:
			h.mu.Lock()
			ch := h.waiting[msg.ID]
			delete(h.waiting, msg.ID)
			h.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		}
	}
}

// Ready waits for the commands to load and returns the files that failed.
func (h *Host) Ready(timeout time.Duration) (node string, errs []LoadError, err error) {
	select {
	case msg := <-h.ready:
		return msg.Node, msg.Errors, nil
	case <-h.dead:
		return "", nil, errors.New("node exited while loading commands (see commands.log)")
	case <-time.After(timeout):
		return "", nil, errors.New("loading commands timed out")
	}
}

// Calls delivers requests from running commands for hop's UI.
func (h *Host) Calls() <-chan Call { return h.calls }

func (h *Host) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	_, err = h.toNode.Write(append(b, '\n'))
	return err
}

func (h *Host) request(method string, fields map[string]any, timeout time.Duration) (message, error) {
	h.mu.Lock()
	h.nextID++
	id := h.nextID
	ch := make(chan message, 1)
	h.waiting[id] = ch
	h.mu.Unlock()
	fields["id"], fields["method"] = id, method
	if err := h.send(fields); err != nil {
		return message{}, err
	}
	var timer <-chan time.Time
	if timeout > 0 {
		timer = time.After(timeout)
	}
	select {
	case msg, ok := <-ch:
		if !ok {
			return message{}, errors.New("node stopped")
		}
		if msg.Error != "" {
			return msg, errors.New(msg.Error)
		}
		return msg, nil
	case <-timer:
		h.mu.Lock()
		delete(h.waiting, id)
		h.mu.Unlock()
		return message{}, errors.New("timed out")
	}
}

// List returns the commands that apply to ctx (running when() checks and
// providers in Node) and any errors they raised.
func (h *Host) List(ctx Context, timeout time.Duration) ([]Command, []LoadError, error) {
	msg, err := h.request("list", map[string]any{"ctx": ctx}, timeout)
	if err != nil {
		return nil, nil, err
	}
	var res struct {
		Commands []Command   `json:"commands"`
		Errors   []LoadError `json:"errors"`
	}
	err = json.Unmarshal(msg.Result, &res)
	return res.Commands, res.Errors, err
}

// NewRun reserves a run id, so calls from the run can be matched to it.
func (h *Host) NewRun() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.nextRun++
	return h.nextRun
}

// Run runs a command and waits for it to finish.
func (h *Host) Run(run int, id string, ctx Context) error {
	_, err := h.request("run", map[string]any{"command": id, "ctx": ctx, "run": run}, 0)
	return err
}

// Cancel aborts a running command.
func (h *Host) Cancel(run int) { _ = h.send(map[string]any{"method": "cancel", "run": run}) }

// Reply answers a call from a running command.
func (h *Host) Reply(cid int, result any) { _ = h.send(map[string]any{"cid": cid, "result": result}) }

// Close stops Node.
func (h *Host) Close() {
	if h == nil || h.cmd.Process == nil {
		return
	}
	_ = h.toNode.Close()
	select {
	case <-h.dead:
	case <-time.After(300 * time.Millisecond):
		_ = h.cmd.Process.Kill()
	}
}

// WriteTypes writes hop.d.ts, jsconfig.json, and an example into dir (an
// existing file is left alone), and returns what it wrote.
func WriteTypes(dir string) ([]string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"hop.d.ts":      typesTS,
		"jsconfig.json": []byte("{\n  \"compilerOptions\": { \"checkJs\": true, \"module\": \"nodenext\", \"target\": \"es2022\" },\n  \"include\": [\"*.mjs\", \"*.js\", \"*/index.mjs\", \"hop.d.ts\"]\n}\n"),
		"_example.mjs":  []byte(exampleJS),
	}
	var wrote []string
	for name, body := range files {
		p := filepath.Join(dir, name)
		if name == "hop.d.ts" { // types follow hop's version
			if b, err := os.ReadFile(p); err == nil && bytes.Equal(b, body) {
				continue
			}
		} else if _, err := os.Stat(p); err == nil {
			continue
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			return wrote, err
		}
		wrote = append(wrote, p)
	}
	return wrote, nil
}

const exampleJS = `// Example hop commands. Files starting with _ are not loaded: rename this to
// example.mjs (or copy what you need) and run "Reload commands" in hop's /.
/// <reference path="./hop.d.ts" />

/** @param {import("./hop").Hop} hop */
export default (hop) => {
  // One command.
  hop.command({
    name: "Open pull request",
    category: "Branch",
    when: (ctx) => ctx.branch !== "main",
    async run(ctx) {
      const pr = await hop.sh("gh pr view --json url -q .url", { allowFail: true });
      if (pr.ok) return hop.open(pr.out.trim());
      const title = await hop.ask("PR title", { initial: ctx.commit?.subject ?? "" });
      if (!title) return;
      await hop.sh(["gh", "pr", "create", "--fill", "--title", title]);
      await hop.notify("PR created");
    },
  });

  // Several, with shared defaults.
  hop.commands({ category: "Copy" }, [
    { name: "Copy branch name", run: (ctx) => hop.copy(ctx.branch) },
    { name: "Copy changed files", run: (ctx) => hop.copy(ctx.files.map((f) => f.path).join("\n")) },
  ]);

  // Commands made from data: one per npm script of the repo.
  hop.provide({
    category: "npm",
    async commands(ctx) {
      const fs = await import("node:fs");
      const file = hop.path.join(ctx.repo ?? "", "package.json");
      if (!ctx.repo || !fs.existsSync(file)) return [];
      const scripts = Object.keys(JSON.parse(fs.readFileSync(file, "utf8")).scripts ?? {});
      return scripts.map((s) => ({ name: "npm run " + s, run: () => hop.terminal(["npm", "run", s]) }));
    },
  });
};
`
