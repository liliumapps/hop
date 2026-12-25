package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
)

// What can be done with a commit, and with untracked files.

// commitMenu is what o lists on a commit, in this order.
var commitMenu = []string{
	"history.restore", "commit.fixup", "commit.fold-fixups", "commit.cherry-pick-to", "commit.revert", "commit.reset", "branch.new-from-commit", "history.compare",
	"copy.commit-hash", "copy.commit-message", "copy.patch", "history.file", "file.show",
}

func onCommit(c *actx) bool {
	return c.screen == onLog && c.hasRow && c.row.sec == secHistory && !c.row.base && !c.row.more
}

// asyncMsg brings the result of slow work back to the screen.
type asyncMsg func(m *model) tea.Cmd

func init() {
	staged := func(c *actx) int { s, _, _, _, _ := c.counts(); return s }
	register(
		action{id: "history.restore", cat: "History", on: onLog,
			when: func(c *actx) bool { return onCommit(c) && c.m.commitPath() != "" },
			name: func(c *actx) string {
				return "Restore " + filepath.Base(c.m.commitPath()) + " from  " + c.row.commit.Hash + "…"
			},
			confirm: func(c *actx) string {
				p, h := c.m.commitPath(), c.row.commit.Hash
				_, deleted, err := git.VersionAt(context.Background(), c.repo, h, p)
				switch {
				case err != nil:
					return "" // run says why
				case deleted:
					return "Bring back " + p + " as it was before " + h + " deleted it? z undoes it."
				}
				return "Replace " + p + " with its version from " + h + "? z undoes it."
			},
			run: func(c *actx) tea.Cmd {
				repo, p, h := c.repo, c.m.commitPath(), c.row.commit.Hash
				return c.m.discardOp(repo, "restored "+filepath.Base(p)+" from "+h, func(ctx context.Context) error {
					rev, _, err := git.VersionAt(ctx, repo, h, p)
					if err != nil {
						return err
					}
					return git.RestoreFile(ctx, repo, rev, p)
				})
			}},
		action{id: "commit.cherry-pick-to", cat: "Commit", on: onLog, when: onCommit,
			name: func(c *actx) string { return "Cherry-pick  " + c.row.commit.Hash + " onto another branch…" },
			run: func(c *actx) tea.Cmd {
				repo, h := c.repo, c.row.commit.Hash
				return c.m.pickBranch(repo, "Cherry-pick "+h+" onto", branchesAll, func(m *model, b git.Branch) tea.Cmd {
					m.confirm(fmt.Sprintf("Switch to %s and copy %s there? On conflicts nothing changes.", b.Local, h), func(m *model) (tea.Model, tea.Cmd) {
						return m, m.op(repo, "cherry-picked "+h+" onto "+b.Local, func(ctx context.Context) error { return git.CherryPickTo(ctx, repo, h, b) })
					})
					return nil
				})
			}},
		action{id: "commit.cherry-pick", cat: "Commit", on: onRepo, when: hasRepo, name: named("Cherry-pick from another branch…"),
			run: func(c *actx) tea.Cmd { return c.m.cherryPicker(c.repo) }},
		action{id: "commit.fixup", cat: "Commit", on: onLog,
			when: func(c *actx) bool { return onOwnCommit(c) && staged(c) > 0 },
			name: func(c *actx) string {
				return fmt.Sprintf("Add %d staged file%s to  %s…", staged(c), plural(staged(c)), c.row.commit.Hash)
			},
			run: func(c *actx) tea.Cmd { c.m.openFixup(c.repo, c.row); return nil }},
		action{id: "commit.fold-fixups", cat: "Commit", on: onLog,
			when: func(c *actx) bool { n, _ := fixups(c.gi); return hasRepo(c) && n > 0 },
			name: func(c *actx) string {
				n, _ := fixups(c.gi)
				return fmt.Sprintf("Fold %d fixup commit%s into the commits they fix…", n, plural(n))
			},
			confirm: func(c *actx) string {
				_, to := fixups(c.gi)
				return rewriteQuestion(to.Hash, c.gi.unpushed[to.Hash])
			},
			run: func(c *actx) tea.Cmd {
				_, to := fixups(c.gi)
				return gitOp("folded the fixup commits", func(ctx context.Context, r string) error { return git.FoldFixups(ctx, r, to.Hash) })(c)
			}},
		action{id: "stage.ignore", cat: "Stage", key: "i", on: onChanges | onFiles,
			when: func(c *actx) bool { return len(c.m.ignorable()) > 0 },
			name: func(c *actx) string { return "Ignore " + rowsName(c.m.ignorable()) + "…" },
			run:  func(c *actx) tea.Cmd { return c.m.openIgnore(c.m.ignorable()) }},
	)
}

// commitPath is the file of the selected commit to act on: the one under the
// cursor, or in a file's history that file.
func (m *model) commitPath() string {
	if g := m.gits[m.rowRepo()]; m.listFocused() && g != nil && g.path != "" {
		return g.path
	}
	return m.cursorPath()
}

// cherryPicker lists the commits of another branch that this one lacks.
func (m *model) cherryPicker(repo string) tea.Cmd {
	cur := m.branchOf(repo)
	return m.pickBranch(repo, "Cherry-pick from", branchesAll, func(m *model, b git.Branch) tea.Cmd {
		m.flash = "loading commits…"
		return func() tea.Msg {
			commits, err := git.CommitsOnlyIn(context.Background(), repo, b.Name, 200)
			return asyncMsg(func(m *model) tea.Cmd {
				switch {
				case m.pal.open || m.prompt.active || m.comp.active:
					return nil // something else has started
				case err != nil:
					m.flash = err.Error()
					return nil
				case len(commits) == 0:
					m.flash = cur + " has every change of " + b.Name
					return nil
				}
				m.flash = ""
				var cs []command
				for _, x := range commits {
					cs = append(cs, command{cat: x.Hash, name: x.Subject, key: shortWhen(x.When), run: func(m *model) (tea.Model, tea.Cmd) {
						return m, m.op(repo, "cherry-picked "+x.Hash, func(ctx context.Context) error { return git.CherryPick(ctx, repo, x.Hash) })
					}})
				}
				m.openPicker("Cherry-pick onto "+cur, cs)
				return nil
			})
		}
	})
}

func rewriteQuestion(hash string, unpushed bool) string {
	q := "Rewrite the branch from " + hash + " on?"
	if !unpushed {
		q += " It may be pushed already, so you would need a force push."
	}
	return q + " On conflicts nothing is rewritten."
}

// openFixup asks how the staged files join an older commit.
func (m *model) openFixup(repo string, r fileRow) {
	h := r.commit.Hash
	fold := func(m *model) (tea.Model, tea.Cmd) {
		return m, m.op(repo, "added the staged files to "+h, func(ctx context.Context) error {
			if err := git.Fixup(ctx, repo, h); err != nil {
				return err
			}
			return git.FoldFixups(ctx, repo, h)
		})
	}
	m.openPicker("Add the staged files to "+h, []command{
		{cat: "Now", name: "Change the commit (rewrites it and those after it)", warn: true, run: func(m *model) (tea.Model, tea.Cmd) {
			m.confirm(rewriteQuestion(h, r.ahead), fold)
			return m, nil
		}},
		{cat: "Later", name: "Make a fixup commit, to fold in before you push", run: func(m *model) (tea.Model, tea.Cmd) {
			return m, m.op(repo, "committed a fixup for "+h, func(ctx context.Context) error { return git.Fixup(ctx, repo, h) })
		}},
	})
}

// fixups counts the fixup commits in the log and finds the oldest commit that
// one of them is for.
func fixups(g *repoGit) (n int, oldest git.Commit) {
	if g == nil || g.path != "" {
		return 0, git.Commit{}
	}
	at := -1
	for i, c := range g.commits {
		subject, ok := strings.CutPrefix(c.Subject, "fixup! ")
		if !ok {
			continue
		}
		for strings.HasPrefix(subject, "fixup! ") {
			subject = strings.TrimPrefix(subject, "fixup! ")
		}
		if j := slices.IndexFunc(g.commits[i+1:], func(x git.Commit) bool { return x.Subject == subject }); j >= 0 {
			n++
			at = max(at, i+1+j)
		}
	}
	if n == 0 {
		return 0, git.Commit{}
	}
	return n, g.commits[at]
}

// ---- .gitignore ----

// ignorable is the untracked files selected here.
func (m *model) ignorable() []fileRow {
	if m.mode == modeFiles {
		if f, _, ok := m.selectedGitFile(); ok && f.Untrack {
			return []fileRow{{sec: secChanges, repo: m.fs.root, file: f}}
		}
		return nil
	}
	if rows := m.marked(); len(rows) > 0 {
		return pick(rows, canIgnore)
	}
	if r, ok := m.currentRow(); ok && canIgnore(r) {
		return []fileRow{r}
	}
	return nil
}

// openIgnore asks what to add to .gitignore: the file, a folder, or its type.
func (m *model) openIgnore(rows []fileRow) tea.Cmd {
	add := func(repo, what string, patterns []string) tea.Cmd {
		return m.op(repo, "ignored "+what, func(context.Context) error { return git.AddIgnore(repo, patterns) })
	}
	if len(rows) > 1 {
		return byRepo(rows, func(repo string, rows []fileRow) tea.Cmd {
			var ps []string
			for _, r := range rows {
				self, _, _ := git.IgnorePatterns(r.file.Path)
				ps = append(ps, self)
			}
			return add(repo, rowsName(rows), ps)
		})
	}
	repo := rows[0].repo
	self, folders, kind := git.IgnorePatterns(rows[0].file.Path)
	var cs []command
	offer := func(cat, pattern string) {
		cs = append(cs, command{cat: cat, name: pattern, run: func(m *model) (tea.Model, tea.Cmd) {
			return m, add(repo, pattern, []string{pattern})
		}})
	}
	offer("File", self)
	for _, f := range folders {
		offer("Folder", f)
	}
	if kind != "" {
		offer("Type", kind)
	}
	m.openPicker("Add to .gitignore", cs)
	return nil
}
