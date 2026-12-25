package tui

import (
	"context"
	"fmt"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
)

// Commit, Branch, Sync, Resolve, Worktree, Stage, Stash, and History actions.

func init() {
	register(commitActions()...)
	register(branchActions()...)
	register(syncActions()...)
	register(resolveActions()...)
	register(commitRowActions()...)
	register(worktreeActions()...)
	register(markActions()...) // before the single-file variants
	register(stageActions()...)
	register(stashActions()...)
	register(historyActions()...)
}

func worktreeActions() []action {
	return []action{
		{id: "worktree.show", cat: "Worktree", key: "W", on: onRepo, when: hasRepo, name: named("Show this repo's worktrees"),
			run: func(c *actx) tea.Cmd { return c.m.openTrees(c.repo) }},
		{id: "worktree.show-all", cat: "Worktree", key: "^t", on: onList, name: named("Show all worktrees"),
			run: func(c *actx) tea.Cmd { return c.m.openTrees("") }},
		{id: "worktree.switch", cat: "Worktree", on: onAny, when: hasRepo,
			name: named("Switch worktree…"),
			run:  func(c *actx) tea.Cmd { return c.m.worktreePicker(c.repo) }},
		{id: "worktree.new", cat: "Worktree", on: onAny, when: hasRepo,
			name: named("New worktree…"),
			run:  func(c *actx) tea.Cmd { return c.m.newWorktreePrompt(c.repo) }},
		{id: "worktree.remove", cat: "Worktree", on: onAny, when: hasRepo, warn: true,
			name: named("Remove worktree…"),
			run:  func(c *actx) tea.Cmd { return c.m.removeWorktreePicker(c.repo) }},
	}
}

func commitActions() []action {
	unpushedOrLocal := func(c *actx) bool {
		return c.st != nil && (c.st.Ahead > 0 || c.st.Upstream == "")
	}
	return []action{
		{id: "commit.staged-all", cat: "Commit", key: "c", on: onChanges, suggest: func(*actx) bool { return true },
			when: func(c *actx) bool { return len(c.m.stagedRepos()) > 1 },
			name: func(c *actx) string { return fmt.Sprintf("Commit staged files in %d repos…", len(c.m.stagedRepos())) },
			run: func(c *actx) tea.Cmd {
				repos := c.m.stagedRepos()
				c.m.ask(fmt.Sprintf("Commit to %d repos with one message", len(repos)), "enter commit · esc cancel", "", func(m *model, msg string) (tea.Model, tea.Cmd) {
					label := fmt.Sprintf("Committing %d repo%s", len(repos), plural(len(repos)))
					return m, m.forReposNoted("", repos, label, "Committing", "committed", false, func(ctx context.Context, r string) (stepOut, error) {
						hash, err := git.MakeCommit(ctx, r, msg, false)
						if err != nil {
							return stepOut{}, err
						}
						return stepOut{note: hash}, nil
					})
				})
				return nil
			}},
		{id: "commit.create", cat: "Commit", key: "c", on: onRepo,
			suggest: func(c *actx) bool { return c.screen == onChanges },
			when:    func(c *actx) bool { s, _, _, _, _ := c.counts(); return hasRepo(c) && s > 0 },
			name: func(c *actx) string {
				s, _, _, _, _ := c.counts()
				return fmt.Sprintf("Commit %d staged file%s…", s, plural(s))
			},
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.commitPrompt(c.repo, false)) }},
		{id: "commit.all", cat: "Commit", key: "c", on: onRepo, name: named("Commit all changes…"),
			when: func(c *actx) bool { return hasRepo(c) && c.st != nil && c.st.Dirty() },
			run:  func(c *actx) tea.Cmd { return call(c.m, c.m.commitAllPrompt(c.repo)) }},
		{id: "commit.amend", cat: "Commit", on: onRepo, when: func(c *actx) bool { return hasRepo(c) && unpushedOrLocal(c) }, name: named("Amend last commit…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.commitPrompt(c.repo, true)) }},
		{id: "commit.undo", cat: "Commit", on: onRepo, when: func(c *actx) bool { return hasRepo(c) && unpushedOrLocal(c) }, name: named("Undo last commit (keep its changes)"),
			confirm: func(*actx) string { return "Undo the last commit and keep its changes staged?" },
			run:     gitOp("undid last commit", git.UndoCommit)},
	}
}

// gitKeys are the git shortcuts on every repo screen: f fetch, U pull,
// P push, B switch branch, - previous branch, S stash.
func branchActions() []action {
	cur := func(c *actx) string { return c.m.branchOf(c.repo) }
	onBranch := func(c *actx) bool { return hasRepo(c) && c.st != nil && !c.st.Detached }
	return []action{
		{id: "branch.switch", cat: "Branch", key: "B", on: onRepo, when: hasRepo, name: named("Switch branch…"),
			run: func(c *actx) tea.Cmd { return c.m.branchPicker(c.repo) }},
		{id: "branch.switch", cat: "Branch", on: onList, when: hasRepo, name: named("Switch branch…"),
			run: func(c *actx) tea.Cmd { return c.m.branchPicker(c.repo) }},
		{id: "branch.previous", cat: "Branch", key: "-", on: onRepo, when: hasRepo, name: named("Switch to previous branch"),
			run: gitOp("switched to previous branch", git.SwitchPrevious)},
		{id: "branch.new", cat: "Branch", on: onRepo, when: hasRepo, name: named("New branch…"),
			run: func(c *actx) tea.Cmd {
				repo := c.repo
				c.m.ask("New branch from "+cur(c), "enter create · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
					return m, m.op(repo, "switched to new branch "+v, func(ctx context.Context) error { return git.Switch(ctx, repo, v, true) })
				})
				return nil
			}},
		{id: "branch.rename", cat: "Branch", on: onRepo, when: onBranch,
			name: func(c *actx) string { return "Rename branch " + cur(c) + "…" },
			run: func(c *actx) tea.Cmd {
				repo := c.repo
				c.m.ask("Rename branch "+cur(c), "enter rename · esc cancel", cur(c), func(m *model, v string) (tea.Model, tea.Cmd) {
					return m, m.op(repo, "renamed branch to "+v, func(ctx context.Context) error { return git.RenameBranch(ctx, repo, v) })
				})
				return nil
			}},
		{id: "branch.merge", cat: "Branch", on: onRepo, when: onBranch,
			name: func(c *actx) string { return "Merge a branch into " + cur(c) + "…" },
			run:  func(c *actx) tea.Cmd { return c.m.mergePicker(c.repo) }},
		{id: "branch.rebase", cat: "Branch", on: onRepo, when: onBranch,
			name: func(c *actx) string { return "Rebase " + cur(c) + " onto a branch…" },
			run:  func(c *actx) tea.Cmd { return c.m.rebasePicker(c.repo) }},
		{id: "branch.delete", cat: "Branch", on: onRepo, when: hasRepo, name: named("Delete a branch…"),
			run: func(c *actx) tea.Cmd { return c.m.deletePicker(c.repo) }},
		{id: "branch.clean-up", cat: "Branch", on: onRepo, when: hasRepo, name: named("Clean up merged and gone branches…"),
			run: func(c *actx) tea.Cmd { return c.m.cleanUpBranches(c.repo) }},
		{id: "branch.compare", cat: "Branch", on: onRepo, when: hasRepo, name: named("Compare with branch base"),
			run: func(c *actx) tea.Cmd { return c.m.openCompareWithBase(c.repo) }},
		{id: "branch.details", cat: "Branch", on: onRepo, when: hasRepo, name: named("Branch & sync details…"),
			run: func(c *actx) tea.Cmd { return c.m.openBranchPopup() }},
		{id: "copy.branch", cat: "Copy", on: onRepo, when: onBranch,
			name: func(c *actx) string { return "Copy branch name  " + cur(c) },
			run:  func(c *actx) tea.Cmd { return c.m.copy(cur(c)) }},
	}
}

func syncActions() []action {
	behind := func(c *actx) int { _, _, _, _, b := c.counts(); return b }
	ahead := func(c *actx) int { _, _, _, a, _ := c.counts(); return a }
	diverged := func(c *actx) bool {
		return hasRepo(c) && c.st != nil && c.st.Upstream != "" && ahead(c) > 0 && behind(c) > 0
	}
	return []action{
		{id: "git.fetch", cat: "Sync", on: onList, when: hasRepo, name: named("Fetch"),
			run: func(c *actx) tea.Cmd { return c.m.fetch(c.repo) }},
		{id: "git.fetch", cat: "Sync", key: "f", on: onRepo, when: hasRepo, name: named("Fetch"),
			run: func(c *actx) tea.Cmd { return c.m.fetch(c.repo) }},
		{id: "git.pull", cat: "Sync", key: "U", when: func(c *actx) bool { return hasRepo(c) && !diverged(c) },
			suggest: func(c *actx) bool { return behind(c) > 0 && ahead(c) == 0 },
			name: func(c *actx) string {
				if b := behind(c); b > 0 {
					return fmt.Sprintf("Pull %d commit%s (fast-forward)", b, plural(b))
				}
				return "Pull (fast-forward only)"
			},
			run: gitOp("pulled", git.Pull)},
		// With new commits on both sides a fast-forward fails, so U rebases.
		{id: "git.pull-rebase", cat: "Sync", key: "U", when: diverged, suggest: diverged,
			name: func(c *actx) string {
				return fmt.Sprintf("Pull %d commit%s with rebase…", behind(c), plural(behind(c)))
			},
			confirm: func(c *actx) string {
				return fmt.Sprintf("Both sides have new commits. Pull %d and put your %d on top? On conflicts nothing changes.", behind(c), ahead(c))
			},
			run: gitOp("rebased", git.PullRebase)},
		{id: "git.pull-rebase", cat: "Sync", when: func(c *actx) bool { return hasRepo(c) && !diverged(c) },
			name: func(c *actx) string {
				if b := behind(c); b > 0 {
					return fmt.Sprintf("Pull %d commit%s with rebase", b, plural(b))
				}
				return "Pull with rebase"
			},
			run: gitOp("rebased", git.PullRebase)},
		{id: "git.push", cat: "Sync", key: "P",
			suggest: func(c *actx) bool { return (c.screen == onChanges || c.screen == onLog) && !diverged(c) },
			when: func(c *actx) bool {
				return hasRepo(c) && c.st != nil && (ahead(c) > 0 || c.st.Upstream == "") && !c.st.Detached
			},
			name: func(c *actx) string {
				if c.st.Upstream == "" {
					return "Push and set upstream…"
				}
				return fmt.Sprintf("Push %d commit%s…", ahead(c), plural(ahead(c)))
			},
			confirm: func(c *actx) string { return c.m.pushQuestion(c.repo, ahead(c), c.st.Upstream == "") },
			run: func(c *actx) tea.Cmd {
				setUp := c.st.Upstream == ""
				return gitOp("pushed", func(ctx context.Context, r string) error { return git.Push(ctx, r, setUp) })(c)
			}},
		{id: "git.force-push", cat: "Sync", when: diverged,
			name: func(c *actx) string {
				return fmt.Sprintf("Force push %d commit%s (with lease)…", ahead(c), plural(ahead(c)))
			},
			confirm: func(c *actx) string {
				return fmt.Sprintf("Overwrite %s with your %d commit%s? Its %d commit%s that you don't have are dropped. Refused if someone pushed since your last fetch.",
					c.st.Upstream, ahead(c), plural(ahead(c)), behind(c), plural(behind(c)))
			},
			run: gitOp("force pushed", git.ForcePush)},
	}
}

// resolveActions back out of, or finish, a merge, rebase, cherry-pick, or
// revert that stopped on conflicts.
func resolveActions() []action {
	inOp := func(c *actx) bool { return hasRepo(c) && c.inProgress() != "" }
	return []action{
		{id: "resolve.take", cat: "Resolve", key: "t", on: onChanges, when: onConflict, suggest: onConflict,
			name: named("Keep ours, theirs, or both…"),
			run:  func(c *actx) tea.Cmd { c.m.openSides(c); return nil }},
		{id: "resolve.abort", cat: "Resolve", on: onRepo, when: inOp, suggest: inOp,
			name:    func(c *actx) string { return "Abort " + c.inProgress() + "…" },
			confirm: func(c *actx) string { return "Abort the " + c.inProgress() + " and go back to where you were?" },
			run: func(c *actx) tea.Cmd {
				op := c.inProgress()
				return gitOp("aborted "+op, func(ctx context.Context, r string) error { return git.AbortOp(ctx, r, op) })(c)
			}},
		{id: "resolve.continue", cat: "Resolve", on: onRepo, suggest: inOp,
			when: func(c *actx) bool { return inOp(c) && c.st != nil && !c.st.Conflicted() },
			name: func(c *actx) string { return "Continue " + c.inProgress() },
			run: func(c *actx) tea.Cmd {
				op := c.inProgress()
				return gitOp("continued "+op, func(ctx context.Context, r string) error { return git.ContinueOp(ctx, r, op) })(c)
			}},
	}
}

// commitRowActions work on the commit selected in Log.
func commitRowActions() []action {
	hash := func(c *actx) string { return c.row.commit.Hash }
	return []action{
		{id: "commit.revert", cat: "Commit", on: onLog, when: onOwnCommit,
			name:    func(c *actx) string { return "Revert commit  " + hash(c) + "…" },
			confirm: func(c *actx) string { return "Add a commit that undoes " + hash(c) + " " + c.row.commit.Subject + "?" },
			run: func(c *actx) tea.Cmd {
				h := hash(c)
				return gitOp("reverted "+h, func(ctx context.Context, r string) error { return git.Revert(ctx, r, h) })(c)
			}},
		{id: "commit.reset", cat: "Commit", on: onLog, when: onOwnCommit,
			name: func(c *actx) string { return "Reset branch to  " + hash(c) + " (keep changes)…" },
			confirm: func(c *actx) string {
				q := fmt.Sprintf("Move %s back to %s? Changes from later commits stay in your working tree, unstaged.", c.m.branchOf(c.repo), hash(c))
				if !c.row.ahead {
					q += " Pushed commits would need a force push."
				}
				return q
			},
			run: func(c *actx) tea.Cmd {
				h := hash(c)
				return gitOp("reset to "+h, func(ctx context.Context, r string) error { return git.ResetTo(ctx, r, h, false) })(c)
			}},
		{id: "branch.new-from-commit", cat: "Branch", on: onLog, when: onCommit,
			name: func(c *actx) string { return "New branch from  " + hash(c) + "…" },
			run: func(c *actx) tea.Cmd {
				repo, h := c.repo, hash(c)
				c.m.ask("New branch from "+h, "enter create · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
					return m, m.op(repo, "switched to new branch "+v, func(ctx context.Context) error { return git.NewBranchAt(ctx, repo, v, h) })
				})
				return nil
			}},
		{id: "copy.commit-message", cat: "Copy", on: onLog, when: onCommit,
			name: func(c *actx) string { return "Copy commit message  " + hash(c) },
			run:  func(c *actx) tea.Cmd { return c.m.copy(git.CommitMessage(context.Background(), c.repo, hash(c))) }},
	}
}

func stageActions() []action {
	unstagedFile := func(c *actx) bool { return c.file() && canStage(c.row) }
	discardable := func(c *actx) bool { return c.file() && canDiscard(c.row) && !anyMarked(c) }
	fileName := func(c *actx) string { return filepath.Base(c.row.file.Path) }
	modified := func(c *actx) int { _, mo, _, _, _ := c.counts(); return mo }
	untracked := func(c *actx) int { _, _, u, _, _ := c.counts(); return u }
	return []action{
		{id: "stage.toggle", cat: "Stage", key: "space", on: onChanges, when: func(c *actx) bool { return c.file() },
			suggest: func(c *actx) bool { s, _, _, _, _ := c.counts(); return unstagedFile(c) && s == 0 },
			name: func(c *actx) string {
				if c.row.sec == secStaged {
					return "Unstage file  " + fileName(c)
				}
				if c.row.sec == secConflict {
					return "Mark as resolved  " + fileName(c)
				}
				return "Stage file  " + fileName(c)
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleStage(c.row.sec != secStaged) }},
		// s and u act on the hunk in the diff (below), else on the file.
		{id: "stage.stage", cat: "Stage", key: "s", on: onChanges, hidden: true,
			when: func(c *actx) bool { return unstagedFile(c) && !hunkable(c) },
			name: named("Stage file"), run: func(c *actx) tea.Cmd { return c.m.toggleStage(true) }},
		{id: "stage.unstage", cat: "Stage", key: "u", on: onChanges, hidden: true,
			when: func(c *actx) bool { return c.file() && c.row.sec == secStaged && !hunkable(c) },
			name: named("Unstage file"), run: func(c *actx) tea.Cmd { return c.m.toggleStage(false) }},
		{id: "stage.stage", cat: "Stage", key: "s", on: onChanges,
			when: func(c *actx) bool { return unstagedFile(c) && hunkable(c) },
			name: func(c *actx) string { return "Stage " + c.m.partName() }, run: hunkAction("staged", true, false)},
		{id: "stage.unstage", cat: "Stage", key: "u", on: onChanges,
			when: func(c *actx) bool { return c.file() && c.row.sec == secStaged && hunkable(c) },
			name: func(c *actx) string { return "Unstage " + c.m.partName() }, run: hunkAction("unstaged", true, true)},
		{id: "stage.discard", cat: "Stage", key: "D", on: onChanges,
			when:    func(c *actx) bool { return discardable(c) && hunkable(c) },
			name:    func(c *actx) string { return "Discard " + c.m.partName() + "…" },
			confirm: func(c *actx) string { return "Discard the " + c.m.partName() + " in " + fileName(c) + "? z undoes it." },
			run:     hunkAction("discarded", false, true)},
		{id: "stage.discard", cat: "Stage", key: "D", on: onChanges, when: discardable, name: named("Discard changes in file…"),
			confirm: func(c *actx) string { return discardQuestion([]fileRow{c.row}) },
			run:     func(c *actx) tea.Cmd { return c.m.discardRows([]fileRow{c.row}) }},
		{id: "stage.undo-discard", cat: "Stage", key: "z", on: onChanges | onLog | onFiles,
			when: func(c *actx) bool { _, ok := c.m.rev.LastUndo(c.repo); return hasRepo(c) && ok },
			name: func(c *actx) string {
				u, _ := c.m.rev.LastUndo(c.repo)
				return "Undo: " + u.What
			},
			run: func(c *actx) tea.Cmd { return c.m.undoDiscard(c.repo) }},
		{id: "stage.toggle", cat: "Stage", on: onFiles,
			when: func(c *actx) bool {
				if !hasRepo(c) {
					return false
				}
				_, _, ok := c.m.selectedGitFile()
				return ok
			},
			name: func(c *actx) string {
				f, staged, _ := c.m.selectedGitFile()
				if staged && f.Y == '.' {
					return "Unstage file  " + filepath.Base(f.Path)
				}
				return "Stage file  " + filepath.Base(f.Path)
			},
			run: func(c *actx) tea.Cmd {
				f, staged, ok := c.m.selectedGitFile()
				if !ok {
					return nil
				}
				if staged && f.Y == '.' {
					return gitOp("unstaged "+filepath.Base(f.Path), func(ctx context.Context, r string) error { return git.Unstage(ctx, r, f) })(c)
				}
				return gitOp("staged "+filepath.Base(f.Path), func(ctx context.Context, r string) error { return git.Stage(ctx, r, f.Path) })(c)
			}},
		{id: "stage.discard", cat: "Stage", on: onFiles,
			when: func(c *actx) bool {
				if !hasRepo(c) {
					return false
				}
				f, staged, ok := c.m.selectedGitFile()
				return ok && (!staged || f.Y != '.')
			},
			name: named("Discard changes in file…"),
			confirm: func(c *actx) string {
				f, _, _ := c.m.selectedGitFile()
				if f.Untrack {
					return "Delete untracked " + filepath.Base(f.Path) + "? z undoes it."
				}
				return "Discard changes in " + filepath.Base(f.Path) + "? z undoes it."
			},
			run: func(c *actx) tea.Cmd {
				f, _, ok := c.m.selectedGitFile()
				if !ok {
					return nil
				}
				repo := c.repo
				return c.m.discardOp(repo, "discarded "+filepath.Base(f.Path), func(ctx context.Context) error { return git.Discard(ctx, repo, f) })
			}},
		{id: "stage.all", cat: "Stage", on: onRepo, when: func(c *actx) bool { return hasRepo(c) && (c.st == nil || modified(c)+untracked(c) > 0) }, name: named("Stage all changes"), run: gitOp("staged all", git.StageAll)},
		{id: "stage.unstage-all", cat: "Stage", on: onRepo, when: func(c *actx) bool { s, _, _, _, _ := c.counts(); return hasRepo(c) && (c.st == nil || s > 0) }, name: named("Unstage all"), run: gitOp("unstaged all", git.UnstageAll)},
		{id: "stage.discard-all", cat: "Stage", when: func(c *actx) bool { return c.st != nil && modified(c) > 0 },
			name: named("Discard all unstaged changes…"),
			confirm: func(c *actx) string {
				return fmt.Sprintf("Discard unstaged changes in %d file%s of %s? Staged changes and untracked files stay. z undoes it.",
					modified(c), plural(modified(c)), filepath.Base(c.repo))
			},
			run: discardAll("discarded unstaged changes", false)},
		{id: "stage.discard-all-untracked", cat: "Stage", when: func(c *actx) bool { return c.st != nil && untracked(c) > 0 },
			name: named("Discard all unstaged changes and untracked files…"),
			confirm: func(c *actx) string {
				return fmt.Sprintf("Discard unstaged changes in %d file%s and delete %d untracked file%s in %s? Staged changes stay. z undoes it.",
					modified(c), plural(modified(c)), untracked(c), plural(untracked(c)), filepath.Base(c.repo))
			},
			run: discardAll("discarded unstaged changes and untracked files", true)},
	}
}

// hunkable: the diff has focus on a file with hunks (not a new file or preview mode).
func hunkable(c *actx) bool {
	return !c.m.changesPreview && c.m.focusDiff && c.file() && c.row.sec != secConflict && !c.row.file.Untrack && c.m.dd != nil && c.m.dv != nil
}

func discardAll(done string, untracked bool) func(*actx) tea.Cmd {
	return func(c *actx) tea.Cmd {
		repo := c.repo
		return c.m.discardOp(repo, done, func(ctx context.Context) error { return git.DiscardUnstaged(ctx, repo, untracked) })
	}
}

// hunkAction stages, unstages, or discards the selected lines or the hunk
// under the diff cursor. The patch is what is on screen, so nothing unseen
// is ever staged.
func hunkAction(verb string, cached, reverse bool) func(*actx) tea.Cmd {
	return func(c *actx) tea.Cmd {
		m := c.m
		if m.dv == nil || m.dd == nil || (c.hasRow && m.shownRow != rowKey(c.row)) {
			m.flash = "the diff is still loading"
			return nil
		}
		patch, err := m.partPatch(reverse)
		if err != nil {
			m.flash = err.Error()
			return nil
		}
		repo, done := c.repo, verb+" "+m.partName()
		m.dsel = -1
		apply := func(ctx context.Context) error { return git.ApplyHunk(ctx, repo, patch, cached, reverse) }
		if !cached {
			return m.discardOp(repo, done+" in "+filepath.Base(c.row.file.Path), apply)
		}
		return m.op(repo, done, apply)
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
		{id: "stash.push", cat: "Stash", key: "S", on: onRepo, when: hasRepo, name: named("Stash changes…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.stashPrompt(c.repo, false)) }},
		{id: "stash.push-staged", cat: "Stash", on: onRepo, when: hasRepo, name: named("Stash staged only…"),
			run: func(c *actx) tea.Cmd { return call(c.m, c.m.stashPrompt(c.repo, true)) }},
		{id: "stash.pop", cat: "Stash", on: onChanges, when: onStash, suggest: onStash,
			name: func(c *actx) string { return fmt.Sprintf("Pop stash@{%d}", idx(c)) }, run: stashOp("pop", "popped stash")},
		{id: "stash.apply", cat: "Stash", on: onChanges, when: onStash,
			name: func(c *actx) string { return fmt.Sprintf("Apply stash@{%d}", idx(c)) }, run: stashOp("apply", "applied stash")},
		{id: "stash.drop", cat: "Stash", on: onChanges, when: onStash,
			name:    func(c *actx) string { return fmt.Sprintf("Drop stash@{%d}…", idx(c)) },
			confirm: func(c *actx) string { return fmt.Sprintf("Drop stash@{%d}? It cannot be undone.", idx(c)) },
			run:     stashOp("drop", "dropped stash")},
		{id: "stash.pop", cat: "Stash", on: onRepo,
			when: func(c *actx) bool { return hasRepo(c) && !onStash(c) && c.gi != nil && len(c.gi.stashes) > 0 },
			name: named("Pop latest stash"), run: stashOp("pop", "popped stash")},
	}
}

func historyActions() []action {
	return []action{
		{id: "history.file", cat: "History", on: onDiff, when: func(c *actx) bool { return c.m.cursorPath() != "" },
			name: func(c *actx) string { return "File history  " + filepath.Base(c.m.cursorPath()) },
			run: func(c *actx) tea.Cmd {
				gi := c.m.gitInfo(c.repo)
				gi.path, gi.n = c.m.cursorPath(), historyPage
				c.m.selKey = ""
				delete(c.m.cmp, c.repo)
				return c.m.openView(c.repo, true, "log")
			}},
		{id: "history.file", cat: "History", on: onFiles | onSearch, when: func(c *actx) bool { return hasRepo(c) && c.m.pv.relPath != "" },
			name: func(c *actx) string { return "File history  " + filepath.Base(c.m.pv.relPath) },
			run: func(c *actx) tea.Cmd {
				gi := c.m.gitInfo(c.repo)
				gi.path, gi.n = c.m.pv.relPath, historyPage
				c.m.selKey = ""
				delete(c.m.cmp, c.repo)
				return c.m.openView(c.repo, true, "log")
			}},
		{id: "history.blame", cat: "History", on: onRepo,
			when: func(c *actx) bool {
				if !hasRepo(c) {
					return false
				}
				switch c.screen {
				case onFiles:
					if c.m.filesDiff {
						_, n := c.m.cursorText()
						return n > 0
					}
					return c.m.pv.doc != nil && c.m.pv.doc.NumWidth > 0 && c.m.pv.relPath != "" && c.m.pv.doc.LineAt(c.m.pv.cur) > 0
				case onSearch:
					return c.m.pv.doc != nil && c.m.pv.doc.NumWidth > 0 && c.m.pv.relPath != "" && c.m.pv.doc.LineAt(c.m.pv.cur) > 0
				default:
					_, n := c.m.cursorText()
					return c.file() && !c.row.file.Untrack && n > 0
				}
			},
			name: named("Blame line"),
			run: func(c *actx) tea.Cmd {
				switch c.screen {
				case onFiles:
					c.m.fs.focusPreview = true
				case onSearch:
					c.m.sr.focusRight = true
				default:
					c.m.focusDiff = true
				}
				c.m.blameFor = ""
				return c.m.blameNow()
			}},
		{id: "history.full", cat: "History", on: onLog, suggest: func(*actx) bool { return true },
			when: func(c *actx) bool { return comparing(c) || c.gi != nil && c.gi.path != "" },
			name: named("Show full branch history"),
			run: func(c *actx) tea.Cmd {
				gi := c.m.gitInfo(c.repo)
				gi.path, gi.n = "", historyPage
				if comparing(c) {
					return c.m.closeComparison(c.repo)
				}
				return c.m.requestGitInfo(c.repo)
			}},
		{id: "copy.commit-hash", cat: "Copy", on: onLog, suggest: func(*actx) bool { return true },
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
