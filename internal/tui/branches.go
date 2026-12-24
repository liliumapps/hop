package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
)

// Branch pickers: switch, merge, rebase, and delete all choose from the same
// list of local and remote branches, loaded in the background with the
// repo's git info (see requestGitInfo) and loaded on demand when not cached.

// branchListMsg carries branches loaded for a picker when none were cached.
type branchListMsg struct {
	repo     string
	branches []git.Branch
	err      error
}

// branchWait is a picker waiting for its branches to load.
type branchWait struct {
	repo string
	open func(m *model, bs []git.Branch)
}

// withBranches calls open with the repo's branches: at once from the cache
// (refreshing it), or once they load.
func (m *model) withBranches(repo string, open func(m *model, bs []git.Branch)) tea.Cmd {
	if g := m.gits[repo]; g != nil && g.loaded && g.branches != nil {
		open(m, g.branches)
		return m.requestGitInfo(repo)
	}
	m.flash = "loading branches…"
	m.branchWant = &branchWait{repo: repo, open: open}
	return func() tea.Msg {
		bs, err := git.AllBranches(context.Background(), repo)
		return branchListMsg{repo, bs, err}
	}
}

func (m *model) finishBranchList(msg branchListMsg) tea.Cmd {
	w := m.branchWant
	m.branchWant = nil
	if msg.err != nil {
		if w != nil && w.repo == msg.repo {
			m.flash = msg.err.Error()
		}
		return nil
	}
	m.gitInfo(msg.repo).branches = msg.branches
	if w != nil && w.repo == msg.repo && !m.pal.open && !m.prompt.active && !m.comp.active {
		m.flash = ""
		w.open(m, msg.branches)
	}
	return nil
}

// branchFilter picks which branches a picker lists.
type branchFilter uint8

const (
	branchesAll   branchFilter = iota // local and remote
	branchesLocal                     // local only
)

// pickBranch opens a picker over the repo's branches other than the current
// one and runs pick on the chosen branch.
func (m *model) pickBranch(repo, title string, which branchFilter, pick func(m *model, b git.Branch) tea.Cmd) tea.Cmd {
	return m.withBranches(repo, func(m *model, bs []git.Branch) {
		cur := m.branchOf(repo)
		var cs []command
		for _, b := range bs {
			b := b
			if b.Remote == "" && b.Name == cur || which == branchesLocal && b.Remote != "" {
				continue
			}
			cat := "Local"
			if b.Remote != "" {
				cat = "Remote"
			}
			hint := ""
			if !b.When.IsZero() {
				hint = git.Ago(b.When)
			}
			cs = append(cs, command{cat: cat, name: b.Name, key: hint, run: func(m *model) (tea.Model, tea.Cmd) {
				return m, pick(m, b)
			}})
		}
		if len(cs) == 0 {
			m.flash = "no other branches"
			return
		}
		m.openPicker(title, cs)
	})
}

// branchPicker is "Switch branch…".
func (m *model) branchPicker(repo string) tea.Cmd {
	return m.pickBranch(repo, "Switch branch", branchesAll, func(m *model, b git.Branch) tea.Cmd { return m.switchTo(repo, b) })
}

// errCarry reports a switch that local changes blocked.
type errCarry struct{ b git.Branch }

func (errCarry) Error() string { return "your local changes would be overwritten" }

// switchTo checks out b. When local changes block it, hop offers to carry
// them over (stash, switch, reapply).
func (m *model) switchTo(repo string, b git.Branch) tea.Cmd {
	done := "switched to " + b.Name
	if b.Remote != "" {
		done = "switched to " + b.Local + " (tracking " + b.Name + ")"
	}
	return m.op(repo, done, func(ctx context.Context) error {
		err := git.Checkout(ctx, repo, b)
		if err != nil && blockedByChanges(err) {
			return errCarry{b}
		}
		return err
	})
}

func blockedByChanges(err error) bool {
	s := err.Error()
	return strings.Contains(s, "would be overwritten") || strings.Contains(s, "commit your changes or stash") ||
		strings.Contains(s, "Please commit") || strings.Contains(s, "untracked working tree files")
}

// offerCarry follows a switch that local changes blocked.
func (m *model) offerCarry(repo string, err error) bool {
	var ec errCarry
	if !errors.As(err, &ec) {
		return false
	}
	b := ec.b
	m.confirm(fmt.Sprintf("Your changes conflict with %s. Stash them, switch, and reapply them there?", b.Local), func(m *model) (tea.Model, tea.Cmd) {
		return m, m.op(repo, "switched to "+b.Local+" with your changes", func(ctx context.Context) error {
			return git.CheckoutCarrying(ctx, repo, b)
		})
	})
	return true
}

// mergePicker merges a chosen branch into the current one.
func (m *model) mergePicker(repo string) tea.Cmd {
	cur := m.branchOf(repo)
	return m.pickBranch(repo, "Merge into "+cur, branchesAll, func(m *model, b git.Branch) tea.Cmd {
		m.confirm(fmt.Sprintf("Merge %s into %s?", b.Name, cur), func(m *model) (tea.Model, tea.Cmd) {
			return m, m.op(repo, "merged "+b.Name, func(ctx context.Context) error { return git.Merge(ctx, repo, b.Name) })
		})
		return nil
	})
}

// rebasePicker rebases the current branch onto a chosen one.
func (m *model) rebasePicker(repo string) tea.Cmd {
	cur := m.branchOf(repo)
	return m.pickBranch(repo, "Rebase "+cur+" onto", branchesAll, func(m *model, b git.Branch) tea.Cmd {
		m.confirm(fmt.Sprintf("Rebase %s onto %s? Conflicts are aborted and nothing changes.", cur, b.Name), func(m *model) (tea.Model, tea.Cmd) {
			return m, m.op(repo, "rebased onto "+b.Name, func(ctx context.Context) error { return git.RebaseOnto(ctx, repo, b.Name) })
		})
		return nil
	})
}

// deletePicker deletes a local branch, asking again before dropping an
// unmerged one.
func (m *model) deletePicker(repo string) tea.Cmd {
	return m.pickBranch(repo, "Delete branch", branchesLocal, func(m *model, b git.Branch) tea.Cmd {
		name := b.Name
		m.confirm("Delete branch "+name+"?", func(m *model) (tea.Model, tea.Cmd) {
			err := git.DeleteBranch(context.Background(), repo, name, false)
			if err == nil {
				m.flash = "deleted branch " + name
				return m, m.refreshRepo(repo)
			}
			if !strings.Contains(err.Error(), "not fully merged") {
				m.flash = "delete failed: " + err.Error()
				return m, nil
			}
			m.confirm(name+" is not merged. Delete it anyway? Its commits are lost unless another branch has them.", func(m *model) (tea.Model, tea.Cmd) {
				return m, m.op(repo, "deleted branch "+name, func(ctx context.Context) error { return git.DeleteBranch(ctx, repo, name, true) })
			})
			return m, nil
		})
		return nil
	})
}

// cleanUpBranches deletes branches merged into the base or gone on the remote.
func (m *model) cleanUpBranches(repo string) tea.Cmd {
	stale := git.StaleBranches(context.Background(), repo, m.branchOf(repo))
	if len(stale) == 0 {
		m.flash = "no merged or gone branches to clean up"
		return nil
	}
	es := func(n int) string {
		if n == 1 {
			return ""
		}
		return "es"
	}
	q := fmt.Sprintf("Delete %d merged or gone branch%s: %s? Branches whose remote was deleted go even if unmerged.",
		len(stale), es(len(stale)), listSome(stale, 6))
	m.confirm(q, func(m *model) (tea.Model, tea.Cmd) {
		rs := m.state(repo)
		rs.busy = "cleaning branches"
		rs.jobErr = ""
		j, spin := m.startJob(fmt.Sprintf("Cleaning %d branch%s", len(stale), es(len(stale))), 1)
		id := j.id
		return m, tea.Batch(spin, func() tea.Msg {
			ctx := context.Background()
			deleted := 0
			var failures []repoFailure
			for _, b := range stale {
				if err := git.DeleteBranch(ctx, repo, b, false); err != nil {
					if ferr := git.DeleteBranch(ctx, repo, b, true); ferr != nil {
						failures = append(failures, repoFailure{name: b, err: ferr.Error()})
						continue
					}
				}
				deleted++
			}
			if len(failures) == 0 {
				return opMsg{dir: repo, what: fmt.Sprintf("deleted %d branch%s", deleted, es(deleted)), job: id}
			}
			detail := formatFailures(failures, 2)
			head := fmt.Sprintf("deleted %d branch%s", deleted, es(deleted))
			res := fmt.Sprintf("%s · %d failed (%s)", head, len(failures), detail)
			failedAt := 0
			if deleted > 0 {
				failedAt = len(head)
			}
			return opMsg{dir: repo, what: "deleted branches", err: errors.New(detail), job: id, result: res, failedAt: failedAt}
		})
	})
	return nil
}
