package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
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

	id    string
	repos []string // target "each"
	hook  bool     // started by an event: no job
	quiet bool     // what it starts causes no events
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
	m.jsStarting = true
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
		ctx.Path = c.place.Folder()
	}
	if c.hasWS {
		ctx.Folder = c.ws.Folder()
		ctx.Repos = m.wsRepos(c.ws.Path)
	}
	addStatus(&ctx, c.st)
	return ctx
}

// context is the selection as commands see it.
func (c *actx) context() plugins.Context {
	if c.ctx == nil {
		ctx := jsContext(c)
		c.ctx = &ctx
	}
	return *c.ctx
}

// contextFor describes one repo, whatever is selected.
func (m *model) contextFor(repo string) plugins.Context {
	ctx := plugins.Context{Screen: m.screenNow().names()[0], Repo: repo, Path: repo, Files: []plugins.File{}}
	if rs := m.states[repo]; rs != nil && rs.loaded && rs.st.Err == nil {
		addStatus(&ctx, &rs.st)
	}
	return ctx
}

func addStatus(ctx *plugins.Context, st *git.Status) {
	if st == nil {
		return
	}
	ctx.Branch, ctx.Upstream, ctx.Ahead, ctx.Behind = st.Branch, st.Upstream, st.Ahead, st.Behind
	for _, f := range st.Files {
		code := string([]byte{f.X, f.Y})
		if f.Untrack {
			code = "??"
		}
		ctx.Files = append(ctx.Files, plugins.File{Path: f.Path, Status: code, Staged: !f.Untrack && f.X != '.', Untracked: f.Untrack})
	}
}

// jsActions asks Node which JS commands apply right now.
func (m *model) jsActions(c *actx) []action {
	if m.js == nil {
		return nil
	}
	cmds, errs, err := m.js.List(c.context(), jsListBudget)
	if err != nil {
		return nil
	}
	for _, e := range errs { // say each once, not at every key
		if !m.jsSaid[e.String()] {
			m.jsSaid[e.String()] = true
			m.flash = "commands: " + plainText(e.String())
		}
	}
	var out []action
	for _, jc := range cmds {
		out = append(out, m.userAction(jc.Command, func(c *actx) tea.Cmd { return m.runJS(jc, c) }))
	}
	return out
}

func (m *model) runJS(jc plugins.Command, c *actx) tea.Cmd {
	h, ctx := m.js, c.context()
	run := h.NewRun()
	r := &jsRun{id: jc.ID, name: fillNames(jc.Name, ctx), repo: ctx.Repo, quiet: m.quiet}
	label := r.name
	var each []plugins.Context
	switch {
	case jc.Target == "each":
		r.repo, r.repos = "", ctx.Repos
		for _, repo := range ctx.Repos {
			one := m.contextFor(repo)
			one.Folder = ctx.Folder
			each = append(each, one)
		}
	case ctx.Repo != "":
		label += "  " + filepath.Base(ctx.Repo)
	}
	j, spin := m.startJob(label, 1)
	r.job = j.id
	if jc.Output == "silent" {
		r.note = " "
	}
	m.jsRuns[run] = r
	return tea.Batch(spin, func() tea.Msg { return jsDoneMsg{run, h.Run(run, jc.ID, ctx, each...)} })
}

func (m *model) finishJS(d jsDoneMsg) tea.Cmd {
	r := m.jsRuns[d.run]
	if r == nil {
		return nil
	}
	delete(m.jsRuns, d.run)
	if r.hook {
		if d.err != nil {
			m.flash = r.name + ": " + d.err.Error()
		} else if strings.TrimSpace(r.note) != "" {
			m.flash = r.note
		}
		return nil
	}
	m.commandDone(r.id, r.repo, d.err, r.quiet)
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
	for _, repo := range r.repos {
		end = tea.Batch(end, m.requestStatus(repo, true))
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
		ID                                                                   string
		Line, Done, Total, Failed                                            int
		Error                                                                bool
		Cmd                                                                  []string
		Items                                                                []struct {
			Label, Description string
			Value              json.RawMessage
		}
	}
	_ = json.Unmarshal(c.Params, &p)
	needsUI := slices.Contains([]string{"ask", "confirm", "pick", "run", "trash"}, c.Method)
	if needsUI && (m.prompt.active || m.comp.active || m.pal.open) {
		m.jsQueue = append(m.jsQueue, c)
		return nil
	}
	run := m.jsRuns[c.Run]
	switch c.Method {
	case "ask":
		m.ask(p.Title, strings.TrimSpace(p.Hint+"  enter ok · esc cancel"), p.Initial, func(m *model, v string) (tea.Model, tea.Cmd) {
			reply(v)
			return m, nil
		})
		m.prompt.cancel = func(m *model) (tea.Model, tea.Cmd) {
			reply(nil)
			return m, nil
		}
	case "confirm":
		m.confirm(p.Question, func(m *model) (tea.Model, tea.Cmd) {
			reply(true)
			return m, nil
		})
		m.prompt.cancel = func(m *model) (tea.Model, tea.Cmd) {
			reply(false)
			return m, nil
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
				return m, nil
			}})
		}
		m.openPicker(p.Title, cs)
		m.pal.onCancel = func(m *model) (tea.Model, tea.Cmd) {
			reply(nil)
			return m, nil
		}
	case "run":
		quiet := run != nil && run.quiet
		cmd, err := m.runByID(p.ID, quiet)
		if err != nil {
			h.ReplyError(c.CID, err.Error())
			return nil
		}
		reply(nil)
		return cmd
	case "places":
		reply(m.placeList())
	case "rescan":
		if m.env.Rescan == nil {
			h.ReplyError(c.CID, "scanning is not available")
			return nil
		}
		m.onScan = append(m.onScan, func(n int) { reply(n) })
		return m.rescan()
	case "trash":
		pl, ok := m.ix.Get(filepath.Clean(p.Path))
		if !ok || pl.Kind == place.Unit {
			h.ReplyError(c.CID, p.Path+" is not a repo or folder in Places")
			return nil
		}
		m.confirm(m.trashQuestion(pl), func(m *model) (tea.Model, tea.Cmd) {
			return m, m.trash(pl, func(err error) {
				if err != nil {
					h.ReplyError(c.CID, err.Error())
					return
				}
				reply(true)
			})
		})
		m.prompt.cancel = func(m *model) (tea.Model, tea.Cmd) {
			reply(false)
			return m, nil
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

// runByID starts the action hop.run names, asking its questions.
func (m *model) runByID(id string, quiet bool) (tea.Cmd, error) {
	c := m.context()
	known := config.IsBuiltin(id)
	for _, withJS := range []bool{false, true} {
		for _, a := range m.actions(c, withJS) {
			if a.id != id {
				continue
			}
			known = true
			if a.applies(c) {
				was := m.quiet
				m.quiet = quiet
				cmd := m.execute(a, c)
				m.quiet = was
				return cmd, nil
			}
		}
		if known {
			break
		}
	}
	if known {
		return nil, fmt.Errorf("%s does not apply here", id)
	}
	return nil, fmt.Errorf("no action %q", id)
}

// placeList is hop.places().
func (m *model) placeList() []map[string]any {
	out := []map[string]any{}
	for _, p := range m.ix.Places {
		x := map[string]any{"path": p.Path, "name": p.Name, "kind": p.Kind, "pinned": m.pinned(p.Path)}
		if p.Parent != "" {
			x["parent"] = p.Parent
		}
		if rs := m.states[p.Path]; p.Kind == place.Repo && rs != nil && rs.loaded && rs.st.Err == nil {
			x["branch"], x["changed"] = rs.st.Branch, len(rs.st.Files)
		}
		out = append(out, x)
	}
	return out
}

// nextJSCall handles a call that waited for the prompt or palette.
func (m *model) nextJSCall() tea.Cmd {
	if len(m.jsQueue) == 0 || m.prompt.active || m.comp.active || m.pal.open {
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
	for _, r := range m.jsRuns { // their answers went with the old Node
		m.endJob(r.job, "", false)
	}
	m.jsRuns = map[int]*jsRun{}
	m.jsQueue, m.jsSaid = nil, map[string]bool{}
	m.flash = "reloading commands…"
	return m.startJS()
}
