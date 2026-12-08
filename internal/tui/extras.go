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

// ---- ? help ----

type keyHelp struct{ key, what string }

func (m *model) helpKeys() (string, []keyHelp) {
	switch m.mode {
	case modeFiles:
		common := []keyHelp{
			{":  ^k", "command palette"}, {"1–9", "switch top-bar tab"}, {"^v", "switch view (incl. on-demand)"},
			{"0", "back to Places"}, {"^p", "quick open / recent files"}, {"^f", "grep across files"},
			{"p", "peek git diff ↔ file preview"}, {"A  ^y", "add to AI tray / copy tray"},
			{"alt+← →", "previous / next visited file"}, {"<  >", "resize sidebar (or drag │)"},
			{"tab", "focus: tree ↔ preview"}, {"b", "hide / show sidebar"},
			{"e", "edit file at line"}, {"o", "open folder"}, {"g", "git tool"}, {"r", "refresh"},
			{"f  U  P", "fetch / pull / push"}, {"B  -", "switch branch / previous branch"}, {"S", "stash changes"},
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
			{"←  h", "collapse folder / back"}, {"/", "fuzzy filter (enter focuses in tree)"},
			{"t", "cycle Tree / Recent / Docs"}, {"d", "docs & Markdown only"},
			{".", "toggle gitignored & junk files"},
		}, common...)
	case modeSearch:
		return "Keys: search", []keyHelp{
			{"/  i", "edit grep query (supports -- *.go)"}, {"R  I", "toggle regex / case-sensitive"},
			{"↑↓  j k", "select match (live preview)"}, {"enter  →  tab", "focus preview pane"},
			{"V  A  ^y", "select / add to AI tray / copy tray"}, {"y  Y  C", "copy text / path:line / AI snippet"},
			{"e", "edit file at match line"}, {"<  >", "resize sidebar (or drag │)"},
			{"1–9  ^v", "switch top-bar / on-demand view"}, {"^p", "quick open file"},
			{"b", "hide / show sidebar"}, {"0  esc", "back to Places"},
			{"f  U  P", "fetch / pull / push"}, {"B  -", "switch branch / previous branch"}, {"S", "stash changes"},
		}
	case modeChanges, modeLog:
		common := []keyHelp{
			{":  ^k", "command palette"}, {"1–9", "switch top-bar tab"}, {"^v", "switch view (incl. on-demand)"},
			{"0", "back to Places"}, {"^p", "quick open file"}, {"^f", "grep across files"},
			{"p", "toggle diff ↔ rich preview"}, {"A  ^y", "add to AI tray / copy tray"},
			{"O", "jump to file in multi-file diff"}, {"tab", "focus: sidebar ↔ pane"}, {"esc", "step back"},
			{"enter", "focus diff / preview"}, {"e", "edit at the line"}, {"space", "stage / unstage file"},
			{"[ ]", "previous / next file"}, {"{ }", "previous / next section or diff file"},
			{"n  N", "next / prev hunk or match"}, {"v", "layout: auto, inline, split"},
			{"c", "whole file / changes only"}, {"b  < >", "hide / resize sidebar"},
			{"o", "open repo folder"}, {"g", "open git tool"}, {"r", "refresh"},
			{"f  U  P", "fetch / pull / push"}, {"B  -", "switch branch / previous branch"}, {"S", "stash changes"},
		}
		if m.focusDiff {
			return "Keys: diff / preview", append([]keyHelp{
				{"↑↓  j k", "move cursor"}, {"J K  ^d ^u", "half a page"},
				{"home  G", "top / bottom"}, {"← →", "scroll sideways"},
				{"/", "search in diff"}, {"V", "visual select range"},
				{"s  u", "stage / unstage hunk"}, {"y  Y  C", "copy text / path:line / AI snippet"},
			}, common...)
		}
		if m.mode == modeLog {
			return "Keys: log", append([]keyHelp{
				{"↑↓  j k", "select commit or compare with base"},
				{"/", "filter commits by subject / hash / author"},
			}, common...)
		}
		return "Keys: changes", append([]keyHelp{{"↑↓  j k", "select file or stash"}}, common...)
	default:
		keys := []keyHelp{
			{"type", "filter"}, {"↑↓", "move"}, {"enter", "go there (cd)"},
			{"→", "open folder / repo (changes or files)"}, {"←", "back out of a folder"},
			{"^p", "browse files in selected place"}, {"^f", "grep across files"},
			{"tab", "only repos with changes"}, {"^k  /", "command palette"},
			{"^e", "open in editor"}, {"^o", "open folder"}, {"^g", "git tool"},
			{"^r", "rescan for repos"}, {"^s", "sync all repos in the opened folder"}, {"esc", "step back"},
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
	sepLine := border.Render("├") + sDivider.Render(strings.Repeat("─", inner)) + border.Render("┤")
	t := " " + title + " "
	out := []string{border.Render("╭─" + t + strings.Repeat("─", max(0, inner-1-lipgloss.Width(t))) + "╮")}
	kw := 0
	for _, k := range keys {
		kw = max(kw, lipgloss.Width(k.key))
	}
	maxRows := max(4, m.height-8)
	shown := keys
	if len(shown) > maxRows {
		shown = shown[:maxRows]
	}
	for _, k := range shown {
		out = append(out, side+fit("  "+sKey.Render(fit(k.key, kw))+"   "+k.what, inner)+side)
	}
	palKey := ": or ^k"
	if m.mode == modeList {
		palKey = "^k or /"
	}
	out = append(out, sepLine)
	out = append(out, side+fit(sDim.Render("  any key closes  ·  "+palKey+" lists every command"), inner)+side)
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
