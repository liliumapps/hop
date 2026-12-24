package tui

import (
	"context"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/git"
)

// Conflicts: n and N move between them, across files, and t keeps a side of
// the one under the cursor or of the whole file. space then marks the file as
// resolved, as staging it does in git.

func onConflict(c *actx) bool { return c.file() && c.row.sec == secConflict }

// conflictRows are the diff rows where a conflict starts.
func (m *model) conflictRows() []int {
	if m.dv == nil {
		return nil
	}
	var out []int
	for i := 0; i < m.dv.Len(); i++ {
		if text, ok := m.dv.CodeAt(i); ok && strings.HasPrefix(text, "<<<<<<<") && m.dv.KindAt(i) != diffview.Del {
			out = append(out, i)
		}
	}
	return out
}

// jumpConflict goes to the next or previous conflict, here or in another file.
func (m *model) jumpConflict(dir int) tea.Cmd {
	if row, ok := nextRow(m.conflictRows(), m.dcur, dir); ok {
		return m.showRow(row)
	}
	for i := m.ccur + dir; i >= 0 && i < len(m.rows); i += dir {
		if r := m.rows[i]; r.isFile() && r.sec == secConflict {
			m.ccur = i
			m.fixFileCursor(dir)
			return m.selectAndLand(func(m *model) tea.Cmd {
				from := -1
				if dir < 0 {
					from = m.diffLen()
				}
				if row, ok := nextRow(m.conflictRows(), from, dir); ok {
					return m.showRow(row)
				}
				return nil
			})
		}
	}
	m.flash = "no more conflicts this way"
	return nil
}

// nextRow is the first of rows (sorted) after cur, or the last before it.
func nextRow(rows []int, cur, dir int) (int, bool) {
	if dir > 0 {
		for _, r := range rows {
			if r > cur {
				return r, true
			}
		}
		return 0, false
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i] < cur {
			return rows[i], true
		}
	}
	return 0, false
}

// showRow puts the diff cursor on row, with some lines above it in view.
func (m *model) showRow(row int) tea.Cmd {
	m.focusDiff = true
	m.scrollTo(row - m.diffRows()/4)
	m.moveCursor(row)
	return m.blameLater()
}

// landing is what to do once the diff of a newly selected row is on screen.
type landing struct {
	row string
	do  func(*model) tea.Cmd
}

func (m *model) selectAndLand(do func(*model) tea.Cmd) tea.Cmd {
	cmd := m.selectionChanged()
	if m.shownRow == m.selKey && cmd == nil {
		return do(m) // on screen already
	}
	m.land = landing{row: m.selKey, do: do}
	return cmd
}

// sideNames says whose the two sides are. In a rebase git swaps them: "ours"
// is the branch being rebased onto.
func sideNames(op, branch string, c git.Conflict) (ours, theirs string) {
	ours, theirs = c.Ours, c.Theirs
	switch {
	case op == "rebase":
		ours = "what you rebase onto"
		theirs = strings.TrimSpace("your commit " + theirs)
	case ours == "" || ours == "HEAD":
		ours = branch
	}
	name := func(side, who string) string {
		if who == "" {
			return "Keep " + side
		}
		return "Keep " + side + "  (" + who + ")"
	}
	return name("ours", ours), name("theirs", theirs)
}

// openSides offers the sides of the conflict under the cursor and of the file.
func (m *model) openSides(c *actx) {
	repo, path := c.repo, c.row.file.Path
	line := 0
	if m.focusDiff {
		switch {
		case m.changesPreview && m.pv.doc != nil:
			line = m.pv.doc.LineAt(m.pv.cur)
		case !m.changesPreview && m.dv != nil:
			line = m.dv.LineAt(m.dcur)
		}
	}
	all := git.FileConflicts(repo, path)
	var here, last git.Conflict
	for _, x := range all {
		last = x
		if x.Start <= line && line <= x.End {
			here = x
			break
		}
	}
	name := filepath.Base(path)
	take := func(cat, label, done string, fn func(ctx context.Context) error) command {
		return command{cat: cat, name: label, run: func(m *model) (tea.Model, tea.Cmd) {
			m.dsel = -1
			return m, m.discardOp(repo, done, fn)
		}}
	}
	ours, theirs := sideNames(c.inProgress(), m.branchOf(repo), last)
	var cs []command
	if here.Start > 0 {
		one := func(label, side string, s git.Side) {
			cs = append(cs, take("Conflict", label, "took "+side+" for a conflict in "+name, func(context.Context) error {
				return git.TakeConflict(repo, path, here, s)
			}))
		}
		one(ours, "ours", git.Ours)
		one(theirs, "theirs", git.Theirs)
		one("Keep both, ours first", "both", git.Both)
	}
	file := func(label, side string, s git.Side) {
		cs = append(cs, take("File", label, "took "+side+" for "+name, func(ctx context.Context) error {
			return git.TakeFile(ctx, repo, path, s)
		}))
	}
	file(ours, "ours", git.Ours)
	file(theirs, "theirs", git.Theirs)
	m.openPicker("Resolve "+name, cs)
}
