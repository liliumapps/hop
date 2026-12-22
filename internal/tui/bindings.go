package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/liliumapps/hop/internal/config"
)

// Which action a key runs. Keys from config.toml come first, then the keys of
// the user's own commands, then hop's defaults; a project's commands only get
// keys nothing else uses.

const (
	tierConfig  = iota // [keys]
	tierUser           // custom and JavaScript commands
	tierBuiltin        // hop's defaults
	tierProject        // .hop.toml commands
)

var screenNames = map[string]screen{"list": onList, "changes": onChanges, "log": onLog, "files": onFiles, "search": onSearch}

func screensOf(names []string) screen {
	if len(names) == 0 {
		return onAny
	}
	var s screen
	for _, n := range names {
		s |= screenNames[n]
	}
	return s
}

func (s screen) names() []string {
	var out []string
	for _, n := range config.Screens {
		if s&screenNames[n] != 0 {
			out = append(out, n)
		}
	}
	return out
}

// applyConfig rebinds, hides, and suggests a as config.toml says.
func (m *model) applyConfig(a action) action {
	if ks, ok := m.env.Keys[a.id]; ok {
		a.key, a.alias, a.tier = "", nil, tierConfig
		if len(ks) > 0 {
			a.key, a.alias = ks[0], ks[1:]
		}
	}
	if config.MatchID(m.env.Actions.Hide, a.id) {
		a.hidden = true
	}
	if config.MatchID(m.env.Actions.Suggest, a.id) {
		a.suggest = func(*actx) bool { return true }
	}
	return a
}

// binding is one key of one action.
type binding struct {
	key, id, title string
	on             screen
	tier           int
	cond           bool // only sometimes available
}

// bindings lists every key: the defaults as changed by keys, and commands.
func bindings(keys map[string]config.StringList, commands []config.Command) []binding {
	titles := map[string]string{}
	for _, a := range config.BuiltinActions {
		titles[a.ID] = a.Title
	}
	var out []binding
	add := func(b binding, defaults []string) {
		if ks, ok := keys[b.id]; ok {
			defaults, b.tier = ks, tierConfig
		}
		for _, k := range defaults {
			if k == "" {
				continue
			}
			b.key = config.NormKey(k)
			if !slices.Contains(out, b) {
				out = append(out, b)
			}
		}
	}
	for _, a := range registry {
		add(binding{id: a.id, title: titles[a.id], on: a.on, tier: tierBuiltin, cond: a.when != nil}, append([]string{a.key}, a.alias...))
	}
	for _, c := range commands {
		tier := tierUser
		if strings.HasPrefix(c.ID, "project.") {
			tier = tierProject
		}
		on := screensOf(c.On)
		if c.Target == "folder" || c.Target == "each" {
			on &= onList
		}
		add(binding{id: c.ID, title: c.Name, on: on, tier: tier, cond: c.When != nil}, []string{c.Key})
	}
	return out
}

// KeyProblems checks the user's keys: problems are keys that cannot work,
// notes are built-in keys the user's own take over.
func KeyProblems(cfg config.Config, commands []config.Command) (problems, notes []string) {
	all := bindings(cfg.Keys, commands)
	seen := map[string]bool{}
	on := map[string]screen{} // of every variant of the action
	for _, b := range all {
		on[b.id] |= b.on
	}
	say := func(list *[]string, s string) {
		if !seen[s] {
			seen[s] = true
			*list = append(*list, s)
		}
	}
	for i, b := range all {
		if b.tier > tierUser {
			continue
		}
		if on[b.id] == onList && !listKey(b.key) {
			say(&problems, fmt.Sprintf("%s: key %q does nothing in the list, where letters type into the filter (use ^, alt+, or a function key)", b.id, b.key))
		}
		for j, o := range all {
			if i == j || o.key != b.key || o.id == b.id || o.on&b.on == 0 {
				continue
			}
			switch {
			case o.tier == tierBuiltin:
				say(&notes, fmt.Sprintf("%s takes %q from %s", b.id, b.key, o.id))
			case o.tier <= tierUser && i < j && !b.cond && !o.cond:
				say(&problems, fmt.Sprintf("%s and %s both use %q", b.id, o.id, b.key))
			case o.tier <= tierUser && i < j:
				say(&notes, fmt.Sprintf("%s and %s share %q; the first that applies runs", b.id, o.id, b.key))
			}
		}
	}
	return problems, notes
}

// ActionInfo describes an action for "hop actions".
type ActionInfo struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Keys    []string `json:"keys"`
	Screens []string `json:"screens"`
}

// ListActions lists hop's actions and commands with their keys.
func ListActions(cfg config.Config, commands []config.Command) []ActionInfo {
	keys, on := map[string][]string{}, map[string]screen{"view.log": onRepo, "view.search": onRepo}
	for _, b := range bindings(cfg.Keys, commands) {
		if !slices.Contains(keys[b.id], b.key) {
			keys[b.id] = append(keys[b.id], b.key)
		}
	}
	for _, a := range registry {
		on[a.id] |= a.on
	}
	var out []ActionInfo
	add := func(id, title string, s screen) {
		out = append(out, ActionInfo{id, title, append([]string{}, keys[id]...), s.names()})
	}
	for _, a := range config.BuiltinActions {
		add(a.ID, a.Title, on[a.ID])
	}
	for _, c := range commands {
		add(c.ID, c.Name, screensOf(c.On))
	}
	return out
}

// ---- keys shown on screen ----

func (m *model) screenNow() screen {
	switch m.mode {
	case modeChanges:
		return onChanges
	case modeLog:
		return onLog
	case modeFiles:
		return onFiles
	case modeSearch:
		return onSearch
	}
	return onList
}

// userCommands are the custom and loaded JavaScript commands.
func (m *model) userCommands() []config.Command {
	out := slices.Clone(m.env.Commands)
	if m.js != nil {
		for _, c := range m.js.Commands() {
			out = append(out, c.Command)
		}
	}
	return out
}

// shownKey is what to show for a default key of the current screen: the key
// it was moved to, or "" when it has none or another action took it.
func (m *model) shownKey(k string) string {
	n, scr := config.NormKey(k), m.screenNow()
	if navigation[n] || m.trees.open {
		return k
	}
	moved, found := "", false
	for _, a := range registry {
		if a.on&scr == 0 || !a.binds(n) {
			continue
		}
		ks, changed := m.env.Keys[a.id]
		if !changed {
			found, moved = true, k
			break
		}
		if !found && len(ks) > 0 {
			moved = ks[0]
		}
		found = true
	}
	if !found {
		return k
	}
	if moved == k {
		for _, c := range m.userCommands() {
			if config.NormKey(c.Key) == n && screensOf(c.On)&scr != 0 {
				if _, changed := m.env.Keys[c.ID]; !changed {
					return ""
				}
			}
		}
		for id, ks := range m.env.Keys {
			if slices.Contains(ks, n) && !m.idHasKey(id, n, scr) {
				return ""
			}
		}
	}
	return moved
}

// idHasKey reports whether id has key by default, so binding it again changes
// nothing.
func (m *model) idHasKey(id, key string, scr screen) bool {
	for _, a := range registry {
		if a.id == id && a.on&scr != 0 && a.binds(key) {
			return true
		}
	}
	return false
}

// shownKeys is shownKey for hints that name several keys: "[ ]", "f  U  P".
func (m *model) shownKeys(text string) string {
	if len(m.env.Keys) == 0 && len(m.userCommands()) == 0 {
		return text
	}
	parts := strings.Split(text, " ")
	left := 0
	for i, p := range parts {
		if p != "" {
			parts[i] = m.shownKey(p)
			if parts[i] != "" {
				left++
			}
		}
	}
	if left == 0 {
		return ""
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func (m *model) shownHints(hs hints) hints {
	out := hints{}
	for _, h := range hs {
		if k := m.shownKeys(h[0]); k != "" {
			out = append(out, [2]string{k, h[1]})
		}
	}
	return out
}

// yourKeys is the help group of the user's own commands on this screen.
func (m *model) yourKeys() keyGroup {
	g := keyGroup{name: "Yours"}
	scr := m.screenNow()
	for _, b := range bindings(m.env.Keys, m.userCommands()) {
		if config.IsBuiltin(b.id) || b.on&scr == 0 || scr == onList && !listKey(b.key) {
			continue
		}
		g.keys = append(g.keys, keyHelp{b.key, b.title})
	}
	return g
}
