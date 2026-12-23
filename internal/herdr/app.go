package herdr

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// App is the Herdr desktop app around hop. The app (herdr-app) arranges spaces
// and tabs; its core (hc) runs the terminals.
type App struct {
	run func(prog string, args ...string) ([]byte, error)
}

// sendTimeout is longer: hc waits while the person is typing to the agent.
const sendTimeout = 30 * time.Second

// NewApp talks to the app whose folder is home ("" is the usual one).
func NewApp(home string) *App {
	return &App{run: func(prog string, args ...string) ([]byte, error) {
		limit := timeout
		if prog == "hc" && args[0] == "send" {
			limit = sendTimeout
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		cmd := exec.CommandContext(ctx, program(prog), args...)
		if home != "" {
			cmd.Env = append(os.Environ(), "HERDR_APP_HOME="+home)
		}
		return output(ctx, cmd)
	}}
}

// program finds one of Herdr's programs, also when PATH lacks the folder
// Herdr installs them in.
func program(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if h, err := os.UserHomeDir(); err == nil {
		if p, err := exec.LookPath(filepath.Join(h, ".local", "bin", name)); err == nil {
			return p
		}
	}
	return name
}

func (a *App) call(v any, prog string, args ...string) error {
	out, err := a.run(prog, args...)
	if err != nil {
		var r struct{ Error json.RawMessage }
		if json.Unmarshal(out, &r) == nil && len(r.Error) > 0 {
			var e struct{ Kind, Message string }
			if json.Unmarshal(r.Error, &e) == nil && e.Message != "" {
				return &Error{Code: e.Kind, Message: e.Message}
			}
			var s string
			if json.Unmarshal(r.Error, &s) == nil {
				return errors.New("herdr: " + s)
			}
		}
		if s := strings.TrimSpace(string(out)); s != "" {
			return errors.New("herdr: " + s)
		}
		return err
	}
	if v == nil {
		return nil
	}
	return json.Unmarshal(out, v)
}

type terminal struct {
	Address string
	Kind    string `json:"agent"`
	Cwd     string
	Status  string
}

func (a *App) terminals() ([]terminal, error) {
	var r struct{ Terminals []terminal }
	err := a.call(&r, "hc", "ls", "--json")
	return r.Terminals, err
}

// Dir is the folder of the program in a terminal, "" when unknown. An agent's
// can differ from that of the shell it was started in.
func (a *App) Dir(address string) string {
	var t struct {
		Cwd        string
		Foreground struct{ Cwd string }
	}
	if address == "" || strings.Contains(address, "/") || a.call(&t, "hc", "get", address, "--json") != nil {
		return "" // "machine/t7" is on another computer
	}
	if t.Foreground.Cwd != "" {
		return t.Foreground.Cwd
	}
	return t.Cwd
}

// Agents lists the agents working in repo, the one in terminal first first.
func (a *App) Agents(repo, first string) ([]Agent, error) {
	ts, err := a.terminals()
	if err != nil {
		return nil, err
	}
	dirs := make([]string, len(ts))
	var wg sync.WaitGroup
	for i, t := range ts {
		if t.Status == "" { // a shell or another program
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			dirs[i] = a.Dir(t.Address)
		}()
	}
	wg.Wait()
	var out []Agent
	for i, t := range ts {
		if !same(root(dirs[i]), repo) {
			continue
		}
		ag := Agent{pane: pane{ID: t.Address, Cwd: dirs[i]}, Kind: t.Kind, Status: t.Status}
		if t.Address == first {
			out = append([]Agent{ag}, out...)
		} else {
			out = append(out, ag)
		}
	}
	return out, nil
}

// Prompt submits text to the agent in a terminal.
func (a *App) Prompt(address, text string) error {
	err := a.call(nil, "hc", "send", "--json", address, "--", text)
	var e *Error
	if errors.As(err, &e) && strings.Contains(e.Code, "blocked") {
		return errBlocked
	}
	return err
}

// Go shows the space that has dir open, or opens one.
func (a *App) Go(dir string) error {
	ts, err := a.terminals()
	if err != nil {
		return err
	}
	cwd := map[string]string{}
	for _, t := range ts {
		cwd[t.Address] = t.Cwd
	}
	var r struct {
		Spaces []struct {
			ID      string
			Machine *string
			Tabs    []struct {
				ID        string
				Terminals []struct{ Terminal string }
			}
		}
	}
	if err := a.call(&r, "herdr-app", "ls"); err != nil {
		return err
	}
	var panes []pane
	tab := map[string]string{}
	for _, s := range r.Spaces {
		if s.Machine != nil {
			continue
		}
		for _, t := range s.Tabs {
			tab[t.ID] = s.ID
			for _, x := range t.Terminals {
				panes = append(panes, pane{Workspace: t.ID, Cwd: cwd[x.Terminal]})
			}
		}
	}
	if t := workspaceFor(panes, dir); t != "" {
		return errors.Join(
			a.call(nil, "herdr-app", "do", "space.select", "--id", tab[t]),
			a.call(nil, "herdr-app", "do", "tab.select", "--id", t))
	}
	return a.call(nil, "herdr-app", "do", "space.new", "--folder", dir)
}

// Start runs argv in a terminal of its own, for the mod to show, and returns
// its address. place is dialog or tab.
func (a *App) Start(place, dir string, argv ...string) (string, error) {
	args := []string{"run", "--bg", "--rm", "--no-parent", "--no-notify", "--label", "hop=" + place, "--json"}
	if dir != "" {
		args = append(args, "--cwd", dir)
	}
	var t terminal
	if err := a.call(&t, "hc", append(append(args, "--"), argv...)...); err != nil {
		return "", err
	}
	if t.Address == "" {
		return "", errors.New("herdr did not start a terminal")
	}
	return t.Address, nil
}

//go:embed mod.js
var modJS string

// WriteMods puts hop's mods in the app's folder and returns their paths.
func WriteMods(home, hop string) ([]string, error) {
	bin, err := json.Marshal(hop)
	if err != nil {
		return nil, err
	}
	var wrote []string
	for _, m := range []struct{ name, action, place, title string }{
		{"hop-go", "go", "dialog", "hop: go to a repo"},
		{"hop-here", "here", "dialog", "hop: open this folder"},
		{"hop-here-tab", "here", "tab", "hop: open this folder in a tab"},
		{"hop-review", "review", "dialog", "hop: review this repo's changes"},
		{"hop-review-tab", "review", "tab", "hop: review this repo's changes in a tab"},
	} {
		dir := filepath.Join(home, "mods", m.name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return wrote, err
		}
		js := strings.NewReplacer(`"{hop}"`, string(bin), "{action}", m.action, "{place}", m.place).Replace(modJS)
		conf, err := json.MarshalIndent(map[string]any{
			"place":   "none",
			"title":   m.title,
			"overlay": map[string]any{"kind": "window", "width": 2, "height": 2, "frame": "none"},
			"palette": []any{map[string]any{"title": m.title, "command": "mod.open", "args": map[string]string{"name": m.name}, "group": "hop"}},
		}, "", "  ")
		if err != nil {
			return wrote, err
		}
		if err := errors.Join(
			os.WriteFile(filepath.Join(dir, "main.js"), []byte(js), 0o644),
			os.WriteFile(filepath.Join(dir, "mod.json"), append(conf, '\n'), 0o644)); err != nil {
			return wrote, err
		}
		wrote = append(wrote, dir)
	}
	return wrote, nil
}

// AppHome is the app's folder.
func AppHome() (string, error) {
	if h := os.Getenv("HERDR_APP_HOME"); h != "" {
		return h, nil
	}
	h, err := os.UserHomeDir()
	return filepath.Join(h, ".config", "herdr-app"), err
}
