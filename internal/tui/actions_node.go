package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/plugins"
)

// JavaScript commands run in the installed Node (see package plugins). They
// join the palette like any action; their calls to hop.ask, hop.pick, and the
// rest arrive here and use hop's own prompts and status line.

const jsListBudget = 400 * time.Millisecond

type jsRun struct {
	job  int
	name string
	note string // last hop.notify text: the result shown at the end
	bad  bool   // that note was an error
	repo string
}

type (
	jsReadyMsg struct {
		host *plugins.Host
		node string
		errs []plugins.LoadError
		err  error
	}
	jsCallMsg struct {
		host *plugins.Host
		call plugins.Call
	}
	jsDoneMsg struct {
		run int
		err error
	}
	jsTermMsg struct {
		cid  int
		code int
	}
)

// startJS launches Node (when there are scripts) and waits for the commands.
func (m *model) startJS() tea.Cmd {
	if m.env.StartJS == nil {
		return nil
	}
	start := m.env.StartJS
	return func() tea.Msg {
		h, err := start()
		if err != nil {
			return jsReadyMsg{err: err}
		}
		node, errs, err := h.Ready(15 * time.Second)
		return jsReadyMsg{host: h, node: node, errs: errs, err: err}
	}
}

func listenJS(h *plugins.Host) tea.Cmd {
	return func() tea.Msg {
		c, ok := <-h.Calls()
		if !ok {
			return nil
		}
		return jsCallMsg{h, c}
	}
}

// jsContext describes the selection to a JS command.
func jsContext(c *actx) plugins.Context {
	m := c.m
	ctx := plugins.Context{Screen: "list", Repo: c.repo, Path: c.repo, Files: []plugins.File{}}
	switch c.screen {
	case onChanges, onLog:
		if c.screen == onLog {
			ctx.Screen = "log"
		} else {
			ctx.Screen = "changes"
		}
		if p := m.cursorPath(); p != "" {
			ctx.File = p
			if _, n := m.cursorText(); n > 0 {
				ctx.Line = n
			}
		}
		if c.hasRow && c.row.sec == secHistory && !c.row.base && !c.row.more {
			cm := c.row.commit
			ctx.Commit = &plugins.Commit{Hash: cm.Hash, Subject: cm.Subject, Author: cm.Author, When: cm.When}
		}
	case onFiles, onSearch:
		if c.screen == onSearch {
			ctx.Screen = "search"
		} else {
			ctx.Screen = "files"
		}
		if m.viewRoot != "" {
			ctx.Path = m.viewRoot
		}
		if m.pv.relPath != "" {
			ctx.File = m.pv.relPath
			if m.pv.doc != nil {
				if n := m.pv.doc.LineAt(m.pv.cur); n > 0 {
					ctx.Line = n
				}
			}
		}
	}
	if c.hasPlace {
		ctx.Path = c.place.Path
	}
	if c.hasWS {
		ctx.Folder = c.ws.Path
		ctx.Repos = m.wsRepos(c.ws.Path)
	}
	if st := c.st; st != nil {
		ctx.Branch, ctx.Upstream, ctx.Ahead, ctx.Behind = st.Branch, st.Upstream, st.Ahead, st.Behind
		for _, f := range st.Files {
			code := string([]byte{f.X, f.Y})
			if f.Untrack {
				code = "??"
			}
			ctx.Files = append(ctx.Files, plugins.File{Path: f.Path, Status: code, Staged: !f.Untrack && f.X != '.', Untracked: f.Untrack})
		}
	}
	return ctx
}

// jsActions asks Node which JS commands apply right now.
func (m *model) jsActions(c *actx) []action {
	if m.js == nil {
		return nil
	}
	ctx := jsContext(c)
	cmds, _, err := m.js.List(ctx, jsListBudget)
	if err != nil {
		return nil
	}
	var out []action
	for _, jc := range cmds {
		jc := jc
		a := action{cat: jc.Category, key: jc.Key, name: named(jc.Name), on: onAny,
			run: func(c *actx) tea.Cmd { return m.runJS(jc, ctx) }}
		switch jc.Where {
		case "folder", "each":
			a.on = onList
			if !c.hasWS {
				continue
			}
		case "repo":
			if c.repo == "" {
				continue
			}
		}
		if q := jc.Confirm; q != "" {
			a.confirm = func(*actx) string { return q }
		}
		out = append(out, a)
	}
	return out
}

func (m *model) runJS(jc plugins.Command, ctx plugins.Context) tea.Cmd {
	h := m.js
	run := h.NewRun()
	label := jc.Name
	if ctx.Repo != "" {
		label += "  " + filepath.Base(ctx.Repo)
	}
	j, spin := m.startJob(label, 1)
	m.jsRuns[run] = &jsRun{job: j.id, name: jc.Name, repo: ctx.Repo}
	if jc.Output == "silent" {
		m.jsRuns[run].note = " "
	}
	return tea.Batch(spin, func() tea.Msg { return jsDoneMsg{run, h.Run(run, jc.ID, ctx)} })
}

func (m *model) finishJS(d jsDoneMsg) tea.Cmd {
	r := m.jsRuns[d.run]
	if r == nil {
		return nil
	}
	delete(m.jsRuns, d.run)
	var end tea.Cmd
	switch {
	case d.err != nil:
		end = m.endJob(r.job, d.err.Error(), true)
	case strings.TrimSpace(r.note) != "":
		end = m.endJob(r.job, r.note, r.bad)
	default:
		if j := m.findJob(r.job); j != nil && j.failed > 0 {
			head := fmt.Sprintf("%s: %d ok", r.name, j.done)
			detail := formatFailures(j.failures, 2)
			res := fmt.Sprintf("%s · %d failed", head, j.failed)
			if detail != "" {
				res += " (" + detail + ")"
			}
			failedAt := 0
			if j.done > 0 {
				failedAt = len(head)
			}
			end = m.endJobResult(r.job, res, true, failedAt)
		} else {
			end = m.endJob(r.job, r.name+" done", false)
		}
	}
	if r.repo != "" {
		return tea.Batch(end, m.refreshRepo(r.repo))
	}
	return end
}

// stopJS cancels running JS commands; it reports whether any were running.
func (m *model) stopJS() bool {
	if m.js == nil || len(m.jsRuns) == 0 {
		return false
	}
	for run := range m.jsRuns {
		m.js.Cancel(run)
	}
	m.flash = "stopping…"
	return true
}

// handleJSCall answers hop.ask, hop.pick, and the other calls from a command.
// Calls that need the prompt or palette wait while one is open.
func (m *model) handleJSCall(c plugins.Call) tea.Cmd {
	h := m.js
	reply := func(v any) { h.Reply(c.CID, v) }
	var p struct {
		Title, Initial, Hint, Question, Text, Target, Path, Repo, Label, Cwd string
		ErrorItem, ErrorMsg                                                  string
		Line, Done, Total, Failed                                            int
		Error                                                                bool
		Cmd                                                                  []string
		Items                                                                []struct {
			Label, Description string
			Value              json.RawMessage
		}
	}
	_ = json.Unmarshal(c.Params, &p)
	needsUI := c.Method == "ask" || c.Method == "confirm" || c.Method == "pick"
	if needsUI && (m.prompt.active || m.pal.open) {
		m.jsQueue = append(m.jsQueue, c)
		return nil
	}
	run := m.jsRuns[c.Run]
	switch c.Method {
	case "ask":
		m.ask(p.Title, strings.TrimSpace(p.Hint+"  enter ok · esc cancel"), p.Initial, func(m *model, v string) (tea.Model, tea.Cmd) {
			reply(v)
			return m, m.nextJSCall()
		})
		m.prompt.cancel = func(m *model) (tea.Model, tea.Cmd) {
			reply(nil)
			return m, m.nextJSCall()
		}
	case "confirm":
		m.confirm(p.Question, func(m *model) (tea.Model, tea.Cmd) {
			reply(true)
			return m, m.nextJSCall()
		})
		m.prompt.cancel = func(m *model) (tea.Model, tea.Cmd) {
			reply(false)
			return m, m.nextJSCall()
		}
	case "pick":
		var cs []command
		for _, it := range p.Items {
			it := it
			name := it.Label
			if it.Description != "" {
				name += "  " + sDim.Render(it.Description)
			}
			cs = append(cs, command{name: name, run: func(m *model) (tea.Model, tea.Cmd) {
				reply(it.Value)
				return m, m.nextJSCall()
			}})
		}
		m.openPicker(p.Title, cs)
		m.pal.onCancel = func(m *model) (tea.Model, tea.Cmd) {
			reply(nil)
			return m, m.nextJSCall()
		}
	case "notify":
		if run != nil {
			run.note, run.bad = p.Text, p.Error
			if j := m.findJob(run.job); j != nil {
				j.label = run.name + " · " + p.Text
			}
		} else {
			m.resultText, m.resultFailed = p.Text, p.Error
		}
		reply(nil)
	case "progress":
		if run != nil {
			if j := m.findJob(run.job); j != nil {
				j.total, j.done, j.failed = max(1, p.Total), max(0, p.Done-p.Failed), p.Failed
				if p.Label != "" {
					j.label = p.Label
				}
				if p.ErrorMsg != "" {
					name := filepath.Base(p.ErrorItem)
					if name == "" || name == "." {
						name = p.ErrorItem
					}
					j.failures = append(j.failures, repoFailure{repo: p.ErrorItem, name: name, err: p.ErrorMsg})
					if j.err == "" {
						j.err = name + ": " + p.ErrorMsg
					}
				}
			}
		}
		reply(nil)
	case "open":
		if err := git.OpenURL(p.Target); err != nil {
			m.flash = err.Error()
		}
		reply(nil)
	case "copy":
		cmd := m.copy(p.Text)
		reply(nil)
		return cmd
	case "edit":
		reply(nil)
		return m.edit(filepath.Dir(p.Path), filepath.Base(p.Path), p.Line)
	case "refresh":
		repo := p.Repo
		if repo == "" && run != nil {
			repo = run.repo
		}
		reply(nil)
		if repo != "" {
			return m.refreshRepo(repo)
		}
		return m.refreshNow(true)
	case "cd":
		reply(nil)
		_, cmd := m.choose(p.Path)
		return cmd
	case "terminal":
		if len(p.Cmd) == 0 {
			reply(map[string]int{"code": -1})
			return nil
		}
		cmd := exec.Command(p.Cmd[0], p.Cmd[1:]...)
		cmd.Dir = p.Cwd
		if cmd.Dir == "" && run != nil {
			cmd.Dir = run.repo
		}
		cid := c.CID
		return tea.ExecProcess(cmd, func(err error) tea.Msg {
			code := 0
			if err != nil {
				code = 1
				var ee *exec.ExitError
				if errors.As(err, &ee) {
					code = ee.ExitCode()
				}
			}
			return jsTermMsg{cid, code}
		})
	default:
		reply(nil)
		m.flash = fmt.Sprintf("unknown hop.%s()", c.Method)
	}
	return nil
}

// nextJSCall handles a call that waited for the prompt or palette.
func (m *model) nextJSCall() tea.Cmd {
	if len(m.jsQueue) == 0 || m.prompt.active || m.pal.open {
		return nil
	}
	c := m.jsQueue[0]
	m.jsQueue = m.jsQueue[1:]
	return m.handleJSCall(c)
}

// reloadJS restarts Node so edited command files take effect.
func (m *model) reloadJS() tea.Cmd {
	if m.js != nil {
		m.js.Close()
		m.js = nil
	}
	m.jsRuns = map[int]*jsRun{}
	m.flash = "reloading commands…"
	return m.startJS()
}
