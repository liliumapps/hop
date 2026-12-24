package tui

import (
	"context"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
)

// Actions are the palette's commands. Each one is a self-contained entry in a
// registry: where it applies, how it is named, whether it asks first, and what
// it does. Adding a command is one register call in the actions_*.go file of
// its category; custom commands from config.toml become actions too.

// screen is where an action applies.
type screen uint8

const (
	onList    screen = 1 << iota // the list (global, scoped, or a folder)
	onChanges                    // a repo's working tree changes view
	onLog                        // a repo's commit history & base diff view
	onFiles                      // file tree / focused file view + rich preview
	onSearch                     // persistent split-pane grep + live preview
	onDiff    = onChanges | onLog
	onRepo    = onChanges | onLog | onFiles | onSearch
	onBoth    = onList | onChanges
	onAny     = onList | onRepo
)

// actx is what an action sees when the palette opens.
type actx struct {
	m      *model
	screen screen

	place    place.Place // list: the selected place
	hasPlace bool

	repo string      // the repo the action targets ("" when none)
	st   *git.Status // its status, when loaded
	gi   *repoGit    // its history and stashes (changes view)

	row    fileRow // changes: the selected sidebar row
	hasRow bool

	ws    place.Place // the workspace folder: opened folder, else selected folder
	hasWS bool

	ctx *plugins.Context // for custom commands, made on first use

	op *string // the repo's operation in progress, read on first use
}

// inProgress names the merge, rebase, cherry-pick, or revert the repo is in
// the middle of ("" when none). It reads git once per palette.
func (c *actx) inProgress() string {
	if c.op == nil {
		s := ""
		if c.repo != "" {
			s = git.InProgress(context.Background(), c.repo)
		}
		c.op = &s
	}
	return *c.op
}

// file reports whether the changes view has a file selected.
func (c *actx) file() bool { return c.hasRow && c.row.isFile() }

// counts returns staged, modified, untracked files and ahead/behind of the repo.
func (c *actx) counts() (staged, modified, untracked, ahead, behind int) {
	if c.st == nil {
		return
	}
	staged, modified, untracked, _ = c.st.Counts()
	return staged, modified, untracked, c.st.Ahead, c.st.Behind
}

type action struct {
	id      string // for [keys], [actions], and hop.run; variants of one action share it
	tier    int    // whose key it has, see bindings.go
	cat     string
	key     string   // the key that runs it (also the palette hint)
	alias   []string // more keys that run it
	hidden  bool     // key only: not listed in the palette
	on      screen
	name    func(c *actx) string
	when    func(c *actx) bool   // nil: always on its screens
	suggest func(c *actx) bool   // listed first when the palette opens
	confirm func(c *actx) string // a question asked first; "" or nil runs right away
	warn    bool                 // marked "⚠" (set automatically with confirm)
	run     func(c *actx) tea.Cmd
}

var registry []action

// register adds actions; call it from init in an actions_*.go file.
func register(as ...action) {
	for _, a := range as {
		if a.confirm != nil {
			a.warn = true
		}
		if a.on == 0 {
			a.on = onAny
		}
		a.tier = tierBuiltin
		registry = append(registry, a)
	}
}

// ---- building blocks ----

// named is a fixed action name.
func named(s string) func(*actx) string { return func(*actx) string { return s } }

// gitOp runs fn on the action's repo as a status-line job.
func gitOp(done string, fn func(ctx context.Context, repo string) error) func(*actx) tea.Cmd {
	return func(c *actx) tea.Cmd {
		repo := c.repo
		return c.m.op(repo, done, func(ctx context.Context) error { return fn(ctx, repo) })
	}
}

func hasRepo(c *actx) bool { return c.repo != "" }

// ---- palette assembly ----

// context captures the current screen for the actions.
func (m *model) context() *actx {
	c := &actx{m: m, screen: onList}
	switch m.mode {
	case modeChanges:
		c.screen = onChanges
		c.row, c.hasRow = m.currentRow()
		c.repo = m.rowRepo()
		c.gi = m.gits[c.repo]
	case modeLog:
		c.screen = onLog
		c.row, c.hasRow = m.currentRow()
		c.repo = m.rowRepo()
		c.gi = m.gits[c.repo]
	case modeFiles:
		c.screen = onFiles
		if m.fs.isGit {
			c.repo = m.fs.root
			c.gi = m.gits[c.repo]
		}
	case modeSearch:
		c.screen = onSearch
		if m.sr.isGit {
			c.repo = m.sr.root
			c.gi = m.gits[c.repo]
		}
	default:
		if p, ok := m.selected(); ok {
			c.place, c.hasPlace = p, true
			c.repo = place.RepoOf(p)
		}
		c.ws, c.hasWS = m.wsDir()
	}
	if rs := m.states[c.repo]; c.repo != "" && rs != nil && rs.loaded && rs.st.Err == nil {
		st := rs.st
		c.st = &st
	}
	return c
}

// applies reports whether a can run on the current screen and selection.
func (a action) applies(c *actx) bool {
	return a.on&c.screen != 0 && (a.when == nil || a.when(c))
}

// execute is the one way an action runs, from a key or from the palette:
// ask its question first when it has one, then run it. Long work inside run
// goes through m.op or a job, so it shows in the status line.
func (m *model) execute(a action, c *actx) tea.Cmd {
	if a.confirm != nil {
		if q := a.confirm(c); q != "" {
			m.confirm(q, func(m *model) (tea.Model, tea.Cmd) { return m, a.run(c) })
			return nil
		}
	}
	return a.run(c)
}

// actions lists every action: built-in, dynamic views, config.toml, and JavaScript.
func (m *model) actions(c *actx, withJS bool) []action {
	all := append(append([]action{}, registry...), m.viewSwitchActions(c)...)
	all = append(all, m.customActions()...)
	all = append(all, m.projectActions(c)...)
	if withJS {
		all = append(all, m.jsActions(c)...)
	}
	for i := range all {
		all[i] = m.applyConfig(all[i])
	}
	return all
}

// commands lists the actions that apply right now, for the palette.
func (m *model) commands() []command {
	c := m.context()
	var out []command
	seen := map[string]bool{}
	for _, a := range m.actions(c, true) {
		if !a.applies(c) {
			continue
		}
		if config.IsBuiltin(a.id) { // of its variants, the one a key would run
			if seen[a.id] {
				continue
			}
			seen[a.id] = !a.hidden
		}
		if a.hidden {
			continue
		}
		a := a
		cmd := command{minor: isMinor(a.id, c.screen), cat: a.cat, name: a.name(c), key: a.key, warn: a.warn}
		if c.screen == onList && !listKey(a.key) {
			cmd.key = "" // typing filters the list, so plain keys do not run there
		}
		if a.suggest != nil {
			cmd.suggest = a.suggest(c)
		}
		cmd.run = func(m *model) (tea.Model, tea.Cmd) { return m, m.execute(a, c) }
		out = append(out, cmd)
	}
	return out
}

// listKey reports whether key runs an action in the list, where plain
// letters type into the filter.
func listKey(k string) bool {
	k = normKey(k)
	return k == "" || k == "?" || strings.HasPrefix(k, "^") || strings.HasPrefix(k, "alt+") || config.IsFKey(k) || navigation[k]
}

// keyName turns a key press into the names actions use: "^e", "space", "?".
func keyName(k string) string {
	switch {
	case k == " ":
		return "space"
	case strings.HasPrefix(k, "ctrl+"):
		return "^" + strings.TrimPrefix(k, "ctrl+")
	}
	return k
}

// navigation keys belong to the screens (moving, opening, backing out), not
// to actions, so an action listing one only shows it as a hint.
var navigation = config.FixedKeys

// dispatchKey runs the action bound to a key, if any. In the list only
// control keys and ? are bound, so typing still filters.
func (m *model) dispatchKey(k tea.KeyMsg) (tea.Cmd, bool) {
	name := keyName(k.String())
	if navigation[name] {
		return nil, false
	}
	if m.mode == modeList && (!listKey(name) || name == "?" && m.input.Value() != "") {
		return nil, false
	}
	c := m.context()
	// Asking Node takes a moment, so only for keys a script may have.
	withJS := m.jsMayBind(name)
	a, ok := boundAction(m.actions(c, withJS), c, name)
	if !ok && !withJS && m.js != nil && m.js.Provides() {
		a, ok = boundAction(m.actions(c, true), c, name)
	}
	if !ok {
		return nil, false
	}
	return m.execute(a, c), true
}

// boundAction is the action key runs: the first that applies, the user's own
// before hop's.
func boundAction(all []action, c *actx, key string) (action, bool) {
	best, found := action{}, false
	for _, a := range all {
		if (!found || a.tier < best.tier) && a.binds(key) && a.applies(c) {
			best, found = a, true
		}
	}
	return best, found
}

// jsMayBind reports whether key may belong to a JavaScript command.
func (m *model) jsMayBind(key string) bool {
	if m.js == nil {
		return false
	}
	for _, c := range m.js.Commands() {
		if normKey(c.Key) == key {
			return true
		}
	}
	for id, ks := range m.env.Keys {
		if !config.IsBuiltin(id) && slices.Contains(ks, key) {
			return true
		}
	}
	return false
}

func (a action) binds(name string) bool {
	if a.key == "" {
		return false
	}
	if normKey(a.key) == name {
		return true
	}
	for _, k := range a.alias {
		if normKey(k) == name {
			return true
		}
	}
	return false
}

func normKey(k string) string { return config.NormKey(k) }
