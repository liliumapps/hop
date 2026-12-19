package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
)

// Custom commands from config.toml ([[command]]) are actions like the
// built-in ones: they show in the palette under their category, can ask
// first, and run as status-line jobs. The command gets the current context in
// HOP_* environment variables, so a script in any language can use it.

const customTimeout = 10 * time.Minute

type customMsg struct {
	job  int
	repo string
	name string
	out  string
	err  error
}

func (m *model) customActions() []action {
	var out []action
	for _, cc := range m.env.Commands {
		cc := cc
		cat := cc.Category
		if cat == "" {
			cat = "Custom"
		}
		a := action{cat: cat, key: cc.Key, name: named(cc.Name), run: func(c *actx) tea.Cmd { return m.runCustom(c, cc) }}
		switch cc.Where {
		case "folder", "each":
			a.on = onList
			a.when = func(c *actx) bool { return c.hasWS }
		case "any":
			a.on = onAny
		default: // repo
			a.on = onAny
			a.when = hasRepo
		}
		if q := cc.Confirm; q != "" {
			a.confirm = func(*actx) string { return q }
		}
		out = append(out, a)
	}
	return out
}

// customEnv describes the context to the command.
func customEnv(c *actx, repo string) []string {
	m := c.m
	env := os.Environ()
	set := func(k, v string) { env = append(env, k+"="+v) }
	screen := "list"
	switch c.screen {
	case onChanges:
		screen = "changes"
	case onLog:
		screen = "log"
	case onFiles:
		screen = "files"
	case onSearch:
		screen = "search"
	}
	set("HOP_SCREEN", screen)
	set("HOP_REPO", repo)
	path := repo
	if c.screen != onList && m.viewRoot != "" {
		path = m.viewRoot
	} else if c.hasPlace {
		path = c.place.Path
	}
	set("HOP_PATH", path)
	if c.hasWS {
		set("HOP_FOLDER", c.ws.Path)
	}
	if rs := m.states[repo]; rs != nil && rs.loaded {
		set("HOP_BRANCH", rs.st.Branch)
	}
	switch c.screen {
	case onChanges, onLog:
		if p := m.cursorPath(); p != "" {
			set("HOP_FILE", p)
			if _, n := m.cursorText(); n > 0 {
				set("HOP_LINE", strconv.Itoa(n))
			}
		}
		if c.hasRow && c.row.sec == secHistory && !c.row.base && !c.row.more {
			set("HOP_COMMIT", c.row.commit.Hash)
		}
	case onFiles, onSearch:
		if m.pv.relPath != "" {
			set("HOP_FILE", m.pv.relPath)
			if m.pv.doc != nil {
				if n := m.pv.doc.LineAt(m.pv.cur); n > 0 {
					set("HOP_LINE", strconv.Itoa(n))
				}
			}
		}
	}
	return env
}

// dirFor is where a custom command runs.
func customDir(c *actx, cc config.Command) string {
	switch {
	case cc.Where == "folder":
		return c.ws.Path
	case c.repo != "":
		return c.repo
	case c.screen != onList && c.m.viewRoot != "":
		return c.m.viewRoot
	case c.hasPlace:
		return c.place.Path
	}
	return c.m.env.Cwd
}

func (m *model) runCustom(c *actx, cc config.Command) tea.Cmd {
	if cc.Where == "each" {
		// Snapshot per-repo environments on the main goroutine so worker
		// goroutines never race with Bubble Tea mutating m.states.
		envs := make(map[string][]string)
		for _, r := range m.wsRepos(c.ws.Path) {
			envs[r] = customEnv(c, r)
		}
		return m.forAll(c.ws.Path, cc.Name, cc.Name+":", false, func(ctx context.Context, repo string) error {
			_, err := runShell(ctx, cc.Run, repo, envs[repo])
			return err
		})
	}
	dir := customDir(c, cc)
	env := customEnv(c, c.repo)
	if cc.Output == "terminal" {
		cmd := exec.Command("sh", "-c", cc.Run)
		cmd.Dir, cmd.Env = dir, env
		repo := c.repo
		return tea.ExecProcess(cmd, func(err error) tea.Msg { return customMsg{repo: repo, name: cc.Name, err: err} })
	}
	j, spin := m.startJob(cc.Name+"  "+filepath.Base(dir), 1)
	id, repo, silent := j.id, c.repo, cc.Output == "silent"
	return tea.Batch(spin, func() tea.Msg {
		out, err := runShell(context.Background(), cc.Run, dir, env)
		if silent {
			out = ""
		}
		return customMsg{job: id, repo: repo, name: cc.Name, out: out, err: err}
	})
}

// runShell runs line with sh -c in dir and returns its output's last line.
func runShell(ctx context.Context, line, dir string, env []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, customTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", line)
	cmd.Dir, cmd.Env = dir, env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	last := lastNonEmpty(out.String())
	if err != nil && last != "" {
		return last, fmt.Errorf("%s", last)
	}
	return last, err
}

func lastNonEmpty(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			if len(l) > 160 {
				l = l[:160] + "…"
			}
			return l
		}
	}
	return ""
}

// finishCustom shows the result and refreshes the repo the command ran on.
func (m *model) finishCustom(r customMsg) tea.Cmd {
	var end tea.Cmd
	switch {
	case r.job == 0 && r.err != nil:
		m.flash = r.name + " failed: " + r.err.Error()
	case r.job == 0:
	case r.err != nil:
		end = m.endJob(r.job, r.name+" failed: "+r.err.Error(), true)
	case r.out != "":
		end = m.endJob(r.job, r.out, false)
	default:
		end = m.endJob(r.job, r.name+" done", false)
	}
	if r.repo == "" {
		return end
	}
	return tea.Batch(end, m.refreshRepo(r.repo))
}
