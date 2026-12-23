package tui

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
)

// Workspace actions: work on every repo in the opened (or selected) folder.

func init() {
	hasRepos := func(c *actx) bool { return c.hasWS && len(c.m.wsRepos(c.ws.Path)) > 0 }
	count := func(c *actx) int { return len(c.m.wsRepos(c.ws.Path)) }
	register(
		action{id: "workspace.changes", cat: "Workspace", on: onList, when: hasRepos,
			suggest: func(c *actx) bool { return len(c.m.scopes) > 0 },
			name:    func(c *actx) string { return "Changes across all repos in " + c.ws.Name },
			run:     func(c *actx) tea.Cmd { return c.m.openMultiChanges(c.ws.Path, c.ws.Name) }},
		action{id: "workspace.sync", cat: "Workspace", key: "^s", on: onList, when: hasRepos,
			suggest: func(c *actx) bool { return len(c.m.scopes) > 0 },
			name: func(c *actx) string {
				return fmt.Sprintf("Sync all %d repos (fetch, fast-forward clean ones)", count(c))
			},
			run: func(c *actx) tea.Cmd { return c.m.syncAll(c.ws.Path) }},
		action{id: "workspace.fetch", cat: "Workspace", on: onList, when: hasRepos,
			name: func(c *actx) string { return fmt.Sprintf("Fetch all %d repos", count(c)) },
			run: func(c *actx) tea.Cmd {
				return c.m.forAllNoted(c.ws.Path, "Fetching", "fetched", false, func(ctx context.Context, r string) (stepOut, error) {
					n, err := git.FetchNew(ctx, r)
					return stepOut{note: newNote(n), newUp: n, fetched: err == nil}, err
				})
			}},
		action{id: "workspace.search", cat: "Workspace", on: onList, when: hasRepos,
			name: func(c *actx) string { return fmt.Sprintf("Search text across %d repos in %s", count(c), c.ws.Name) },
			run: func(c *actx) tea.Cmd {
				c.m.searchIn(c.ws)
				cmd := c.m.openView(c.ws.Top(), false, "search")
				c.m.setSearchEditing(true)
				c.m.sr.input.CursorEnd()
				return cmd
			}},
		action{id: "workspace.pull", cat: "Workspace", on: onList, when: hasRepos,
			name: named("Pull all (fast-forward, skips repos with changes)…"),
			confirm: func(c *actx) string {
				return fmt.Sprintf("Pull every clean repo in %s (fast-forward only)?", c.ws.Name)
			},
			run: func(c *actx) tea.Cmd { return c.m.pullAll(c.ws.Path, false) }},
		action{id: "workspace.pull-rebase", cat: "Workspace", on: onList, when: hasRepos,
			name: named("Pull all with rebase (skips repos with changes)…"),
			confirm: func(c *actx) string {
				return fmt.Sprintf("Pull every clean repo in %s with rebase? Conflicts are aborted and reported.", c.ws.Name)
			},
			run: func(c *actx) tea.Cmd { return c.m.pullAll(c.ws.Path, true) }},
		action{id: "workspace.switch-branch", cat: "Workspace", on: onList, when: hasRepos, warn: true,
			name: named("Switch all to branch…"),
			run: func(c *actx) tea.Cmd {
				dir, name := c.ws.Path, c.ws.Name
				c.m.ask("Switch every clean repo in "+name+" that has this branch (local or remote)", "enter switch · esc cancel", "", func(m *model, b string) (tea.Model, tea.Cmd) {
					return m, m.forAll(dir, "Switching to "+b+":", "switched to "+b, true, func(ctx context.Context, r string) error {
						bs, err := git.AllBranches(ctx, r)
						if err != nil {
							return err
						}
						for _, have := range bs {
							if have.Local == b {
								return git.Checkout(ctx, r, have)
							}
						}
						return skipBecause("no branch " + b)
					})
				})
				return nil
			}},
		action{id: "copy.repo-list", cat: "Copy", on: onList, when: hasRepos, name: named("Copy repo list"),
			run: func(c *actx) tea.Cmd { return c.m.copy(strings.Join(c.m.wsRepos(c.ws.Path), "\n")) }},
		action{id: "workspace.editor", cat: "Open", on: onList, when: hasRepos,
			name: func(c *actx) string { return "Open " + c.ws.Name + " in editor" },
			run:  func(c *actx) tea.Cmd { return c.m.edit(c.ws.Folder(), "", 0) }},
	)
}

func newNote(n int) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf("↓%d new", n)
}

// syncAll fetches every repo in dir and fast-forwards the clean ones that are
// only behind; the result lists what moved and what was left alone and why.
func (m *model) syncAll(dir string) tea.Cmd {
	return m.forAllNoted(dir, "Syncing", "synced", false, func(ctx context.Context, r string) (stepOut, error) {
		res, err := git.Sync(ctx, r)
		out := stepOut{newUp: res.New, fetched: err == nil}
		switch {
		case err != nil:
			return out, err
		case res.Note != "":
			return out, skipBecause(res.Note)
		case res.Pulled > 0:
			out.note = fmt.Sprintf("↓%d", res.Pulled)
		}
		return out, nil
	})
}

// pullAll pulls every clean repo in dir (fast-forward or rebase), skipping
// repos with local changes and reporting every pulled count and failure.
func (m *model) pullAll(dir string, rebase bool) tea.Cmd {
	doing, done, fn := "Pulling", "pulled", git.Pull
	if rebase {
		doing, done, fn = "Pulling with rebase", "rebased", git.PullRebase
	}
	return m.forAllNoted(dir, doing, done, true, func(ctx context.Context, r string) (stepOut, error) {
		n, err := git.PullCount(ctx, r, fn)
		if err != nil {
			return stepOut{}, err
		}
		var out stepOut
		if n > 0 {
			out.note = fmt.Sprintf("↓%d", n)
		}
		return out, nil
	})
}
