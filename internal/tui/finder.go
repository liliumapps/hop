package tui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/filetree"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

type finderMode uint8

const (
	finderNone finderMode = iota
	finderFiles
	finderGrep
)

// finder implements the centered Quick Open (^p) and Repo Grep (^f) overlays.
type finder struct {
	mode     finderMode
	root     string
	isGit    bool
	input    textinput.Model
	entries  []filetree.Entry
	fileHits []filetree.Entry
	mruSet   map[string]bool
	grepHits []git.GrepMatch
	loading  bool
	grepSeq  int
	cur      int
}

type (
	finderFilesMsg struct {
		root    string
		entries []filetree.Entry
	}
	grepTickMsg struct {
		seq   int
		root  string
		query string
	}
	grepResMsg struct {
		seq     int
		root    string
		matches []git.GrepMatch
		err     error
	}
)

func (m *model) finderTarget() (dir string, isGit bool) {
	switch m.mode {
	case modeFiles:
		return m.fs.root, m.fs.isGit
	case modeChanges:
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
	if root == m.fs.root && len(m.fs.entries) > 0 {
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

func (m *model) openGrep() tea.Cmd {
	root, isGit := m.finderTarget()
	if root == "" {
		return nil
	}
	ti := textinput.New()
	ti.Prompt = "grep › "
	ti.PromptStyle = sAccent
	ti.Placeholder = "search text across files (respects .gitignore)"
	ti.Focus()
	m.find = finder{
		mode:  finderGrep,
		root:  root,
		isGit: isGit,
		input: ti,
	}
	return nil
}

func (m *model) applyFinderMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case finderFilesMsg:
		if m.find.mode == finderFiles && m.find.root == msg.root {
			m.find.loading = false
			m.find.entries = msg.entries
			m.filterFinderFiles(m.find.input.Value())
			m.find.cur = 0
		}
		return nil, true
	case grepTickMsg:
		if m.find.mode != finderGrep || msg.seq != m.find.grepSeq || msg.root != m.find.root {
			return nil, true
		}
		q := strings.TrimSpace(msg.query)
		if q == "" {
			m.find.grepHits = nil
			m.find.loading = false
			return nil, true
		}
		m.find.loading = true
		seq, root, isGit := msg.seq, m.find.root, m.find.isGit
		return func() tea.Msg {
			matches, err := git.Grep(context.Background(), root, q, isGit, 200)
			return grepResMsg{seq: seq, root: root, matches: matches, err: err}
		}, true
	case grepResMsg:
		if m.find.mode == finderGrep && msg.seq == m.find.grepSeq {
			m.find.loading = false
			m.find.grepHits = msg.matches
			m.find.cur = 0
			if msg.err != nil {
				m.flash = "grep: " + msg.err.Error()
			}
		}
		return nil, true
	}
	return nil, false
}

func (m *model) finderLen() int {
	if m.find.mode == finderFiles {
		return len(m.find.fileHits)
	}
	return len(m.find.grepHits)
}

func (m *model) updateFinder(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch k.String() {
	case "esc", "ctrl+c":
		m.find.mode = finderNone
		return m, nil
	case "up", "ctrl+p", "ctrl+k", "shift+tab":
		m.find.cur = max(0, m.find.cur-1)
		return m, nil
	case "down", "ctrl+n", "ctrl+j", "tab":
		m.find.cur = min(max(0, m.finderLen()-1), m.find.cur+1)
		return m, nil
	case "pgup":
		m.find.cur = max(0, m.find.cur-10)
		return m, nil
	case "pgdown":
		m.find.cur = min(max(0, m.finderLen()-1), m.find.cur+10)
		return m, nil
	case "enter":
		return m.acceptFinder()
	}

	before := m.find.input.Value()
	var cmd tea.Cmd
	m.find.input, cmd = m.find.input.Update(k)
	after := m.find.input.Value()
	if after != before {
		m.find.cur = 0
		if m.find.mode == finderFiles {
			m.filterFinderFiles(after)
		} else {
			m.find.grepSeq++
			seq, root := m.find.grepSeq, m.find.root
			if strings.TrimSpace(after) == "" {
				m.find.grepHits = nil
				m.find.loading = false
			} else {
				m.find.loading = true
				tick := tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg {
					return grepTickMsg{seq: seq, root: root, query: after}
				})
				cmd = tea.Batch(cmd, tick)
			}
		}
	}
	return m, cmd
}

func (m *model) acceptFinder() (tea.Model, tea.Cmd) {
	mode := m.find.mode
	root, isGit := m.find.root, m.find.isGit
	switch mode {
	case finderFiles:
		if m.find.cur < 0 || m.find.cur >= len(m.find.fileHits) {
			return m, nil
		}
		rel := m.find.fileHits[m.find.cur].Path
		m.find.mode = finderNone
		return m, m.openFiles(root, isGit, rel, 0, true)
	case finderGrep:
		if m.find.cur < 0 || m.find.cur >= len(m.find.grepHits) {
			return m, nil
		}
		hit := m.find.grepHits[m.find.cur]
		q := strings.TrimSpace(m.find.input.Value())
		m.find.mode = finderNone
		cmd := m.openFiles(root, isGit, hit.Path, hit.Line, true)
		m.pv.search = q
		return m, cmd
	}
	return m, nil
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
	if m.find.mode == finderFiles && strings.TrimSpace(m.find.input.Value()) == "" {
		title = " Recent Files · " + filepath.Base(m.find.root) + " "
	} else if m.find.mode == finderGrep {
		title = " Search in " + filepath.Base(m.find.root) + " "
	}
	out := []string{
		border.Render("╭─" + title + strings.Repeat("─", max(0, inner-1-lipgloss.Width(title))) + "╮"),
		side + fit(" "+m.find.input.View(), inner) + side,
		side + sDivider.Render(strings.Repeat("─", inner)) + side,
	}

	n := m.finderLen()
	rows := max(1, min(max(1, n), maxH-5))
	off := max(0, m.find.cur-rows+1)

	switch {
	case m.find.loading && n == 0:
		out = append(out, side+fit(sDim.Render("  searching…"), inner)+side)
	case m.find.mode == finderGrep && strings.TrimSpace(m.find.input.Value()) == "":
		out = append(out, side+fit(sDim.Render("  type text to search across files"), inner)+side)
	case n == 0:
		out = append(out, side+fit(sDim.Render("  no matches"), inner)+side)
	case m.find.mode == finderFiles:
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
	case m.find.mode == finderGrep:
		for i := off; i < min(n, off+rows); i++ {
			hit := m.find.grepHits[i]
			sel := i == m.find.cur
			cursor := seg{"  ", plain}
			if sel {
				cursor = seg{"▌ ", sAccent}
			}
			loc := fmt.Sprintf("%s:%d", hit.Path, hit.Line)
			locW := min(len(loc), inner*42/100)
			segs := []seg{
				cursor,
				{fit(tail(loc, locW), locW), sCyan},
				{"  ", plain},
				{hit.Text, sDim},
			}
			out = append(out, side+line(inner, sel, segs...)+side)
		}
	}

	hint := fmt.Sprintf("  %d results · enter open · esc cancel", n)
	if m.find.loading && n > 0 {
		hint = "  updating…"
	}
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
