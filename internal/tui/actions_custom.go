package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/plugins"
	"github.com/liliumapps/hop/internal/views"
)

// Custom commands from config.toml ([[command]]) are actions like the
// built-in ones: they show in the palette under their category, can ask
// first, and run as status-line jobs. The command gets the current context in
// HOP_* environment variables, so a script in any language can use it.

const customTimeout = 10 * time.Minute

type customMsg struct {
	id    string
	quiet bool
	job   int
	repo  string
	name  string
	out   string
	err   error
}

func (m *model) customActions() []action {
	var out []action
	for _, cc := range m.env.Commands {
		out = append(out, m.userAction(cc, func(c *actx) tea.Cmd { return m.runCustom(c, cc) }))
	}
	return out
}

// userAction makes an action of a command from config.toml, .hop.toml, or a
// script; run is what differs between them.
func (m *model) userAction(cc config.Command, run func(c *actx) tea.Cmd) action {
	cc.Fill("custom")
	a := action{id: cc.ID, tier: tierUser, cat: cc.Category, key: cc.Key, on: screensOf(cc.On), warn: cc.Confirm != "", run: run,
		name: func(c *actx) string { return fillNames(cc.Name, c.context()) }}
	if cc.Target == "folder" || cc.Target == "each" {
		a.on &= onList
	}
	a.when = func(c *actx) bool {
		switch {
		case cc.Target == "repo" && c.repo == "":
			return false
		case (cc.Target == "folder" || cc.Target == "each") && !c.hasWS:
			return false
		}
		return m.matches(cc.When, c.context())
	}
	if cc.Suggest {
		a.suggest = func(*actx) bool { return true }
	}
	if cc.Confirm != "" {
		a.confirm = func(c *actx) string { return fillNames(cc.Confirm, c.context()) }
	}
	return a
}

// fillNames puts the context into a name or question.
func fillNames(s string, ctx plugins.Context) string {
	if !strings.Contains(s, "{") {
		return s
	}
	base := func(p string) string {
		if p == "" {
			return ""
		}
		return filepath.Base(p)
	}
	line, commit := "", ""
	if ctx.Line > 0 {
		line = strconv.Itoa(ctx.Line)
	}
	if ctx.Commit != nil {
		commit = ctx.Commit.Hash
	}
	return plainText(strings.NewReplacer("{repo}", base(ctx.Repo), "{branch}", ctx.Branch, "{folder}", base(ctx.Folder),
		"{path}", tildify(ctx.Path), "{file}", ctx.File, "{line}", line, "{commit}", commit).Replace(s))
}

// matches checks a command's or hook's conditions.
func (m *model) matches(w *config.When, ctx plugins.Context) bool {
	if w == nil {
		return true
	}
	root := ctx.Repo
	if root == "" {
		root = ctx.Path
	}
	if len(w.Repos) > 0 && !views.MatchesRepo(root, w.Repos) {
		return false
	}
	if len(w.Files) > 0 && !slices.ContainsFunc(w.Files, func(g string) bool {
		found, _ := filepath.Glob(filepath.Join(escapeGlob(root), g))
		return len(found) > 0
	}) {
		return false
	}
	if len(w.Branch) > 0 && !slices.ContainsFunc(w.Branch, func(g string) bool { return views.MatchesGlob(g, ctx.Branch) }) {
		return false
	}
	if w.Dirty != nil {
		rs := m.states[ctx.Repo]
		if rs == nil || !rs.loaded || rs.st.Err != nil || rs.st.Dirty() != *w.Dirty {
			return false
		}
	}
	return true
}

var globChars = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`)

// escapeGlob keeps a folder's own name from acting as a pattern.
func escapeGlob(p string) string { return globChars.Replace(p) }

// customDir is where a custom command runs.
func customDir(c *actx, cc config.Command) string {
	switch {
	case cc.Target == "folder":
		return c.ws.Folder()
	case c.repo != "":
		return c.repo
	case c.screen != onList && c.m.viewRoot != "":
		return c.m.viewRoot
	case c.hasPlace:
		return c.place.Folder()
	}
	return c.m.env.Cwd
}

func (m *model) runCustom(c *actx, cc config.Command) tea.Cmd {
	if cc.Target == "each" {
		// The contexts are made here, as the workers must not read m.
		envs := make(map[string][]string)
		for _, r := range m.wsRepos(c.ws.Path) {
			ctx := m.contextFor(r)
			ctx.Folder = c.ws.Folder()
			envs[r] = shellEnv(ctx)
		}
		cmd := m.forAll(c.ws.Path, cc.Name, cc.Name+":", false, func(ctx context.Context, repo string) error {
			_, err := runShell(ctx, cc.Run, repo, envs[repo])
			return err
		})
		m.jobs[len(m.jobs)-1].command = cc.ID
		return cmd
	}
	dir := customDir(c, cc)
	env, quiet := shellEnv(c.context()), m.quiet
	name := fillNames(cc.Name, c.context())
	if cc.Output == "terminal" {
		cmd := exec.Command("sh", "-c", cc.Run)
		cmd.Dir, cmd.Env = dir, env
		repo := c.repo
		return tea.ExecProcess(cmd, func(err error) tea.Msg { return customMsg{repo: repo, id: cc.ID, quiet: quiet, name: name, err: err} })
	}
	j, spin := m.startJob(name+"  "+filepath.Base(dir), 1)
	id, repo, silent := j.id, c.repo, cc.Output == "silent"
	return tea.Batch(spin, func() tea.Msg {
		out, err := runShell(context.Background(), cc.Run, dir, env)
		if silent {
			out = ""
		}
		return customMsg{job: id, repo: repo, id: cc.ID, quiet: quiet, name: name, out: out, err: err}
	})
}

func shellEnv(ctx plugins.Context) []string { return append(os.Environ(), ctx.Env()...) }

func (m *model) commandDone(id, repo string, err error, quiet bool) {
	if !quiet {
		m.emit(plugins.Event{Name: "command.done", Repo: repo, Command: id, OK: err == nil})
	}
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
	m.commandDone(r.id, r.repo, r.err, r.quiet)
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
