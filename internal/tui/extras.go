package tui

import (
	"context"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

// ---- pins ----

func (m *model) pinned(path string) bool {
	for _, p := range m.pins {
		if p == path {
			return true
		}
	}
	return false
}

// togglePin pins or unpins path and saves the pins.
func (m *model) togglePin(p place.Place) (tea.Model, tea.Cmd) {
	if m.pinned(p.Path) {
		out := m.pins[:0:0]
		for _, x := range m.pins {
			if x != p.Path {
				out = append(out, x)
			}
		}
		m.pins = out
		m.flash = "unpinned " + p.Name
	} else {
		m.pins = append(m.pins, p.Path)
		m.flash = "pinned " + p.Name
	}
	if m.env.PinsPath != "" {
		if err := m.pins.Save(m.env.PinsPath); err != nil {
			m.flash = "could not save pins: " + err.Error()
		}
	}
	m.rebuild()
	return m, nil
}

// ---- clone ----

// cloneDir is where "Clone repo…" puts a clone: the opened folder, else the
// selected folder, else the folder around the current place, else the first
// scan root.
func (m *model) cloneDir() string {
	if sc, ok := m.scope(); ok {
		return sc.Path
	}
	if p, ok := m.selected(); ok && p.Kind == place.Group {
		return p.Path
	}
	if c := m.env.Current; c != nil {
		return m.ix.GroupOf(*c)
	}
	if m.env.CloneRoot != "" {
		return m.env.CloneRoot
	}
	home, _ := os.UserHomeDir()
	return home
}

type cloneMsg struct {
	job  int
	repo string
	err  error
}

func (m *model) clonePrompt() (tea.Model, tea.Cmd) {
	dir := m.cloneDir()
	m.ask("Clone into "+tildify(dir), "repo URL · enter clone · esc cancel", "", func(m *model, url string) (tea.Model, tea.Cmd) {
		name := git.RepoName(url)
		if name == "" {
			m.flash = "that does not look like a repo URL"
			return m, nil
		}
		j, spin := m.startJob("Cloning "+name, 1)
		id := j.id
		return m, tea.Batch(spin, func() tea.Msg {
			repo, err := git.Clone(context.Background(), dir, url)
			return cloneMsg{id, repo, err}
		})
	})
	return m, nil
}

// finishClone indexes the new repo and goes there.
func (m *model) finishClone(c cloneMsg) (tea.Model, tea.Cmd) {
	if c.err != nil {
		return m, m.endJob(c.job, "clone failed: "+c.err.Error(), true)
	}
	end := m.endJob(c.job, "cloned "+filepath.Base(c.repo), false)
	repo := place.Place{Path: c.repo, Name: filepath.Base(c.repo), Kind: place.Repo, Learned: true}
	if g, ok := m.ix.GroupAbove(c.repo); ok {
		repo.Parent = g.Path
	}
	m.ix.Upsert(repo)
	for _, u := range discover.Units(c.repo) {
		u.Learned = true
		m.ix.Upsert(u)
	}
	if m.env.SaveIndex != nil {
		m.env.SaveIndex(m.ix)
	}
	m.rebuild()
	mm, quit := m.choose(c.repo)
	return mm, tea.Batch(end, quit)
}
