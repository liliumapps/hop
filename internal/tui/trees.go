package tui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

// The worktree dashboard: every worktree of the repos in view on one screen,
// with what changed in each and when it was last touched. With one agent per
// worktree, it shows what all of them are doing.

const (
	treeCommits   = 8
	treeMaxStats  = 300 // changed files checked for the last edit
	treesMaxRepos = 200
)

type treesView struct {
	open    bool
	repo    string // one repo's worktrees; "" for every repo in the list
	repos   []string
	rows    []treeRow
	cur     int // index into rows; headings are skipped
	off     int
	loading bool
	loaded  bool
	again   bool // read once more: something changed meanwhile
	keep    string
}

// treeRow is a heading (repo set, no worktree) or a worktree.
type treeRow struct {
	heading bool
	repo    string // main worktree
	wt      git.Worktree
	st      git.Status
	stats   git.Stats
	beyond  int       // commits the main worktree's branch does not have
	base    string    // that branch
	touched time.Time // last edit or commit
	commits []git.Commit
}

type treesMsg struct {
	repo string
	rows []treeRow
}

// openTrees shows the worktrees of repo, or of every listed repo for "".
func (m *model) openTrees(repo string) tea.Cmd {
	m.trees = treesView{open: true, repo: repo, keep: repo}
	if repo != "" {
		m.trees.repos = []string{repo}
	} else {
		root := ""
		if sc, ok := m.scope(); ok {
			root = sc.Path
		}
		for _, p := range m.ix.Places {
			if p.Kind == place.Repo && (root == "" || place.Within(p.Path, root)) && len(m.trees.repos) < treesMaxRepos {
				m.trees.repos = append(m.trees.repos, p.Path)
			}
		}
	}
	return m.loadTrees()
}

func (m *model) loadTrees() tea.Cmd {
	if !m.trees.open {
		return nil
	}
	if m.trees.loading {
		m.trees.again = true
		return nil
	}
	m.trees.loading = true
	repo, repos, sem := m.trees.repo, m.trees.repos, m.sem
	return func() tea.Msg {
		ctx := context.Background()
		var groups [][]treeRow
		seen := map[string]bool{}
		for _, r := range repos {
			if repo == "" && !git.HasWorktrees(r) {
				continue
			}
			var rows []treeRow
			for _, wt := range git.Worktrees(ctx, r) {
				if !wt.Bare && !seen[wt.Path] {
					rows = append(rows, treeRow{wt: wt})
				}
				seen[wt.Path] = true
			}
			if len(rows) > 0 {
				groups = append(groups, rows)
			}
		}
		var wg sync.WaitGroup
		for _, rows := range groups {
			for i := range rows {
				rows[i].repo = rows[0].wt.Path
				if !rows[i].wt.Main && rows[0].wt.Main {
					rows[i].base = rows[0].wt.Branch
				}
				wg.Add(1)
				go func(t *treeRow) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					readTree(ctx, t)
				}(&rows[i])
			}
		}
		wg.Wait()
		// The repo touched last comes first, and so does the worktree in it.
		for _, rows := range groups {
			sort.SliceStable(rows, func(i, j int) bool { return rows[i].touched.After(rows[j].touched) })
		}
		sort.SliceStable(groups, func(i, j int) bool { return groups[i][0].touched.After(groups[j][0].touched) })
		out := treesMsg{repo: repo}
		for _, rows := range groups {
			out.rows = append(out.rows, treeRow{heading: true, repo: rows[0].repo})
			out.rows = append(out.rows, rows...)
		}
		return out
	}
}

func readTree(ctx context.Context, t *treeRow) {
	t.st = git.GetStatus(ctx, t.wt.Path)
	t.touched = t.st.LastCommit
	if t.st.Err != nil {
		return
	}
	t.stats = git.ReadStats(ctx, t.wt.Path, t.st.Files)
	for i, f := range t.st.Files {
		if i == treeMaxStats {
			break
		}
		p := filepath.Join(t.wt.Path, filepath.FromSlash(f.Path))
		fi, err := os.Lstat(p)
		if err != nil {
			fi, err = os.Stat(filepath.Dir(p)) // deleted: when its folder changed
		}
		if err == nil && fi.ModTime().After(t.touched) {
			t.touched = fi.ModTime()
		}
	}
	if t.base != "" && t.base != t.wt.Branch {
		t.beyond = git.Beyond(ctx, t.wt.Path, t.base)
	}
	t.commits, _ = git.Log(ctx, t.wt.Path, treeCommits, "")
}

func (m *model) applyTreesMsg(msg tea.Msg) (tea.Cmd, bool) {
	t, ok := msg.(treesMsg)
	if !ok {
		return nil, false
	}
	if !m.trees.open || t.repo != m.trees.repo {
		return nil, true
	}
	if r, ok := m.tree(); ok {
		m.trees.keep = r.wt.Path
	}
	m.trees.loading, m.trees.loaded = false, true
	m.trees.rows, m.trees.cur = t.rows, 0
	for i, r := range t.rows {
		if !r.heading && r.wt.Path == m.trees.keep {
			m.trees.cur = i
		}
	}
	m.moveTree(0)
	if m.trees.again {
		m.trees.again = false
		return m.loadTrees(), true
	}
	return nil, true
}

func (m *model) tree() (treeRow, bool) {
	if i := m.trees.cur; i >= 0 && i < len(m.trees.rows) && !m.trees.rows[i].heading {
		return m.trees.rows[i], true
	}
	return treeRow{}, false
}

// moveTree moves the selection by d worktrees.
func (m *model) moveTree(d int) {
	var idx []int
	at := 0
	for i, r := range m.trees.rows {
		if r.heading {
			continue
		}
		if i <= m.trees.cur {
			at = len(idx)
		}
		idx = append(idx, i)
	}
	if len(idx) == 0 {
		return
	}
	m.trees.cur = idx[max(0, min(len(idx)-1, at+d))]
	h := m.listRows()
	top := m.trees.cur
	if m.trees.rows[top-1].heading {
		top--
	}
	if top < m.trees.off {
		m.trees.off = top
	}
	if m.trees.cur >= m.trees.off+h {
		m.trees.off = m.trees.cur - h + 1
	}
	m.trees.off = max(0, min(m.trees.off, len(m.trees.rows)-h))
}

func (m *model) openTree(path string) tea.Cmd {
	m.trees.open = false
	m.indexWorktree(path)
	return m.openChanges(path)
}

func (m *model) updateTrees(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	r, ok := m.tree()
	switch key := k.String(); key {
	case "ctrl+c":
		return m.quit()
	case "esc", "q", "left", "h", "backspace", "W", "ctrl+t", "0":
		m.trees.open = false
		return m, m.refreshNow(true)
	case "up", "k", "ctrl+p":
		m.moveTree(-1)
	case "down", "j", "ctrl+n", "ctrl+j":
		m.moveTree(1)
	case "pgup", "ctrl+u":
		m.moveTree(-m.listRows() / 2)
	case "pgdown", "ctrl+d":
		m.moveTree(m.listRows() / 2)
	case "home":
		m.moveTree(-len(m.trees.rows))
	case "end", "G":
		m.moveTree(len(m.trees.rows))
	case "enter", "right", "l":
		if ok {
			return m, m.openTree(r.wt.Path)
		}
	case "g":
		if ok {
			m.indexWorktree(r.wt.Path)
			return m.choose(r.wt.Path)
		}
	case "e":
		if ok {
			return m, m.edit(r.wt.Path, "", 0)
		}
	case "r":
		return m, m.loadTrees()
	case "n":
		repo := m.trees.repo
		if ok {
			repo = r.repo
		}
		if repo != "" {
			return m, m.newWorktreePrompt(repo)
		}
	case "d", "D":
		if !ok {
			break
		}
		if r.wt.Main {
			m.flash = "this is the main worktree, it stays"
			break
		}
		if r.st.Dirty() {
			m.flash = fmt.Sprintf("%s has %d uncommitted change%s: commit, stash, or discard first", filepath.Base(r.wt.Path), len(r.st.Files), plural(len(r.st.Files)))
			break
		}
		m.confirmRemoveTree(r.repo, r.wt)
	case "?":
		m.helpOpen = true
	}
	return m, nil
}

func treeBranch(wt git.Worktree) string {
	if wt.Branch == "" {
		return "@" + wt.Head
	}
	return wt.Branch
}

func (m *model) confirmRemoveTree(repo string, wt git.Worktree) {
	m.confirm(fmt.Sprintf("Remove worktree %s? The branch %s stays.", filepath.Base(wt.Path), treeBranch(wt)), func(m *model) (tea.Model, tea.Cmd) {
		return m, m.op(repo, "removed worktree "+filepath.Base(wt.Path), func(ctx context.Context) error {
			return git.WorktreeRemove(ctx, repo, wt.Path)
		})
	})
}

func (m *model) treesMouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch e.Button {
	case tea.MouseButtonWheelUp:
		m.moveTree(-1)
	case tea.MouseButtonWheelDown:
		m.moveTree(1)
	case tea.MouseButtonLeft:
		i := m.trees.off + e.Y - 2
		if e.Action != tea.MouseActionPress || e.Y < 2 || e.Y >= 2+m.listRows() || e.X >= m.listWidth() ||
			i >= len(m.trees.rows) || m.trees.rows[i].heading {
			break
		}
		if i == m.lastClick && time.Since(m.lastClickAt) < doubleClick {
			return m, m.openTree(m.trees.rows[i].wt.Path)
		}
		m.trees.cur, m.lastClick, m.lastClickAt = i, i, time.Now()
	}
	return m, nil
}

// ---- drawing ----

func (m *model) viewTrees() string {
	n, busy := 0, 0
	for _, r := range m.trees.rows {
		if !r.heading {
			n++
			if r.st.Dirty() {
				busy++
			}
		}
	}
	where := ""
	if m.trees.repo != "" {
		where = filepath.Base(m.trees.repo)
	} else if sc, ok := m.scope(); ok {
		where = sc.Name
	}
	top := " " + sTitle.Render("hop") + sDimmer.Render(" › ") + sText.Bold(true).Render("Worktrees")
	if where != "" {
		top += sDim.Render("  " + where)
	}
	right := ""
	if m.trees.loaded {
		right = sDim.Render(fmt.Sprintf("%d worktree%s", n, plural(n)))
		if busy > 0 {
			right += sDimmer.Render("  ·  ") + sYellow.Render(fmt.Sprintf("%d with changes", busy))
		}
	}
	h, lw := m.listRows(), m.listWidth()
	left := m.treeList(lw, h)
	var side []string
	splitAt := -1
	if m.showPreview() {
		side = m.treeDetail(m.width-lw-3, h)
		splitAt = lw + 1
	}
	lines := []string{joinEnds(top, right, m.width), hRule(m.width, splitAt, "┬")}
	for i := 0; i < h; i++ {
		l, r := "", ""
		if i < len(left) {
			l = left[i]
		}
		if i < len(side) {
			r = side[i]
		}
		if splitAt < 0 {
			lines = append(lines, fit(l, m.width))
			continue
		}
		lines = append(lines, fit(l, lw)+sDivider.Render(" │ ")+r)
	}
	bottom := [2]string{hRule(m.width, splitAt, "┴"), m.footer()}
	if m.prompt.active {
		bottom = m.promptLines()
	}
	return strings.Join(append(lines, bottom[0], bottom[1]), "\n")
}

func (m *model) treeList(w, h int) []string {
	if len(m.trees.rows) == 0 {
		if !m.trees.loaded {
			return []string{"", sDim.Render("  Looking for worktrees…")}
		}
		return []string{"", sText.Render("  No linked worktrees yet"), "",
			sDim.Render("  A worktree is a second checkout of a repo on its own"),
			sDim.Render("  branch: one per agent keeps their work apart."), "",
			sDim.Render("  Open a repo, press W, then n to create one.")}
	}
	nameW, brW := 12, 8
	for _, r := range m.trees.rows {
		if !r.heading {
			nameW = max(nameW, visibleWidth(filepath.Base(r.wt.Path)))
			brW = max(brW, visibleWidth(treeBranch(r.wt)))
		}
	}
	nameW = min(nameW, max(14, w*36/100))
	brW = min(brW, max(8, w*26/100))
	stW := max(8, w-4-nameW-2-brW-2-5)
	var out []string
	for i := m.trees.off; i < len(m.trees.rows) && len(out) < h; i++ {
		r := m.trees.rows[i]
		if r.heading {
			out = append(out, fit("  "+sText.Bold(true).Render(filepath.Base(r.repo))+sDimmer.Render("  "+tildify(filepath.Dir(r.repo))), w))
			continue
		}
		dot := seg{"●", sDimmer}
		switch {
		case r.st.Err != nil || r.st.Conflicted():
			dot.style = sRed
		case r.st.Dirty():
			dot.style = sYellow
		}
		br := seg{treeBranch(r.wt), sCyan}
		if defaultBranch(r.wt.Branch) {
			br.style = sDimmer
		}
		state := m.stateSegs(&repoState{st: r.st, loaded: true, busy: m.state(r.wt.Path).busy}, stW >= 22)
		if r.beyond > 0 {
			state = append([]seg{{fmt.Sprintf("+%d commit%s  ", r.beyond, plural(r.beyond)), sGreen}}, state...)
		}
		age := ""
		if !r.touched.IsZero() {
			age = shortAge(r.touched)
		}
		segs := []seg{rowCursor(i == m.trees.cur, true), dot, {" ", plain}}
		segs = append(segs, padSegs([]seg{{filepath.Base(r.wt.Path), plain}}, nameW)...)
		segs = append(segs, seg{"  ", plain})
		segs = append(segs, padSegs([]seg{br}, brW)...)
		segs = append(segs, seg{"  ", plain})
		segs = append(segs, padSegs(state, stW)...)
		segs = append(segs, seg{fmt.Sprintf(" %4s", age), sDim})
		out = append(out, line(w, i == m.trees.cur, segs...))
	}
	return out
}

// treeDetail is the right side: what changed in the selected worktree.
func (m *model) treeDetail(w, h int) []string {
	r, ok := m.tree()
	if !ok {
		return nil
	}
	var out []string
	add := func(s string) { out = append(out, fit(" "+s, w)) }
	kind := "worktree"
	if r.wt.Main {
		kind = "main worktree"
	}
	add(sTitle.Render(filepath.Base(r.wt.Path)) + sDimmer.Render("  "+kind))
	add(sDim.Render(tildify(r.wt.Path)))
	if r.st.Err != nil {
		add(sErr.Render(r.st.Err.Error()))
		return out
	}
	if r.beyond > 0 {
		add(sGreen.Render(fmt.Sprintf("%d commit%s", r.beyond, plural(r.beyond))) + sDim.Render(" not in "+r.base+" yet"))
	}
	if !r.touched.IsZero() {
		add(sDim.Render("last activity " + git.Ago(r.touched)))
	}
	add("")
	if len(r.st.Files) == 0 {
		add(sGreen.Render("✓") + sDim.Render(" nothing uncommitted"))
	} else {
		add(sSection.Render("CHANGES") + sDimmer.Render(fmt.Sprintf("  %d", len(r.st.Files))))
		room := max(3, h-len(out)-min(len(r.commits), 5)-3)
		for i, f := range r.st.Files {
			if i == room && len(r.st.Files) > room {
				add(sDimmer.Render(fmt.Sprintf("  … %d more", len(r.st.Files)-i)))
				break
			}
			code := f.Y
			switch {
			case f.Conflict:
				code = 'U'
			case f.Untrack:
				code = '?'
			case f.Y == '.':
				code = f.X
			}
			a, b := r.stats.Unstaged[f.Path], r.stats.Staged[f.Path]
			st := statText(git.LineStat{Added: a.Added + b.Added, Removed: a.Removed + b.Removed})
			left := "  " + statusStyle(code).Render(string(code)) + " " + tail(f.Path, max(4, w-7-segsWidth(st)))
			out = append(out, joinEnds(" "+left, renderSegs(st), w))
		}
	}
	if len(r.commits) > 0 && h-len(out) > 2 {
		add("")
		add(sSection.Render("RECENT COMMITS"))
		for i, c := range r.commits {
			if len(out) >= h {
				break
			}
			mark := "  "
			if i < r.beyond {
				mark = sGreen.Render("+ ")
			}
			when := shortWhen(c.When)
			add(mark + fit(c.Subject, max(4, w-6-visibleWidth(when))) + "  " + sDim.Render(when))
		}
	}
	return out[:min(len(out), h)]
}

// statText is "+12 −3", leaving out a side that is zero.
func statText(s git.LineStat) []seg {
	var out []seg
	if s.Added > 0 {
		out = append(out, seg{fmt.Sprintf("+%d", s.Added), sGreen})
	}
	if s.Removed > 0 {
		t := fmt.Sprintf("−%d", s.Removed)
		if len(out) > 0 {
			t = " " + t
		}
		out = append(out, seg{t, sRed})
	}
	return out
}

func renderSegs(ss []seg) string {
	var b strings.Builder
	for _, s := range ss {
		b.WriteString(s.style.Render(s.text))
	}
	return b.String()
}
