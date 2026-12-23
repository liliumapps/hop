package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/launch"
	"github.com/liliumapps/hop/internal/place"
)

// Deleting a repo or folder from Places moves it to the system trash.

type trashedMsg struct {
	job  int
	dir  string
	err  error
	done func(error) // tells who asked, when set
}

// trashQuestion asks before p goes, and says what would go with it.
func (m *model) trashQuestion(p place.Place) string {
	repos := m.ix.ReposWithin(p.Path) // all that would go, whatever their workspace
	unsaved, unread, linked := 0, 0, 0
	for _, r := range repos {
		rs := m.states[r]
		switch {
		case rs == nil || !rs.loaded || rs.st.Err != nil:
			unread++
		case rs.st.Dirty() || rs.st.Ahead > 0:
			unsaved++
		}
		if es, err := os.ReadDir(filepath.Join(r, ".git", "worktrees")); err == nil {
			linked += len(es)
		}
	}
	var notes []string
	if p.Kind == place.Group {
		notes = append(notes, fmt.Sprintf("%d repo%s", len(repos), plural(len(repos))))
	}
	switch {
	case unsaved > 0 && p.Kind == place.Repo:
		notes = append(notes, "uncommitted or unpushed work")
	case unsaved > 0:
		notes = append(notes, fmt.Sprintf("%d with uncommitted or unpushed work", unsaved))
	}
	if unread > 0 {
		notes = append(notes, fmt.Sprintf("%d not checked for changes", unread))
	}
	if linked > 0 {
		notes = append(notes, fmt.Sprintf("breaks %d linked worktree%s", linked, plural(linked)))
	}
	q := "Move " + tildify(p.Path) + " to the Trash?"
	if len(notes) > 0 {
		q += " " + strings.Join(notes, ", ")
	}
	return q
}

func (m *model) trash(p place.Place, done func(error)) tea.Cmd {
	j, spin := m.startJob("Deleting  "+p.Name, 1)
	id, fn := j.id, m.env.Trash
	if fn == nil {
		fn = launch.Trash
	}
	return tea.Batch(spin, func() tea.Msg { return trashedMsg{id, p.Path, fn(p.Path), done} })
}

func (m *model) finishTrash(msg trashedMsg) tea.Cmd {
	if msg.done != nil {
		msg.done(msg.err)
	}
	if msg.err != nil {
		return m.endJob(msg.job, "delete failed: "+msg.err.Error(), true)
	}
	for _, r := range m.ix.ReposWithin(msg.dir) {
		m.dropRepo(r)
	}
	for dir := range m.ws {
		if place.Within(dir, msg.dir) || place.Within(msg.dir, dir) {
			delete(m.ws, dir) // its folder listing changed
		}
	}
	end := m.endJob(msg.job, "moved "+filepath.Base(msg.dir)+" to the Trash", false)
	return tea.Batch(end, m.badgeCmds(), m.previewCmd())
}
