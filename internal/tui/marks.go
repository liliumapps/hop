package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/review"
)

// Selecting several files in Changes: V marks a file, and the keys that act on
// a file then act on all of them, while the list has the focus.

// marked lists the selected files, in order (none while the diff has focus).
func (m *model) marked() []fileRow {
	if m.mode != modeChanges || m.focusDiff || len(m.marks) == 0 {
		return nil
	}
	var out []fileRow
	for _, r := range m.rows {
		if _, ok := m.marks[rowKey(r)]; ok && r.isFile() {
			out = append(out, r)
		}
	}
	return out
}

func anyMarked(c *actx) bool { return len(c.m.marked()) > 0 }

// markRow selects or deselects the file under the cursor and moves on.
func (m *model) markRow() tea.Cmd {
	r, ok := m.currentRow()
	if !ok || !r.isFile() {
		return nil
	}
	if m.marks == nil {
		m.marks = map[string]string{}
	}
	if k := rowKey(r); m.isMarked(r) {
		delete(m.marks, k)
	} else {
		seen, known := m.shownPrint(r)
		if !known {
			seen = git.Fingerprint(r.repo, r.file.Path)
		}
		m.marks[k] = seen
	}
	if i := m.ccur + 1; i < len(m.rows) && m.rows[i].isFile() {
		return m.selectFile(1)
	}
	return nil
}

func (m *model) isMarked(r fileRow) bool {
	_, ok := m.marks[rowKey(r)]
	return ok
}

// pruneMarks forgets the selected files that left the list.
func (m *model) pruneMarks() {
	if len(m.marks) == 0 {
		return
	}
	keep := map[string]string{}
	for _, r := range m.rows {
		if r.isFile() {
			if seen, ok := m.marks[rowKey(r)]; ok {
				keep[rowKey(r)] = seen
			}
		}
	}
	m.marks = keep
}

func countFiles(n int) string { return fmt.Sprintf("%d file%s", n, plural(n)) }

// pick is the rows that want holds for.
func pick(rows []fileRow, want func(fileRow) bool) []fileRow {
	var out []fileRow
	for _, r := range rows {
		if want(r) {
			out = append(out, r)
		}
	}
	return out
}

func isStaged(r fileRow) bool     { return r.sec == secStaged }
func canStage(r fileRow) bool     { return r.isFile() && r.sec != secStaged }
func canDiscard(r fileRow) bool   { return r.sec == secChanges }
func canIgnore(r fileRow) bool    { return r.isFile() && r.file.Untrack }
func fileOf(r fileRow) string     { return filepath.Base(r.file.Path) }
func (c *actx) marked() []fileRow { return c.m.marked() }

// byRepo runs do for each repository that has files in rows.
func byRepo(rows []fileRow, do func(repo string, rows []fileRow) tea.Cmd) tea.Cmd {
	var cmds []tea.Cmd
	seen := map[string]bool{}
	for _, r := range rows {
		if !seen[r.repo] {
			seen[r.repo] = true
			cmds = append(cmds, do(r.repo, pick(rows, func(x fileRow) bool { return x.repo == r.repo })))
		}
	}
	return tea.Batch(cmds...)
}

func rowsName(rows []fileRow) string {
	if len(rows) == 1 {
		return fileOf(rows[0])
	}
	return countFiles(len(rows))
}

// stageRows stages files, except those that changed after they were seen.
// Files that still have conflict markers are asked about first.
func (m *model) stageRows(rows []fileRow) tea.Cmd {
	open := pick(rows, func(r fileRow) bool {
		return r.sec == secConflict && len(git.FileConflicts(r.repo, r.file.Path)) > 0
	})
	if len(open) == 0 {
		return m.stageNow(rows)
	}
	q := rowsName(open) + " still has conflicts. Stage it as resolved anyway?"
	if len(open) > 1 {
		q = rowsName(open) + " still have conflicts. Stage them as resolved anyway?"
	}
	m.confirm(q, func(m *model) (tea.Model, tea.Cmd) { return m, m.stageNow(rows) })
	return nil
}

func (m *model) stageNow(rows []fileRow) tea.Cmd {
	seen := map[string]string{}
	for _, r := range rows {
		if fp, ok := m.marks[rowKey(r)]; ok {
			seen[rowKey(r)] = fp
			delete(m.marks, rowKey(r))
		} else if fp, ok := m.shownPrint(r); ok {
			seen[rowKey(r)] = fp
		}
	}
	return byRepo(rows, func(repo string, rows []fileRow) tea.Cmd {
		return m.op(repo, "staged "+rowsName(rows), func(ctx context.Context) error {
			var moved []string
			for _, r := range rows {
				if fp, ok := seen[rowKey(r)]; ok && git.Fingerprint(repo, r.file.Path) != fp {
					moved = append(moved, fileOf(r))
					continue
				}
				if err := git.Stage(ctx, repo, r.file.Path); err != nil {
					return err
				}
			}
			switch {
			case len(moved) == 0:
				return nil
			case len(rows) == 1:
				return errors.New("it changed after you saw it. Check the updated diff, then stage again")
			}
			return fmt.Errorf("%s changed after you selected them; the rest is staged", strings.Join(moved, ", "))
		})
	})
}

func (m *model) unstageRows(rows []fileRow) tea.Cmd {
	return byRepo(rows, func(repo string, rows []fileRow) tea.Cmd {
		return m.op(repo, "unstaged "+rowsName(rows), func(ctx context.Context) error {
			for _, r := range rows {
				if err := git.Unstage(ctx, repo, r.file); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

func (m *model) discardRows(rows []fileRow) tea.Cmd {
	return byRepo(rows, func(repo string, rows []fileRow) tea.Cmd {
		return m.discardOp(repo, "discarded "+rowsName(rows), func(ctx context.Context) error {
			for _, r := range rows {
				if err := git.Discard(ctx, repo, r.file); err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// discardQuestion says what is lost, and that it can be undone.
func discardQuestion(rows []fileRow) string {
	added := len(pick(rows, canIgnore))
	changed := len(rows) - added
	q := ""
	switch {
	case added == 0:
		q = "Discard changes in " + rowsName(rows)
	case changed == 0:
		q = "Delete untracked " + rowsName(rows)
	default:
		q = fmt.Sprintf("Discard changes in %s and delete %d untracked", countFiles(changed), added)
	}
	return q + "? z undoes it."
}

// markReviewed marks the selected files as reviewed, or not when all are.
func (m *model) markReviewed(rows []fileRow) tea.Cmd {
	todo := pick(rows, func(r fileRow) bool { return !m.fileReviewed(r.repo, r.file.Path) })
	for _, r := range todo {
		m.markFile(r, m.marks[rowKey(r)])
	}
	if len(todo) == 0 {
		for _, r := range rows {
			m.saved(m.rev.Unmark(r.repo, r.file.Path, nil))
		}
	}
	m.syncDone()
	m.marks = nil
	return nil
}

// markedNotes is an empty comment on each selected file.
func markedNotes(rows []fileRow) []review.Note {
	var out []review.Note
	for _, r := range rows {
		n := review.Note{Repo: r.repo, Path: r.file.Path, Ref: r.file.Path}
		if len(out) == 0 || out[len(out)-1] != n { // staged and unstaged parts are neighbours only sometimes
			out = append(out, n)
		}
	}
	return out
}

func markActions() []action {
	return []action{
		{id: "stage.select", cat: "Stage", key: "V", on: onChanges,
			when: func(c *actx) bool { return c.file() && !c.m.focusDiff },
			name: func(c *actx) string {
				if c.m.isMarked(c.row) {
					return "Deselect the file"
				}
				return "Select several files"
			},
			run: func(c *actx) tea.Cmd { return c.m.markRow() }},
		{id: "stage.toggle", cat: "Stage", key: "space", on: onChanges, when: anyMarked, suggest: anyMarked,
			name: func(c *actx) string {
				if rows := pick(c.marked(), canStage); len(rows) > 0 {
					return "Stage " + countFiles(len(rows))
				}
				return "Unstage " + countFiles(len(c.marked()))
			},
			run: func(c *actx) tea.Cmd {
				if rows := pick(c.marked(), canStage); len(rows) > 0 {
					return c.m.stageRows(rows)
				}
				return c.m.unstageRows(c.marked())
			}},
		{id: "stage.stage", cat: "Stage", key: "s", on: onChanges, hidden: true, when: anyMarked, name: named("Stage the selected files"),
			run: func(c *actx) tea.Cmd { return c.m.stageRows(pick(c.marked(), canStage)) }},
		{id: "stage.unstage", cat: "Stage", key: "u", on: onChanges, hidden: true, when: anyMarked, name: named("Unstage the selected files"),
			run: func(c *actx) tea.Cmd { return c.m.unstageRows(pick(c.marked(), isStaged)) }},
		{id: "stage.discard", cat: "Stage", key: "D", on: onChanges,
			when: func(c *actx) bool { return len(pick(c.marked(), canDiscard)) > 0 },
			name: func(c *actx) string {
				return "Discard changes in " + countFiles(len(pick(c.marked(), canDiscard))) + "…"
			},
			confirm: func(c *actx) string { return discardQuestion(pick(c.marked(), canDiscard)) },
			run:     func(c *actx) tea.Cmd { return c.m.discardRows(pick(c.marked(), canDiscard)) }},
		// With only staged or conflicted files, D must not fall through to the file under the cursor.
		{id: "stage.discard", cat: "Stage", key: "D", on: onChanges, hidden: true, when: anyMarked, name: named("Discard"),
			run: func(c *actx) tea.Cmd {
				c.m.flash = "nothing to discard: unstage staged files first (u), or take a side of a conflict (t)"
				return nil
			}},
	}
}
