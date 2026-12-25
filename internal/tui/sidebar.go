package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/views"
)

// The changes sidebar: one list in sections. Files that changed, what is
// staged, stashes, and the current branch's history. Selecting any row shows
// it in the diff pane.

type section int

const (
	secConflict section = iota
	secChanges          // unstaged and untracked files
	secStaged
	secStash
	secHistory
	secSince
)

var secNames = [...]string{"CONFLICTS", "CHANGES", "STAGED", "STASHES", "HISTORY", ""}

const historyPage = 50

// fileRow is a row of the sidebar.
type fileRow struct {
	header bool
	spacer bool
	sec    section
	count  int
	repo   string

	file   git.File   // file rows
	stash  git.Stash  // stash rows
	commit git.Commit // history rows
	ahead  bool       // commit not pushed yet
	base   bool       // the row with a whole diff: against the base, or of cmp
	cmp    *comparison
	since  bool // the "since your last look" row
	more   bool // "load more history"
}

func (r fileRow) selectable() bool {
	return !r.header && !r.spacer
}

func (r fileRow) isFile() bool {
	return r.selectable() && (r.sec == secConflict || r.sec == secChanges || r.sec == secStaged)
}

// repoGit is the per-repo history and stash state the sidebar shows.
type repoGit struct {
	loaded   bool
	loading  bool
	stashes  []git.Stash
	commits  []git.Commit
	unpushed map[string]bool
	fetched  time.Time
	n        int    // commits requested
	path     string // file history filter ("" for the whole branch)

	branches []git.Branch // local and remote branches, loaded in the background
}

type gitInfoMsg struct {
	repo string
	info repoGit
}

func (m *model) gitInfo(repo string) *repoGit {
	g := m.gits[repo]
	if g == nil {
		g = &repoGit{n: historyPage}
		m.gits[repo] = g
	}
	return g
}

// requestGitInfo loads stashes, history, and fetch time for repo.
func (m *model) requestGitInfo(repo string) tea.Cmd {
	if repo == "" {
		return nil
	}
	g := m.gitInfo(repo)
	if g.loading {
		return nil
	}
	g.loading = true
	n, path := g.n, g.path
	return func() tea.Msg {
		ctx := context.Background()
		info := repoGit{loaded: true, n: n, path: path}
		info.stashes = git.Stashes(ctx, repo)
		info.commits, _ = git.Log(ctx, repo, n, path)
		info.unpushed = git.Unpushed(ctx, repo)
		info.fetched = git.LastFetch(ctx, repo)
		info.branches, _ = git.AllBranches(ctx, repo)
		return gitInfoMsg{repo, info}
	}
}

func (m *model) openChanges(repo string) tea.Cmd {
	if repo == "" {
		return nil
	}
	m.resolveProjectViews(repo, true)
	v, ok := m.findView("changes")
	if !ok {
		v = views.View{ID: "changes", Name: "Changes", Kind: views.KindChanges, BuiltIn: true, GitOnly: true}
	}
	return m.openChangesWithView(repo, v)
}

func (m *model) openChangesWithView(repo string, v views.View) tea.Cmd {
	if repo == "" {
		return nil
	}
	m.saveProjectState()
	m.resolveProjectViews(repo, true)
	switching := repo != m.repo || m.mode != modeChanges
	m.mode = modeChanges
	m.activeView = v
	if repo != m.repo {
		m.ccur, m.coff, m.dscroll, m.dcur = 0, 0, 0, 0
		m.dsel = -1
		m.dsearch, m.dhits, m.dhitSet = "", nil, nil
		m.changesPreview = false
		m.diff, m.diffKey, m.dv, m.dd, m.dfiles = nil, "", nil, nil, nil
		m.rows = nil
		m.selKey = ""
	}
	if switching {
		if p := m.st.Project(repo); p != nil {
			m.changesPreview = p.ChangesPreview
			if p.ChangesSel != "" {
				m.selKey = p.ChangesSel
			}
		}
	}
	m.focusDiff = m.hideSide
	m.repo = repo
	m.markSeen(repo)
	m.repos = []string{repo}
	m.multiRoot = ""
	m.buildRows()
	cmds := []tea.Cmd{m.requestStatus(repo, true), m.requestGitInfo(repo)}
	if m.changesPreview {
		if r, ok := m.currentRow(); ok && r.isFile() {
			cmds = append(cmds, m.requestPreview(filepath.Join(r.repo, filepath.FromSlash(r.file.Path)), r.file.Path, false))
		} else {
			cmds = append(cmds, m.requestDiff())
		}
	} else {
		cmds = append(cmds, m.requestDiff())
	}
	return tea.Batch(cmds...)
}

func (m *model) openLogWithView(repo string, v views.View) tea.Cmd {
	if repo == "" {
		return nil
	}
	m.saveProjectState()
	m.resolveProjectViews(repo, true)
	m.mode = modeLog
	m.activeView = v
	m.changesPreview = false
	if repo != m.repo {
		m.dscroll, m.dcur = 0, 0
		m.dsel = -1
		m.dsearch, m.dhits, m.dhitSet = "", nil, nil
		m.diff, m.diffKey, m.dv, m.dd, m.dfiles = nil, "", nil, nil, nil
	}
	m.ccur, m.coff = 0, 0
	m.selKey = ""
	m.focusDiff = m.hideSide
	m.ft.focused = false
	m.logFiltering = false
	m.logFilter.Blur()
	m.logFilter.SetValue("")
	m.repo = repo
	m.markSeen(repo)
	m.repos = []string{repo}
	m.multiRoot = ""
	m.buildRows()
	return tea.Batch(m.requestStatus(repo, false), m.requestGitInfo(repo), m.requestDiff())
}

// rowKey identifies a row across rebuilds so the selection survives refreshes.
func rowKey(r fileRow) string {
	switch {
	case r.isFile():
		return fmt.Sprintf("%s\x00%d\x00%s", r.repo, r.sec, r.file.Path)
	case r.sec == secStash:
		return fmt.Sprintf("%s\x00stash\x00%d", r.repo, r.stash.Index)
	case r.since:
		return r.repo + "\x00since"
	case r.cmp != nil:
		return r.repo + "\x00compare\x00" + r.cmp.key()
	case r.base:
		return r.repo + "\x00base"
	case r.more:
		return r.repo + "\x00more"
	case r.sec == secHistory:
		return r.repo + "\x00commit\x00" + r.commit.Hash
	}
	return ""
}

func (m *model) buildRows() {
	keep := m.selKey
	keepPath := ""
	if r, ok := m.currentRow(); ok {
		keep, keepPath = rowKey(r), r.file.Path
	}
	m.rows = m.rows[:0]
	for _, repo := range m.repos {
		m.appendRepoRows(repo)
	}
	m.pruneMarks()
	// Keep the selection: same row, else the same file in another section.
	idx := -1
	for i, r := range m.rows {
		if r.selectable() && rowKey(r) == keep {
			idx = i
			break
		}
	}
	if idx < 0 && keepPath != "" {
		for i, r := range m.rows {
			if r.isFile() && r.file.Path == keepPath {
				idx = i
				break
			}
		}
	}
	// On initial Log load, highlight the latest commit first (compare with base stays right above).
	if idx < 0 && m.mode == modeLog && keep == "" && m.cmp[m.repo] == nil {
		for i, r := range m.rows {
			if r.selectable() && r.sec == secHistory && !r.base && !r.more {
				idx = i
				break
			}
		}
	}
	// Open on the first file, not on the summary above it.
	if idx < 0 && m.mode == modeChanges && keep == "" {
		for i, r := range m.rows {
			if r.isFile() {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		idx = m.ccur
	}
	m.ccur = idx
	m.fixFileCursor(1)
	if r, ok := m.currentRow(); ok {
		m.selKey = rowKey(r)
	}
}

func (m *model) appendRepoRows(repo string) {
	multi := len(m.repos) > 1
	if multi {
		if len(m.rows) > 0 {
			m.rows = append(m.rows, fileRow{spacer: true})
		}
		m.rows = append(m.rows, fileRow{header: true, sec: -1, repo: repo})
	}
	if m.mode != modeLog {
		if rs := m.states[repo]; !multi && rs != nil && rs.since.n > 0 {
			m.rows = append(m.rows, fileRow{sec: secSince, since: true, count: rs.since.n, repo: repo})
		}
		if rs := m.states[repo]; rs != nil && rs.loaded {
			buckets := make([][]git.File, 3)
			for _, f := range rs.st.Files {
				switch {
				case f.Conflict:
					buckets[secConflict] = append(buckets[secConflict], f)
				case f.Untrack:
					buckets[secChanges] = append(buckets[secChanges], f)
				default:
					if f.X != '.' {
						buckets[secStaged] = append(buckets[secStaged], f)
					}
					if f.Y != '.' {
						buckets[secChanges] = append(buckets[secChanges], f)
					}
				}
			}
			for s, files := range buckets {
				if len(files) == 0 {
					continue
				}
				sort.SliceStable(files, func(i, j int) bool {
					if files[i].Untrack != files[j].Untrack {
						return !files[i].Untrack
					}
					return files[i].Path < files[j].Path
				})
				if len(m.rows) > 0 && !(multi && m.rows[len(m.rows)-1].header && m.rows[len(m.rows)-1].sec < 0) {
					m.rows = append(m.rows, fileRow{spacer: true})
				}
				m.rows = append(m.rows, fileRow{header: true, sec: section(s), count: len(files), repo: repo})
				for _, f := range files {
					m.rows = append(m.rows, fileRow{sec: section(s), file: f, repo: repo})
				}
			}
		}
		if multi {
			return // stashes belong to one repo's view
		}
		if g := m.gits[repo]; g != nil && g.loaded && len(g.stashes) > 0 {
			if len(m.rows) > 0 {
				m.rows = append(m.rows, fileRow{spacer: true})
			}
			m.rows = append(m.rows, fileRow{header: true, sec: secStash, count: len(g.stashes), repo: repo})
			for _, st := range g.stashes {
				m.rows = append(m.rows, fileRow{sec: secStash, stash: st, repo: repo})
			}
		}
		return
	}

	// Log view: a comparison, or compare with base + branch commit history (with optional inline filter).
	g, cmp := m.gits[repo], m.cmp[repo]
	if cmp == nil && (g == nil || !g.loaded) {
		return
	}
	if g == nil {
		g = &repoGit{}
	}
	all, n := g.commits, g.n
	if cmp != nil {
		all, n = cmp.commits, cmp.n
	}
	q := strings.ToLower(strings.TrimSpace(m.logFilter.Value()))
	var commits []git.Commit
	if q == "" {
		commits = all
	} else {
		for _, c := range all {
			if strings.Contains(strings.ToLower(c.Subject), q) ||
				strings.Contains(strings.ToLower(c.Hash), q) ||
				strings.Contains(strings.ToLower(c.Author), q) {
				commits = append(commits, c)
			}
		}
	}
	m.rows = append(m.rows, fileRow{header: true, sec: secHistory, count: len(commits), repo: repo})
	if (cmp != nil || g.path == "") && q == "" {
		m.rows = append(m.rows, fileRow{sec: secHistory, base: true, cmp: cmp, repo: repo})
	}
	for _, c := range commits {
		m.rows = append(m.rows, fileRow{sec: secHistory, commit: c, ahead: g.unpushed[c.Hash], repo: repo})
	}
	if q == "" && len(all) >= n {
		m.rows = append(m.rows, fileRow{sec: secHistory, more: true, repo: repo})
	}
}

func (m *model) logSidebarHasFilter() bool {
	return m.mode == modeLog && (m.logFiltering || strings.TrimSpace(m.logFilter.Value()) != "")
}

func (m *model) changesSidebarHeight() int {
	h := m.bodyHeight()
	if m.logSidebarHasFilter() {
		h -= 2 // filter input + hairline separator
	}
	h -= m.fileTreeHeight()
	return max(1, h)
}

func (m *model) fixFileCursor(dir int) {
	n := len(m.rows)
	if n == 0 {
		m.ccur, m.coff = 0, 0
		return
	}
	if dir < 0 {
		dir = -1
	} else {
		dir = 1
	}
	m.ccur = max(0, min(m.ccur, n-1))
	for i := 0; i < n && !m.rows[m.ccur].selectable(); i++ {
		next := m.ccur + dir
		if next < 0 || next >= n {
			dir = -dir
			next = m.ccur + dir
		}
		m.ccur = max(0, min(next, n-1))
	}
	h := m.changesSidebarHeight()
	if m.ccur < m.coff {
		m.coff = m.ccur
		if m.coff > 0 && m.rows[m.coff-1].header {
			m.coff--
		}
	}
	if m.ccur >= m.coff+h {
		m.coff = m.ccur - h + 1
	}
	m.coff = max(0, min(m.coff, max(0, n-h)))
}

func (m *model) currentRow() (fileRow, bool) {
	if m.ccur < 0 || m.ccur >= len(m.rows) || !m.rows[m.ccur].selectable() {
		return fileRow{}, false
	}
	return m.rows[m.ccur], true
}

// rowRepo is the repo of the selected row (the view's repo when none).
func (m *model) rowRepo() string {
	if r, ok := m.currentRow(); ok && r.repo != "" {
		return r.repo
	}
	return m.repo
}

// jumpSection moves the selection to the first row of the next or previous section.
func (m *model) jumpSection(dir int) tea.Cmd {
	for i := m.ccur + dir; i >= 0 && i < len(m.rows); i += dir {
		if m.rows[i].header && i+1 < len(m.rows) && m.rows[i+1].selectable() {
			if dir < 0 && i+1 >= m.ccur {
				continue
			}
			m.ccur = i + 1
			m.fixFileCursor(1)
			return m.selectionChanged()
		}
	}
	return nil
}

// selectionChanged loads what the new selection needs.
func (m *model) selectionChanged() tea.Cmd {
	m.dx = 0
	m.dsel = -1
	m.land = landing{}
	r, ok := m.currentRow()
	if !ok {
		return nil
	}
	m.selKey = rowKey(r)
	if c := m.cmp[r.repo]; r.more && c != nil {
		c.n += historyPage
		return m.loadComparison(r.repo)
	}
	if r.more {
		g := m.gitInfo(r.repo)
		g.n += historyPage
		return m.requestGitInfo(r.repo)
	}
	if m.changesPreview {
		if r.isFile() {
			return m.requestPreview(filepath.Join(r.repo, filepath.FromSlash(r.file.Path)), r.file.Path, false)
		}
		m.changesPreview = false
	}
	return m.requestDiff()
}

func (m *model) selectFile(delta int) tea.Cmd {
	m.ccur += delta
	m.fixFileCursor(delta)
	return m.selectionChanged()
}

// requestDiff shows the selected row unless it is on screen already.
func (m *model) requestDiff() tea.Cmd { return m.readDiff(false) }

// reloadDiff re-reads the row on screen: an agent may have edited the file
// again without its status changing. The view moves only if the diff did.
func (m *model) reloadDiff() tea.Cmd { return m.readDiff(true) }

// startDiff registers a diff read and returns how to tag its result.
func (m *model) startDiff(key, row string, auto bool, read func() diffMsg) tea.Cmd {
	if row != m.diffRow {
		m.dscroll, m.dcur, m.dx = 0, 0, 0 // a different row, not a re-render
		m.diffRow = row
	}
	m.diffKey = key
	m.diffSeq++
	m.diffBusy = true
	seq := m.diffSeq
	return func() tea.Msg {
		msg := read()
		msg.key, msg.row, msg.seq, msg.auto = key, row, seq, auto
		return msg
	}
}

func (m *model) readDiff(again bool) tea.Cmd {
	r, ok := m.currentRow()
	if !ok || r.more {
		if !ok {
			m.diff, m.diffKey, m.dv, m.dd, m.dfiles = nil, "", nil, nil, nil
			m.shownRow, m.shownFP, m.raw = "", "", ""
		}
		return nil
	}
	if m.changesPreview && r.isFile() {
		return m.requestPreview(filepath.Join(r.repo, filepath.FromSlash(r.file.Path)), r.file.Path, false)
	}
	width := m.diffWidth()
	row := rowKey(r)
	key := row + fmt.Sprintf("\x00%v", m.fullCtx)
	filter := ""
	if r.isFile() {
		filter = m.diffFilter(width)
		if filter != "" {
			key += fmt.Sprintf("\x00%d", width) // filters render for a width
		}
	}
	repo := r.repo
	since := m.state(repo).since.tree
	if r.since {
		key += "\x00" + since
	}
	auto := key == m.diffKey
	if auto && (!again || m.diffBusy || (!r.isFile() && !r.base)) {
		return nil // commits, stashes, and snapshots never change
	}
	switch {
	case r.since:
		s, mu := m.snaps(repo)
		base, when := m.rev.Repo(repo).Seen, m.seenWhen(repo)
		return m.startDiff(key, row, auto, func() diffMsg {
			mu.Lock()
			defer mu.Unlock()
			patch, err := s.Diff(context.Background(), base, since)
			return diffMsg{res: git.DiffResult{Raw: patch}, err: err, multi: true,
				header: []string{"Everything that changed since your last look, " + when, "Commits included. M marks it all as seen."}}
		})
	case r.sec == secStash:
		st := r.stash
		return m.startDiff(key, row, auto, func() diffMsg {
			patch, err := git.StashPatch(context.Background(), repo, st.Index)
			return diffMsg{res: git.DiffResult{Raw: patch}, err: err, multi: true}
		})
	case r.cmp != nil:
		src, dst, direct := r.cmp.src, r.cmp.dst, r.cmp.direct
		return m.startDiff(key, row, auto, func() diffMsg {
			patch, note, err := git.CompareDiff(context.Background(), repo, src, dst, direct)
			var hdr []string
			if note != "" {
				hdr = []string{note}
			}
			return diffMsg{res: git.DiffResult{Raw: patch}, err: err, multi: true, header: hdr}
		})
	case r.base:
		return m.startDiff(key, row, auto, func() diffMsg {
			patch, base, err := git.BaseDiff(context.Background(), repo)
			var hdr []string
			if err == nil && strings.TrimSpace(patch) == "" {
				hdr = []string{"No commits on this branch beyond " + base}
			}
			return diffMsg{res: git.DiffResult{Raw: patch}, err: err, multi: true, header: hdr}
		})
	case r.sec == secHistory:
		hash := r.commit.Hash
		return m.startDiff(key, row, auto, func() diffMsg {
			info, patch, err := git.Show(context.Background(), repo, hash)
			var hdr []string
			if info.Author != "" || info.When != "" {
				// Pane header already shows hash + subject; body shows author/date + extended message only.
				hdr = append(hdr, fmt.Sprintf("%s · %s · %s", info.Author, info.When, info.Date))
			}
			if len(info.Message) > 1 {
				hdr = append(hdr, info.Message[1:]...)
			}
			return diffMsg{res: git.DiffResult{Raw: patch}, err: err, multi: true, header: hdr}
		})
	}
	f, staged := r.file, r.sec == secStaged
	opt := git.DiffOptions{Filter: filter, Width: width}
	if m.fullCtx {
		opt.Context = 1 << 20
	}
	return m.startDiff(key, row, auto, func() diffMsg {
		// Contents first: an edit in between then counts as unseen.
		fp := git.Fingerprint(repo, f.Path)
		res, err := git.Diff(context.Background(), repo, f, staged, opt)
		return diffMsg{path: f.Path, res: res, err: err, print: fp}
	})
}
