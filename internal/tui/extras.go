package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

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

// ---- remember where you were ----

// LastState is where the list is now, for reopening next time.
func (m *model) LastState() place.Last {
	var l place.Last
	for _, s := range m.scopes[min(m.baseScopes, len(m.scopes)):] {
		l.Scopes = append(l.Scopes, s.place.Path)
	}
	if p, ok := m.selected(); ok {
		l.Selected = p.Path
	}
	switch m.mode {
	case modeChanges:
		if m.repo != "" && len(m.repos) <= 1 {
			l.Repo = m.repo
			l.Mode = "changes"
		}
	case modeFiles:
		if m.fs.root != "" && m.fs.isGit {
			l.Repo = m.fs.root
			l.Mode = "files"
			l.File = m.fs.selected
		}
	}
	return l
}

// restore reopens the folders and selection saved in env.Last.
func (m *model) restore(l *place.Last) tea.Cmd {
	if l == nil || m.input.Value() != "" {
		return nil
	}
	for _, path := range l.Scopes {
		p, ok := m.ix.Get(path)
		if !ok {
			break
		}
		if sc, ok := m.scope(); ok && !place.Within(path, sc.Path) {
			break
		}
		m.scopes = append(m.scopes, scope{place: p, sel: p.Path})
	}
	m.rebuild()
	for i, p := range m.items {
		if p.Path == l.Selected {
			m.cur = i
		}
	}
	m.keepListInView()
	if l.Repo != "" {
		if _, err := os.Stat(l.Repo); err == nil && discover.IsRepo(l.Repo) {
			if l.Mode == "files" {
				return m.openFiles(l.Repo, true, l.File, 0, false)
			}
			return m.openChanges(l.Repo)
		}
	}
	return nil
}

// ---- ? help ----

type keyHelp struct{ key, what string }

func (m *model) helpKeys() (string, []keyHelp) {
	switch m.mode {
	case modeFiles:
		common := []keyHelp{
			{":  ^k", "command palette"}, {"^p", "quick open file"}, {"^f", "grep across files"},
			{"1", "switch to Changes (git)"}, {"tab", "focus: tree ↔ preview"}, {"b", "hide / show sidebar"},
			{"e", "edit file at line"}, {"o", "open folder"}, {"g", "git tool"}, {"r", "refresh"},
			{"esc", "step back"}, {"q  ^c", "quit"},
		}
		if m.fs.focusPreview {
			return "Keys: file preview", append([]keyHelp{
				{"↑↓  j k", "move cursor"}, {"J K  ^d ^u", "half a page"},
				{"home  G", "top / bottom"}, {"← →  h l", "scroll sideways"},
				{"/", "search in file (n / N next / prev)"}, {"O", "jump to heading / symbol"},
				{"m", "toggle rendered ↔ raw"}, {"w", "toggle soft wrap"}, {"F", "follow (tail) updates"},
				{"V", "visual select range"}, {"y  Y  C", "copy text / path:line / AI snippet"},
				{"enter", "follow local Markdown link"}, {"[ ]", "previous / next file"},
			}, common...)
		}
		return "Keys: files", append([]keyHelp{
			{"↑↓  j k", "select file or folder"}, {"enter  →", "expand folder / focus preview"},
			{"←  h", "collapse folder / back"}, {"/", "fuzzy filter sidebar"},
			{"t", "cycle Tree / Recent / Docs"}, {"d", "docs & Markdown only"},
			{".", "toggle gitignored & junk files"},
		}, common...)
	case modeChanges:
		common := []keyHelp{
			{":  ^k", "command palette"}, {"2", "switch to Files"}, {"^p", "quick open file"},
			{"^f", "grep across files"}, {"p", "toggle diff ↔ rich preview"},
			{"tab", "focus: files ↔ pane"}, {"esc", "step back"},
			{"enter", "go to the repo"}, {"e", "edit at the line"}, {"space", "stage / unstage file"},
			{"[ ]", "previous / next file"}, {"{ }", "previous / next section"},
			{"n  N", "next / prev hunk or match"}, {"v", "layout: auto, inline, split"},
			{"c", "whole file / changes only"}, {"b", "hide / show sidebar"},
			{"o", "open repo folder"}, {"g", "open git tool"}, {"f", "fetch"}, {"r", "refresh"},
		}
		if m.focusDiff {
			return "Keys: diff / preview", append([]keyHelp{
				{"↑↓  j k", "move cursor"}, {"J K  ^d ^u", "half a page"},
				{"home  G", "top / bottom"}, {"← →", "scroll sideways"},
				{"/", "search"}, {"V", "visual select range"},
				{"s  u", "stage / unstage hunk"}, {"y  Y  C", "copy text / path:line / AI snippet"},
			}, common...)
		}
		return "Keys: changes", append([]keyHelp{{"↑↓  j k", "select file, stash, or commit"}}, common...)
	default:
		keys := []keyHelp{
			{"type", "filter"}, {"↑↓", "move"}, {"enter", "go there (cd)"},
			{"→", "open folder / repo (changes or files)"}, {"←", "back out of a folder"},
			{"^p", "browse files in selected place"}, {"^f", "grep across files"},
			{"tab", "only repos with changes"}, {"^k  /", "command palette"},
			{"^e", "open in editor"}, {"^o", "open folder"}, {"^g", "git tool"},
			{"^r", "rescan for repos"}, {"esc", "step back"},
			{"click  dbl-click", "select / go"}, {"^c", "quit"},
		}
		return "Keys: list", keys
	}
}

func (m *model) helpBox(w int) []string {
	title, keys := m.helpKeys()
	border := lipgloss.NewStyle().Foreground(cAccent2)
	inner := w - 2
	side := border.Render("│")
	t := " " + title + " "
	out := []string{border.Render("╭─" + t + strings.Repeat("─", max(0, inner-1-lipgloss.Width(t))) + "╮")}
	kw := 0
	for _, k := range keys {
		kw = max(kw, lipgloss.Width(k.key))
	}
	for _, k := range keys {
		out = append(out, side+fit("  "+sKey.Render(fit(k.key, kw))+"   "+k.what, inner)+side)
	}
	out = append(out, side+fit(sDimmer.Render("  any key closes · / lists every command"), inner)+side)
	out = append(out, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return out
}

func (m *model) withHelp(frame string) string {
	if !m.helpOpen {
		return frame
	}
	w := min(58, m.width-4)
	if w < 30 {
		return frame
	}
	return overlay(frame, m.helpBox(w), (m.width-w)/2, 2, m.width)
}
