package tui

import (
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/place"
)

// Navigation, opening, copying, and hop itself.

// call runs a model method that returns (model, cmd) and keeps the cmd.
func call(m *model, f func(m *model) (tea.Model, tea.Cmd)) tea.Cmd {
	_, cmd := f(m)
	return cmd
}

func init() {
	hasPlace := func(c *actx) bool { return c.hasPlace }
	register(
		// Go
		action{id: "go.cd", cat: "Go", key: "enter", on: onList, when: hasPlace, suggest: hasPlace,
			name: func(c *actx) string { return "Go to " + c.place.Name },
			run:  func(c *actx) tea.Cmd { _, cmd := c.m.choose(c.place.Folder()); return cmd }},
		action{id: "go.open", cat: "Go", key: "→", on: onList, suggest: hasPlace,
			when: func(c *actx) bool { return c.hasPlace && c.place.Kind == place.Group },
			name: func(c *actx) string { return "Open " + c.place.Name },
			run:  func(c *actx) tea.Cmd { return c.m.openSelected() }},
		action{id: "go.open", cat: "Review", key: "→", on: onList, suggest: hasPlace,
			when: func(c *actx) bool { return c.hasPlace && c.repo != "" },
			name: func(c *actx) string {
				if c.st != nil && !c.st.Dirty() {
					return "Open files"
				}
				return "Show changes"
			},
			run: func(c *actx) tea.Cmd { return c.m.openSelected() }},
		action{id: "view.changes", cat: "Review", on: onList,
			when: func(c *actx) bool { return c.hasPlace && c.repo != "" },
			name: named("Show changes (git)"),
			run:  func(c *actx) tea.Cmd { return c.m.openChanges(c.repo) }},
		action{id: "go.back", cat: "Go", key: "←", on: onList,
			when: func(c *actx) bool { return c.m.canLeaveScope() },
			name: func(c *actx) string { return "Back out of " + c.m.scopes[len(c.m.scopes)-1].place.Name },
			run: func(c *actx) tea.Cmd {
				c.m.leaveScope()
				return tea.Batch(c.m.badgeCmds(), c.m.previewCmd())
			}},
		action{id: "place.pin", cat: "Go", on: onList, when: hasPlace,
			name: func(c *actx) string {
				if c.m.pinned(c.place.Path) {
					return "Unpin " + c.place.Name
				}
				return "Pin " + c.place.Name + " to the top"
			},
			run: func(c *actx) tea.Cmd {
				_, cmd := c.m.togglePin(c.place)
				return cmd
			}},
		action{id: "place.clone", cat: "Go", on: onList,
			name: func(c *actx) string { return "Clone repo into " + filepath.Base(c.m.cloneDir()) + "…" },
			run:  func(c *actx) tea.Cmd { return call(c.m, (*model).clonePrompt) }},
		action{id: "place.trash", cat: "Go", on: onList,
			when:    func(c *actx) bool { return c.hasPlace && c.place.Kind != place.Unit && c.place.Dir == "" },
			name:    func(c *actx) string { return "Delete folder " + c.place.Name + " (move to Trash)…" },
			confirm: func(c *actx) string { return c.m.trashQuestion(c.place) },
			run:     func(c *actx) tea.Cmd { return c.m.trash(c.place, nil) }},
		action{id: "place.hide", cat: "Go", on: onList,
			when: func(c *actx) bool {
				return c.hasPlace && c.place.Kind != place.Unit && c.place.Dir == "" && c.m.env.Hide != nil
			},
			name: func(c *actx) string { return "Hide " + c.place.Name + " from Places" },
			run:  func(c *actx) tea.Cmd { return c.m.hide(c.place) }},
		action{id: "place.changed-only", cat: "Go", key: "tab", on: onList,
			name: func(c *actx) string {
				if c.m.dirtyOnly {
					return "Show everything again"
				}
				return "Show only repos with changes"
			},
			run: func(c *actx) tea.Cmd { c.m.toggleDirty(); return nil }},
		action{id: "go.clear-filter", cat: "Go", key: "esc", on: onList,
			when: func(c *actx) bool { return c.m.input.Value() != "" },
			name: named("Clear filter"), run: func(c *actx) tea.Cmd { return call(c.m, (*model).back) }},
		action{id: "go.cd", cat: "Go", on: onDiff, name: named("Go to repo (cd)"),
			run: func(c *actx) tea.Cmd { _, cmd := c.m.choose(c.repo); return cmd }},
		action{id: "go.places", cat: "Go", key: "esc", on: onDiff, hidden: true, name: named("Back to Places"),
			run: func(c *actx) tea.Cmd { return call(c.m, (*model).stepOut) }},
		action{id: "go.all-places", cat: "Go", name: named("All places"),
			when: func(c *actx) bool { return c.m.confined() },
			run:  func(c *actx) tea.Cmd { return call(c.m, (*model).showAllPlaces) }},

		// Open
		action{id: "open.editor", cat: "Open", key: "^e", on: onList, when: hasPlace, name: named("Open in editor"),
			run: func(c *actx) tea.Cmd { return c.m.edit(c.place.Folder(), "", 0) }},
		action{id: "open.folder", cat: "Open", key: "^o", on: onList, when: hasPlace, name: named("Open folder in file manager"),
			run: func(c *actx) tea.Cmd { return c.m.open(c.place.Folder()) }},
		action{id: "open.git-tool", cat: "Open", key: "^g", on: onList, when: hasRepo, name: named("Open git tool"),
			run: func(c *actx) tea.Cmd { return c.m.handoff(c.repo) }},
		action{id: "open.folder", cat: "Open", key: "o", on: onDiff, name: named("Open repo folder"),
			run: func(c *actx) tea.Cmd { return c.m.open(c.repo) }},
		action{id: "open.git-tool", cat: "Open", key: "g", on: onDiff, name: named("Open git tool"),
			run: func(c *actx) tea.Cmd { return c.m.handoff(c.repo) }},
		action{id: "open.remote", cat: "Open", when: hasRepo,
			name: func(c *actx) string {
				if c.screen == onChanges || c.screen == onLog {
					return "Open repo on remote"
				}
				return "Open on remote"
			},
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.openRemote(c.repo, "", 0)) }},
		action{id: "open.terminal", cat: "Open", name: named("Open terminal here"),
			when: func(c *actx) bool { return c.hasPlace || c.screen != onList },
			run: func(c *actx) tea.Cmd {
				if c.screen != onList && c.m.viewRoot != "" {
					return c.m.terminal(c.m.viewRoot)
				}
				if c.repo != "" {
					return c.m.terminal(c.repo)
				}
				return c.m.terminal(c.place.Folder())
			}},

		// Copy
		action{id: "copy.path", cat: "Copy", on: onList, when: hasPlace, name: named("Copy path"),
			run: func(c *actx) tea.Cmd { return c.m.copy(c.place.Folder()) }},

		// hop
		action{id: "hop.help", cat: "hop", key: "?", name: named("Keys for this screen"),
			run: func(c *actx) tea.Cmd { c.m.helpOpen = true; return nil }},
		action{id: "hop.rescan", cat: "hop", key: "^r", name: named("Rescan for repos"), run: func(c *actx) tea.Cmd { c.m.asked = true; return c.m.rescan() }},
		action{id: "hop.refresh", cat: "hop", key: "r", on: onDiff, name: named("Refresh"), run: func(c *actx) tea.Cmd { return c.m.refreshRepo(c.repo) }},
		action{id: "hop.reload", cat: "hop", name: named("Reload commands"),
			when: func(c *actx) bool { return c.m.env.StartJS != nil },
			run:  func(c *actx) tea.Cmd { return c.m.reloadJS() }},
		action{id: "hop.settings", cat: "hop", name: named("Edit hop settings"), run: func(c *actx) tea.Cmd { return call(c.m, (*model).editConfig) }},
		action{id: "hop.reset-project", cat: "hop", on: onRepo,
			when: func(c *actx) bool { return c.m.activeProjectRoot() != "" },
			name: named("Reset saved view state for this project"),
			run:  func(c *actx) tea.Cmd { return c.m.resetProjectState() }},
		action{id: "hop.reset-all", cat: "hop",
			name:    named("Reset all saved view state…"),
			confirm: func(*actx) string { return "Reset all saved global and per-project view states?" },
			run:     func(c *actx) tea.Cmd { return c.m.resetAllState() }},
		action{id: "hop.quit", cat: "hop", name: named("Quit"),
			run: func(c *actx) tea.Cmd { return call(c.m, (*model).quit) }},
	)
}
