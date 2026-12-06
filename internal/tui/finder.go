package tui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/filetree"
	"github.com/liliumapps/hop/internal/place"
)

type finderMode uint8

const (
	finderNone finderMode = iota
	finderFiles
)

// finder implements the centered Quick Open / Recent Files (^p) overlay.
type finder struct {
	mode     finderMode
	root     string
	isGit    bool
	input    textinput.Model
	entries  []filetree.Entry
	fileHits []filetree.Entry
	mruSet   map[string]bool
	loading  bool
	cur      int
}

type finderFilesMsg struct {
	root    string
	entries []filetree.Entry
}

func (m *model) finderTarget() (dir string, isGit bool) {
	switch m.mode {
	case modeFiles:
		return m.fs.root, m.fs.isGit
	case modeSearch:
		return m.sr.root, m.sr.isGit
	case modeChanges, modeLog:
		return m.rowRepo(), true
	default:
		if p, ok := m.selected(); ok {
			if r := place.RepoOf(p); r != "" {
				return r, true
			}
			return p.Path, discover.IsRepo(p.Path)
		}
		if sc, ok := m.scope(); ok {
			return sc.Path, discover.IsRepo(sc.Path)
		}
		return m.env.Cwd, discover.IsRepo(m.env.Cwd)
	}
}

func (m *model) filterFinderFiles(query string) {
	if strings.TrimSpace(query) == "" {
		m.find.fileHits, m.find.mruSet = m.recentFilesFor(m.find.root, m.find.entries, 200)
		return
	}
	m.find.mruSet = nil
	m.find.fileHits = filetree.Filter(m.find.entries, query, 200)
}

func (m *model) openQuickOpen() tea.Cmd {
	root, isGit := m.finderTarget()
	if root == "" {
		return nil
	}
	m.saveProjectState()
	ti := textinput.New()
	ti.Prompt = "› "
	ti.PromptStyle = sAccent
	ti.Placeholder = "recent files · type to search"
	ti.Focus()

	f := finder{
		mode:  finderFiles,
		root:  root,
		isGit: isGit,
		input: ti,
	}
	if root == m.fs.root && len(m.fs.entries) > 0 && !m.fs.scanIgnored {
		f.entries = m.fs.entries
		m.find = f
		m.filterFinderFiles("")
		return nil
	}
	f.loading = true
	m.find = f
	opts := filetree.Options{IsGit: isGit, ExtraIgnore: m.env.FileIgnore}
	return func() tea.Msg {
		entries, _ := filetree.Scan(context.Background(), root, opts)
		return finderFilesMsg{root: root, entries: entries}
	}
}

func (m *model) applyFinderMsg(msg tea.Msg) (tea.Cmd, bool) {
	fm, ok := msg.(finderFilesMsg)
	if !ok {
		return nil, false
	}
	if m.find.mode == finderFiles && m.find.root == fm.root {
		m.find.loading = false
		m.find.entries = fm.entries
		m.filterFinderFiles(m.find.input.Value())
		m.find.cur = 0
	}
	return nil, true
}

func (m *model) updateFinder(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(m.find.fileHits)
	switch k.String() {
	case "esc", "ctrl+c":
		m.find.mode = finderNone
		return m, nil
	case "up", "ctrl+p", "ctrl+k", "shift+tab":
		m.find.cur = max(0, m.find.cur-1)
		return m, nil
	case "down", "ctrl+n", "ctrl+j", "tab":
		m.find.cur = min(max(0, n-1), m.find.cur+1)
		return m, nil
	case "pgup":
		m.find.cur = max(0, m.find.cur-10)
		return m, nil
	case "pgdown":
		m.find.cur = min(max(0, n-1), m.find.cur+10)
		return m, nil
	case "enter":
		if m.find.cur < 0 || m.find.cur >= len(m.find.fileHits) {
			return m, nil
		}
		root, isGit := m.find.root, m.find.isGit
		rel := m.find.fileHits[m.find.cur].Path
		m.find.mode = finderNone
		return m, m.openFiles(root, isGit, rel, 0, true)
	}

	before := m.find.input.Value()
	var cmd tea.Cmd
	m.find.input, cmd = m.find.input.Update(k)
	if after := m.find.input.Value(); after != before {
		m.find.cur = 0
		m.filterFinderFiles(after)
	}
	return m, cmd
}

func (m *model) withFinder(frame string) string {
	if m.find.mode == finderNone {
		return frame
	}
	w := min(92, m.width-4)
	if w < 36 {
		return frame
	}
	box := m.finderBox(w, m.height-4)
	return overlay(frame, box, (m.width-w)/2, 2, m.width)
}

func (m *model) finderBox(w, maxH int) []string {
	border := lipgloss.NewStyle().Foreground(cAccent2)
	inner := w - 2
	side := border.Render("│")
	title := " Quick Open · " + filepath.Base(m.find.root) + " "
	if strings.TrimSpace(m.find.input.Value()) == "" {
		title = " Recent Files · " + filepath.Base(m.find.root) + " "
	}
	out := []string{
		border.Render("╭─" + title + strings.Repeat("─", max(0, inner-1-lipgloss.Width(title))) + "╮"),
		side + fit(" "+m.find.input.View(), inner) + side,
		side + sDivider.Render(strings.Repeat("─", inner)) + side,
	}

	n := len(m.find.fileHits)
	rows := max(1, min(max(1, n), maxH-5))
	off := max(0, m.find.cur-rows+1)

	switch {
	case m.find.loading && n == 0:
		out = append(out, side+fit(sDim.Render("  scanning files…"), inner)+side)
	case n == 0:
		out = append(out, side+fit(sDim.Render("  no matches"), inner)+side)
	default:
		status := m.fileStatusMapFor(m.find.root)
		for i := off; i < min(n, off+rows); i++ {
			e := m.find.fileHits[i]
			sel := i == m.find.cur
			cursor := seg{"  ", plain}
			if sel {
				cursor = seg{"▌ ", sAccent}
			}
			segs := []seg{cursor}
			if code, ok := status[e.Path]; ok {
				segs = append(segs, seg{string(code) + " ", statusStyle(code)})
			} else if m.find.mruSet[e.Path] {
				segs = append(segs, seg{"★ ", sAccent})
			} else {
				segs = append(segs, seg{"  ", plain})
			}
			name := path.Base(e.Path)
			dir := path.Dir(e.Path)
			segs = append(segs, seg{name, plain})
			if dir != "." {
				segs = append(segs, seg{"  " + dir, sDim})
			}
			out = append(out, side+line(inner, sel, segs...)+side)
		}
	}

	hint := fmt.Sprintf("  %d results · enter open · esc cancel", n)
	out = append(out, side+fit(sDimmer.Render(hint), inner)+side)
	out = append(out, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return out
}

func (m *model) fileStatusMapFor(root string) map[string]byte {
	out := map[string]byte{}
	if rs := m.states[root]; rs != nil && rs.loaded {
		for _, f := range rs.st.Files {
			out[f.Path] = gitFileCode(f)
		}
	}
	return out
}
