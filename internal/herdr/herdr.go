// Package herdr talks to Herdr, the terminal manager for coding agents, when
// hop runs inside it. Everything goes through Herdr's own CLI.
package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/liliumapps/hop/internal/discover"
)

// PluginID is the id in herdr/herdr-plugin.toml.
const PluginID = "liliumapps.hop"

const timeout = 5 * time.Second

// Session is the Herdr around hop: the terminal one (Client) or the desktop
// app (App). Agents are addressed by the pane or terminal they run in.
type Session interface {
	Agents(repo, first string) ([]Agent, error)
	Prompt(id, text string) error
	Go(dir string) error
}

var errBlocked = errors.New("the agent is waiting for an answer: reply to it first")

// Around finds the Herdr hop runs in, nil outside it.
func Around() Session {
	if c, ok := Current(); ok {
		return c
	}
	if os.Getenv("HC_TERMINAL_ID") != "" {
		return NewApp("")
	}
	return nil
}

// Client runs Herdr commands against the session hop is in.
type Client struct {
	run func(args ...string) ([]byte, error)
}

// Error is a refusal from Herdr, such as agent_blocked.
type Error struct{ Code, Message string }

func (e *Error) Error() string { return "herdr: " + e.Message }

// Current is the Herdr session around hop; ok is false outside Herdr.
func Current() (c *Client, ok bool) {
	if os.Getenv("HERDR_ENV") != "1" {
		return nil, false
	}
	bin := os.Getenv("HERDR_BIN_PATH")
	if bin == "" {
		bin = "herdr"
	}
	return &Client{run: func(args ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return output(ctx, exec.CommandContext(ctx, bin, args...))
	}}, true
}

// output is what cmd printed; refusals may be on stderr.
func output(ctx context.Context, cmd *exec.Cmd) ([]byte, error) {
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return out, errors.New("herdr did not answer")
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && len(out) == 0 {
		out = ee.Stderr
	}
	return out, err
}

// call runs a command and decodes its result into v (nil: not needed).
func (c *Client) call(v any, args ...string) error {
	out, err := c.run(args...)
	var reply struct {
		Result json.RawMessage
		Error  *Error
	}
	if jerr := json.Unmarshal(out, &reply); jerr != nil {
		if err != nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				return errors.New("herdr: " + s)
			}
			return err
		}
		if v == nil {
			return nil
		}
		return jerr
	}
	if reply.Error != nil {
		return reply.Error
	}
	if err != nil || v == nil {
		return err
	}
	return json.Unmarshal(reply.Result, v)
}

// Context is what was focused when a plugin action or pane started.
type Context struct {
	PaneID       string `json:"focused_pane_id"`
	PaneCwd      string `json:"focused_pane_cwd"`
	WorkspaceCwd string `json:"workspace_cwd"`
}

// PluginContext reads the context Herdr gives to plugin commands.
func PluginContext() Context {
	var c Context
	_ = json.Unmarshal([]byte(os.Getenv("HERDR_PLUGIN_CONTEXT_JSON")), &c)
	return c
}

// Dir is the focused folder, "" when unknown.
func (c Context) Dir() string {
	for _, d := range []string{c.PaneCwd, c.WorkspaceCwd} {
		if fi, err := os.Stat(d); d != "" && err == nil && fi.IsDir() {
			return d
		}
	}
	return ""
}

type pane struct {
	ID            string `json:"pane_id"`
	Workspace     string `json:"workspace_id"`
	Cwd           string
	ForegroundCwd string `json:"foreground_cwd"`
}

func (p pane) dir() string {
	if p.ForegroundCwd != "" {
		return p.ForegroundCwd
	}
	return p.Cwd
}

// Agent is a coding agent running in a pane.
type Agent struct {
	pane
	Kind    string `json:"agent"`
	Display string `json:"display_agent"`
	Name    string
	Status  string `json:"agent_status"`
}

var agentNames = map[string]string{"claude": "Claude Code", "claude-code": "Claude Code", "codex": "Codex", "gemini": "Gemini CLI"}

// Label names the agent and what it is doing: "Claude Code (working)".
func (a Agent) Label() string {
	s := a.Name
	if s == "" {
		s = a.Display
	}
	if s == "" {
		s = agentNames[a.Kind]
	}
	if s == "" {
		s = a.Kind
	}
	if s == "" {
		s = "agent"
	}
	switch a.Status {
	case "blocked":
		s += " (waiting for an answer)"
	case "", "unknown":
	default:
		s += " (" + a.Status + ")"
	}
	return s
}

// Agents lists the agents working in repo, the one in pane first first.
func (c *Client) Agents(repo, first string) ([]Agent, error) {
	var r struct{ Agents []Agent }
	if err := c.call(&r, "agent", "list"); err != nil {
		return nil, err
	}
	var out []Agent
	for _, a := range r.Agents {
		if !same(root(a.dir()), repo) {
			continue
		}
		if a.ID == first {
			out = append([]Agent{a}, out...)
		} else {
			out = append(out, a)
		}
	}
	return out, nil
}

// Prompt submits text to the agent in a pane. It does not wait for the work.
func (c *Client) Prompt(paneID, text string) error {
	err := c.call(nil, "agent", "prompt", paneID, text)
	var e *Error
	if errors.As(err, &e) && e.Code == "agent_blocked" {
		return errBlocked
	}
	return err
}

// Go focuses the workspace that has dir open, or opens one.
func (c *Client) Go(dir string) error {
	var r struct{ Panes []pane }
	if err := c.call(&r, "pane", "list"); err != nil {
		return err
	}
	if ws := workspaceFor(r.Panes, dir); ws != "" {
		return c.call(nil, "workspace", "focus", ws)
	}
	return c.call(nil, "workspace", "create", "--cwd", dir, "--label", filepath.Base(dir), "--focus")
}

// workspaceFor picks the workspace with a pane in dir itself, else one with a
// pane further inside the same repo.
func workspaceFor(panes []pane, dir string) string {
	inside := ""
	for _, p := range panes {
		if same(p.dir(), dir) {
			return p.Workspace
		}
		if inside == "" && same(root(p.dir()), dir) {
			inside = p.Workspace
		}
	}
	return inside
}

// OpenPane opens one of the plugin's panes: a popup, or a tab.
func (c *Client) OpenPane(entrypoint, place string) error {
	args := []string{"plugin", "pane", "open", "--plugin", PluginID, "--entrypoint", entrypoint}
	if place != "tab" { // the manifest's own placement is the popup
		return c.call(nil, args...)
	}
	if err := c.call(nil, append(args, "--placement", "tab", "--focus")...); err != nil {
		return err
	}
	// That focuses it for the session, not in the window that is looking.
	var r struct {
		Tabs []struct {
			ID      string `json:"tab_id"`
			Focused bool
		}
	}
	if err := c.call(&r, "tab", "list"); err != nil {
		return err
	}
	for _, t := range r.Tabs {
		if t.Focused {
			return c.call(nil, "tab", "focus", t.ID)
		}
	}
	return nil
}

// root is the repo dir is in, "" when it is in none.
func root(dir string) string {
	if dir == "" {
		return ""
	}
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if discover.IsRepo(d) {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

func same(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return a == b || resolved(a) == resolved(b)
}

func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}
