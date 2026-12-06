package tui

import (
	"context"
	"fmt"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
)

// Commit, Branch, Stage, Stash, and History actions.

func init() {
	register(commitActions()...)
	register(branchActions()...)
	register(worktreeActions()...)
	register(stageActions()...)
	register(stashActions()...)
	register(historyActions()...)
}

func worktreeActions() []action {
	return []action{
		{cat: "Worktree", on: onAny, when: hasRepo,
			name: named("Switch worktree…"),
			run:  func(c *actx) tea.Cmd { return c.m.worktreePicker(c.repo) }},
		{cat: "Worktree", on: onAny, when: hasRepo,
			name: named("New worktree…"),
			run:  func(c *actx) tea.Cmd { return c.m.newWorktreePrompt(c.repo) }},
		{cat: "Worktree", on: onAny, when: hasRepo, warn: true,
			name: named("Remove worktree…"),
			run:  func(c *actx) tea.Cmd { return c.m.removeWorktreePicker(c.repo) }},
	}
}

func commitActions() []action {
	unpushedOrLocal := func(c *actx) bool {
		return c.st != nil && (c.st.Ahead > 0 || c.st.Upstream == "")
	}
	return []action{
		{cat: "Commit", on: onChanges, suggest: func(*actx) bool { return true },
			when: func(c *actx) bool { return len(c.m.stagedRepos()) > 1 },
			name: func(c *actx) string { return fmt.Sprintf("Commit staged files in %d repos…", len(c.m.stagedRepos())) },
			run: func(c *actx) tea.Cmd {
				repos := c.m.stagedRepos()
				c.m.ask(fmt.Sprintf("Commit to %d repos with one message", len(repos)), "enter commit · esc cancel", "", func(m *model, msg string) (tea.Model, tea.Cmd) {
					var cmds []tea.Cmd
					for _, r := range repos {
						cmds = append(cmds, m.commit(r, msg, false, false))
					}
					return m, tea.Batch(cmds...)
				})
				return nil
			}},
		{cat: "Commit", on: onChanges, suggest: func(*actx) bool { return true },
			when: func(c *actx) bool { s, _, _, _, _ := c.counts(); return s > 0 },
			name: func(c *actx) string {
				s, _, _, _, _ := c.counts()
				return fmt.Sprintf("Commit %d staged file%s…", s, plural(s))
			},
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.commitPrompt(c.repo, false)) }},
		{cat: "Commit", on: onChanges, name: named("Commit all changes…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.commitAllPrompt(c.repo)) }},
		{cat: "Commit", on: onChanges, when: unpushedOrLocal, name: named("Amend last commit…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.commitPrompt(c.repo, true)) }},
		{cat: "Commit", on: onChanges, when: unpushedOrLocal, name: named("Undo last commit (keep its changes)"),
			confirm: func(*actx) string { return "Undo the last commit and keep its changes staged?" },
			run:     gitOp("undid last commit", git.UndoCommit)},
	}
}

func branchActions() []action {
	behind := func(c *actx) int { _, _, _, _, b := c.counts(); return b }
	ahead := func(c *actx) int { _, _, _, a, _ := c.counts(); return a }
	return []action{
		{cat: "Branch", on: onChanges, suggest: func(*actx) bool { return true },
			when:    func(c *actx) bool { return ahead(c) > 0 },
			name:    func(c *actx) string { return fmt.Sprintf("Push %d commit%s…", ahead(c), plural(ahead(c))) },
			confirm: func(c *actx) string { return c.m.pushQuestion(c.repo, ahead(c), c.st.Upstream == "") },
			run: func(c *actx) tea.Cmd {
				setUp := c.st.Upstream == ""
				return gitOp("pushed", func(ctx context.Context, r string) error { return git.Push(ctx, r, setUp) })(c)
			}},
		{cat: "Branch", on: onChanges,
			when:    func(c *actx) bool { return c.st != nil && ahead(c) == 0 && c.st.Upstream == "" },
			name:    named("Push and set upstream…"),
			confirm: func(c *actx) string { return c.m.pushQuestion(c.repo, 0, true) },
			run:     gitOp("pushed", func(ctx context.Context, r string) error { return git.Push(ctx, r, true) })},
		{cat: "Branch", when: hasRepo,
			suggest: func(c *actx) bool { return behind(c) > 0 && ahead(c) == 0 },
			name: func(c *actx) string {
				if b := behind(c); b > 0 {
					return fmt.Sprintf("Pull %d commit%s (fast-forward)", b, plural(b))
				}
				return "Pull (fast-forward only)"
			},
			run: gitOp("pulled", git.Pull)},
		{cat: "Branch", when: hasRepo,
			suggest: func(c *actx) bool { return behind(c) > 0 && ahead(c) > 0 }, // diverged: a fast-forward fails
			name: func(c *actx) string {
				if b := behind(c); b > 0 {
					return fmt.Sprintf("Pull %d commit%s with rebase", b, plural(b))
				}
				return "Pull with rebase"
			},
			run: gitOp("rebased", git.PullRebase)},
		{cat: "Branch", on: onList, when: hasRepo, name: named("Fetch"),
			run: func(c *actx) tea.Cmd { return c.m.fetch(c.repo) }},
		{cat: "Branch", key: "f", on: onDiff, name: named("Fetch"),
			run: func(c *actx) tea.Cmd { return c.m.fetch(c.repo) }},
		{cat: "Branch", on: onRepo, when: hasRepo, name: named("Switch branch…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.branchPicker(c.repo)) }},
		{cat: "Branch", on: onRepo, when: hasRepo, name: named("New branch…"),
			run: func(c *actx) tea.Cmd {
				repo := c.repo
				c.m.ask("New branch from HEAD", "enter create · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
					return m, m.op(repo, "switched to new branch "+v, func(ctx context.Context) error { return git.Switch(ctx, repo, v, true) })
				})
				return nil
			}},
	}
}

func stageActions() []action {
	unstagedFile := func(c *actx) bool { return c.file() && c.row.sec != secStaged }
	fileName := func(c *actx) string { return filepath.Base(c.row.file.Path) }
	modified := func(c *actx) int { _, mo, _, _, _ := c.counts(); return mo }
	untracked := func(c *actx) int { _, _, u, _, _ := c.counts(); return u }
	return []action{
		{cat: "Stage", key: "space", on: onChanges, when: func(c *actx) bool { return c.file() },
			suggest: func(c *actx) bool { s, _, _, _, _ := c.counts(); return unstagedFile(c) && s == 0 },
			name: func(c *actx) string {
				if c.row.sec == secStaged {
					return "Unstage file  " + fileName(c)
				}
				return "Stage file  " + fileName(c)
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleStage(c.row.sec != secStaged) }},
		// s and u act on the hunk in the diff (below), else on the file.
		{cat: "Stage", key: "s", on: onChanges, hidden: true,
			when: func(c *actx) bool { return unstagedFile(c) && !hunkable(c) },
			name: named("Stage file"), run: func(c *actx) tea.Cmd { return c.m.toggleStage(true) }},
		{cat: "Stage", key: "u", on: onChanges, hidden: true,
			when: func(c *actx) bool { return c.file() && c.row.sec == secStaged && !hunkable(c) },
			name: named("Unstage file"), run: func(c *actx) tea.Cmd { return c.m.toggleStage(false) }},
		{cat: "Stage", key: "s", on: onChanges,
			when: func(c *actx) bool { return unstagedFile(c) && hunkable(c) },
			name: named("Stage hunk under cursor"), run: hunkAction("staged hunk", true, false)},
		{cat: "Stage", key: "u", on: onChanges,
			when: func(c *actx) bool { return c.file() && c.row.sec == secStaged && hunkable(c) },
			name: named("Unstage hunk under cursor"), run: hunkAction("unstaged hunk", true, true)},
		{cat: "Stage", on: onChanges,
			when:    func(c *actx) bool { return unstagedFile(c) && !c.row.file.Untrack && c.m.dd != nil },
			name:    named("Discard hunk under cursor…"),
			confirm: func(c *actx) string { return "Discard this hunk of " + fileName(c) + "? It cannot be undone." },
			run:     hunkAction("discarded hunk", false, true)},
		{cat: "Stage", on: onChanges, when: unstagedFile, name: named("Discard changes in file…"),
			confirm: func(c *actx) string {
				if c.row.file.Untrack {
					return "Delete untracked " + fileName(c) + "? It cannot be undone."
				}
				return "Discard changes in " + fileName(c) + "? It cannot be undone."
			},
			run: func(c *actx) tea.Cmd {
				f := c.row.file
				return gitOp("discarded "+fileName(c), func(ctx context.Context, r string) error { return git.Discard(ctx, r, f) })(c)
			}},
		{cat: "Stage", on: onChanges, name: named("Stage all changes"), run: gitOp("staged all", git.StageAll)},
		{cat: "Stage", on: onChanges, name: named("Unstage all"), run: gitOp("unstaged all", git.UnstageAll)},
		{cat: "Stage", when: func(c *actx) bool { return c.st != nil && modified(c) > 0 },
			name: named("Discard all unstaged changes…"),
			confirm: func(c *actx) string {
				return fmt.Sprintf("Discard unstaged changes in %d file%s of %s? Staged changes and untracked files stay. This cannot be undone.",
					modified(c), plural(modified(c)), filepath.Base(c.repo))
			},
			run: gitOp("discarded unstaged changes", func(ctx context.Context, r string) error { return git.DiscardUnstaged(ctx, r, false) })},
		{cat: "Stage", when: func(c *actx) bool { return c.st != nil && untracked(c) > 0 },
			name: named("Discard all unstaged changes and untracked files…"),
			confirm: func(c *actx) string {
				return fmt.Sprintf("Discard unstaged changes in %d file%s and delete %d untracked file%s in %s? Staged changes stay. This cannot be undone.",
					modified(c), plural(modified(c)), untracked(c), plural(untracked(c)), filepath.Base(c.repo))
			},
			run: gitOp("discarded unstaged changes and untracked files", func(ctx context.Context, r string) error { return git.DiscardUnstaged(ctx, r, true) })},
	}
}

// hunkable: the diff has focus on a file with hunks (not a new file or preview mode).
func hunkable(c *actx) bool {
	return !c.m.changesPreview && c.m.focusDiff && c.file() && !c.row.file.Untrack && c.m.dd != nil && c.m.dv != nil
}

// hunkAction stages, unstages, or discards the hunk under the diff cursor.
func hunkAction(done string, cached, reverse bool) func(*actx) tea.Cmd {
	return func(c *actx) tea.Cmd {
		m := c.m
		if m.dv == nil || m.dd == nil {
			m.flash = "select a file's hunk first"
			return nil
		}
		patch, err := git.HunkPatch(m.raw, m.dv.HunkAt(m.dcur))
		if err != nil {
			m.flash = err.Error()
			return nil
		}
		return gitOp(done, func(ctx context.Context, r string) error { return git.ApplyHunk(ctx, r, patch, cached, reverse) })(c)
	}
}

func stashActions() []action {
	onStash := func(c *actx) bool { return c.hasRow && c.row.sec == secStash }
	idx := func(c *actx) int { return c.row.stash.Index }
	stashOp := func(verb, done string) func(*actx) tea.Cmd {
		return func(c *actx) tea.Cmd {
			i := idx(c)
			if !onStash(c) {
				i = 0
			}
			return gitOp(done, func(ctx context.Context, r string) error { return git.StashDo(ctx, r, verb, i) })(c)
		}
	}
	return []action{
		{cat: "Stash", on: onChanges, name: named("Stash changes…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.stashPrompt(c.repo, false)) }},
		{cat: "Stash", on: onChanges, name: named("Stash staged only…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.stashPrompt(c.repo, true)) }},
		{cat: "Stash", on: onChanges, when: onStash, suggest: onStash,
			name: func(c *actx) string { return fmt.Sprintf("Pop stash@{%d}", idx(c)) }, run: stashOp("pop", "popped stash")},
		{cat: "Stash", on: onChanges, when: onStash,
			name: func(c *actx) string { return fmt.Sprintf("Apply stash@{%d}", idx(c)) }, run: stashOp("apply", "applied stash")},
		{cat: "Stash", on: onChanges, when: onStash,
			name:    func(c *actx) string { return fmt.Sprintf("Drop stash@{%d}…", idx(c)) },
			confirm: func(c *actx) string { return fmt.Sprintf("Drop stash@{%d}? It cannot be undone.", idx(c)) },
			run:     stashOp("drop", "dropped stash")},
		{cat: "Stash", on: onChanges,
			when: func(c *actx) bool { return !onStash(c) && c.gi != nil && len(c.gi.stashes) > 0 },
			name: named("Pop latest stash"), run: stashOp("pop", "popped stash")},
	}
}

func historyActions() []action {
	return []action{
		{cat: "History", on: onChanges, when: func(c *actx) bool { return c.file() },
			name: func(c *actx) string { return "File history  " + filepath.Base(c.row.file.Path) },
			run: func(c *actx) tea.Cmd {
				gi := c.m.gitInfo(c.repo)
				gi.path, gi.n = c.row.file.Path, historyPage
				c.m.selKey = ""
				return c.m.openView(c.repo, true, "log")
			}},
		{cat: "History", on: onFiles, when: func(c *actx) bool { return c.m.fs.isGit && c.m.pv.relPath != "" },
			name: func(c *actx) string { return "File history  " + filepath.Base(c.m.pv.relPath) },
			run: func(c *actx) tea.Cmd {
				gi := c.m.gitInfo(c.m.fs.root)
				gi.path, gi.n = c.m.pv.relPath, historyPage
				c.m.selKey = ""
				return c.m.openView(c.m.fs.root, true, "log")
			}},
		{cat: "History", on: onChanges,
			when: func(c *actx) bool { _, n := c.m.cursorText(); return c.file() && n > 0 },
			name: named("Blame line"),
			run: func(c *actx) tea.Cmd {
				c.m.focusDiff, c.m.blameFor = true, ""
				return c.m.blameNow()
			}},
		{cat: "History", on: onLog, suggest: func(*actx) bool { return true },
			when: func(c *actx) bool { return c.gi != nil && c.gi.path != "" },
			name: named("Show full branch history"),
			run: func(c *actx) tea.Cmd {
				gi := c.m.gitInfo(c.repo)
				gi.path, gi.n = "", historyPage
				return c.m.requestGitInfo(c.repo)
			}},
		{cat: "History", on: onDiff, name: named("Compare with branch base"),
			run: func(c *actx) tea.Cmd {
				m := c.m
				if m.mode != modeLog {
					gi := m.gitInfo(c.repo)
					gi.path = ""
					return m.openView(c.repo, true, "log")
				}
				for i, row := range m.rows {
					if row.base {
						m.ccur = i
						m.fixFileCursor(1)
						return m.selectionChanged()
					}
				}
				m.flash = "show the full history first"
				return nil
			}},
		{cat: "Copy", on: onLog, suggest: func(*actx) bool { return true },
			when: func(c *actx) bool { return c.hasRow && c.row.sec == secHistory && !c.row.base && !c.row.more },
			name: func(c *actx) string { return "Copy commit hash  " + c.row.commit.Hash },
			run:  func(c *actx) tea.Cmd { return c.m.copy(c.row.commit.Hash) }},
	}
}

// stagedRepos lists the repos in the changes view that have staged files.
func (m *model) stagedRepos() []string {
	if len(m.repos) < 2 {
		return nil
	}
	var out []string
	for _, r := range m.repos {
		if rs := m.states[r]; rs != nil && rs.loaded {
			if s, _, _, _ := rs.st.Counts(); s > 0 {
				out = append(out, r)
			}
		}
	}
	return out
}
