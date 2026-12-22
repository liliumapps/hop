package tui

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/preview"
)

// The right side of Places for a repo: what it is, what is going on in it,
// and what happened last.

const (
	previewCommits = 20 // commits read; how many show depends on the height
	previewFiles   = 12 // changed files listed at most, to keep it a summary
	previewRecent  = 10 // commits listed at most
	leadLines      = 3  // lines of the README's opening
	leadWidth      = 90 // wider text is hard to read
)

type previewCache struct {
	commits   []git.Commit
	stashes   []git.Stash
	worktrees []git.Worktree // the other ones
	me        string         // git's user.name, to tell others' commits
	fetched   time.Time
	lead      string // the README's first paragraph
	loading   bool
	err       error

	stats    git.Stats
	statsFor string // the status the stats belong to
}

type previewMsg struct {
	path string
	pv   previewCache
}

type previewStatsMsg struct {
	path, print string
	stats       git.Stats
}

// readPreview reads what the preview of a place shows besides its status.
func readPreview(dir, repo string, unit bool) previewCache {
	var pv previewCache
	ctx := context.Background()
	if repo != "" {
		scope := ""
		if unit {
			scope = dir
		}
		pv.commits, pv.err = git.Log(ctx, repo, previewCommits, scope)
		pv.fetched = git.LastFetch(ctx, repo)
		pv.me = git.UserName(ctx, repo)
		pv.stashes = git.Stashes(ctx, repo)
		if git.HasWorktrees(repo) {
			for _, wt := range git.Worktrees(ctx, repo) {
				if wt.Path != repo && !wt.Bare {
					pv.worktrees = append(pv.worktrees, wt)
				}
			}
		}
	}
	pv.lead = preview.Lead(readReadme(dir))
	return pv
}

// statusPrint changes when the files of a status, or their contents, do.
func statusPrint(st git.Status) string {
	return fmt.Sprint(len(st.Files), st.Touched.UnixNano(), st.Files)
}

// previewStats counts changed lines for the selected repo once its status and
// preview are in.
func (m *model) previewStats(p place.Place) tea.Cmd {
	repo := place.RepoOf(p)
	pv, rs := m.previews[p.Path], m.states[repo]
	if repo == "" || pv == nil || pv.loading || rs == nil || !rs.loaded || len(rs.st.Files) == 0 {
		return nil
	}
	now := statusPrint(rs.st)
	if pv.statsFor == now {
		return nil
	}
	pv.statsFor = now
	files := rs.st.Files
	return func() tea.Msg {
		return previewStatsMsg{p.Path, now, git.ReadStats(context.Background(), repo, files)}
	}
}

func (m *model) repoPreviewBody(p place.Place, w, h int) []string {
	iw := max(1, w-1)
	var out []string
	add := func(s string) { out = append(out, fit(" "+s, w)) }
	section := func(t string, n int, right string) {
		add("")
		head := " " + sSection.Render(t)
		if n > 0 {
			head += sDimmer.Render(fmt.Sprintf("  %d", n))
		}
		out = append(out, joinEnds(head, right, w))
	}
	pv := m.previews[p.Path]
	if pv == nil {
		pv = &previewCache{}
	}
	repo := place.RepoOf(p)
	rs := m.states[repo]

	add(sTitle.Render(p.Name) + m.repoHeadline(p, rs, pv))
	add(sDimmer.Render(tildify(p.Path)))
	if pv.lead != "" {
		add("")
		for _, l := range wrap(pv.lead, min(iw-2, leadWidth), leadLines) {
			add(sDim.Render(l))
		}
	}
	if rs != nil && rs.jobErr != "" {
		section("LAST ERROR", 0, "")
		for _, l := range wrap(rs.jobErr, iw-2, 4) {
			add("  " + sRed.Render(l))
		}
	}

	// The lists share the height: what follows keeps a few rows, then each
	// takes what it needs.
	extra := 0
	if n := len(pv.stashes); n > 0 {
		extra += 2 + min(n, 3)
	}
	if n := len(pv.worktrees); n > 0 {
		extra += 2 + min(n, 4)
	}
	var units []place.Place
	if p.Kind == place.Repo {
		if units = m.ix.Units(p.Path); len(units) > 0 {
			extra += 3
		}
	}
	if h-len(out) < extra+12 {
		extra = 0 // too little room: changes and commits come first
	}

	if rs != nil && rs.loaded && rs.st.Err == nil {
		files := placeFiles(p, repo, rs.st.Files)
		if len(files) == 0 {
			add("")
			add(sGreen.Render("✓") + sDim.Render(" nothing uncommitted"))
		} else {
			var sum git.LineStat
			for _, f := range files {
				s := fileTotal(pv.stats, f.Path)
				sum.Added, sum.Removed = sum.Added+s.Added, sum.Removed+s.Removed
			}
			section("CHANGES", len(files), renderSegs(statText(sum)))
			commits := 0
			if n := len(pv.commits); n > 0 {
				commits = 2 + min(n, 5)
			}
			out = append(out, changeLines(files, pv.stats, w, min(previewFiles, max(3, h-len(out)-extra-commits)))...)
		}
	}
	if room := h - len(out) - extra - 2; len(pv.commits) > 0 && room > 0 {
		section("RECENT COMMITS", 0, "")
		ahead := 0
		if rs != nil && rs.loaded && p.Kind == place.Repo {
			ahead = rs.st.Ahead
		}
		out = append(out, commitLines(pv.commits, ahead, pv.me, w, min(room, previewRecent))...)
	}
	if n := len(pv.stashes); n > 0 && h-len(out) > 2 {
		section("STASHES", n, "")
		for _, s := range pv.stashes[:min(n, 3)] {
			out = append(out, joinEnds("   "+fit(s.Message, max(4, w-12)), sDimmer.Render(shortWhen(s.When)), w))
		}
	}
	if n := len(pv.worktrees); n > 0 && h-len(out) > 2 {
		section("OTHER WORKTREES", n, "")
		nameW := 0
		for _, wt := range pv.worktrees[:min(n, 4)] {
			nameW = max(nameW, lipgloss.Width(filepath.Base(wt.Path)))
		}
		for _, wt := range pv.worktrees[:min(n, 4)] {
			add("  " + fit(filepath.Base(wt.Path), min(nameW, iw/2)) + "   " + sCyan.Render(treeBranch(wt)))
		}
	}
	if len(units) > 0 && h-len(out) > 2 {
		section("PACKAGES", len(units), "")
		var names []string
		for _, u := range units {
			names = append(names, strings.TrimPrefix(u.Name, p.Name+"/"))
		}
		add("  " + sDim.Render(strings.Join(names, "  ")))
	}
	return out[:min(len(out), h)]
}

// repoHeadline is what follows the name: the branch and how it compares with
// its upstream as of the last fetch.
func (m *model) repoHeadline(p place.Place, rs *repoState, pv *previewCache) string {
	const gap = "   "
	var b strings.Builder
	add := func(s string) { b.WriteString(gap + s) }
	if p.Kind == place.Unit {
		add(sDimmer.Render("package"))
	}
	if rs == nil || !rs.loaded {
		if place.RepoOf(p) != "" {
			add(sDimmer.Render("…"))
		}
		return b.String()
	}
	st := rs.st
	if st.Err != nil {
		add(sErr.Render(st.Err.Error()))
		return b.String()
	}
	branch := sDim
	if oddBranch(st) != "" {
		branch = sCyan
	}
	add(branch.Render(branchLabel(st)))
	switch {
	case st.Detached:
		add(sDimmer.Render("detached"))
	case st.Upstream == "":
		add(sDimmer.Render("no upstream"))
	default:
		if !strings.HasSuffix(st.Upstream, "/"+st.Branch) {
			b.WriteString(sDimmer.Render(" → " + st.Upstream))
		}
		if st.Ahead > 0 {
			add(sGreen.Render(fmt.Sprintf("↑%d to push", st.Ahead)))
		}
		if st.Behind > 0 {
			add(sCyan.Render(fmt.Sprintf("↓%d to pull", st.Behind)))
		}
		if st.Ahead+st.Behind == 0 {
			add(sGreen.Render("✓") + sDim.Render(" in sync"))
		}
		if !pv.fetched.IsZero() {
			add(sDimmer.Render("fetched " + shortAge(pv.fetched)))
		}
	}
	if rs.busy != "" {
		add(sYellow.Render(progressive(rs.busy) + "…"))
	}
	return b.String()
}

// placeFiles are the changed files inside a place: all of a repo's, or the
// ones in a package.
func placeFiles(p place.Place, repo string, files []git.File) []git.File {
	if p.Kind != place.Unit {
		return files
	}
	var in []git.File
	for _, f := range files {
		if place.Within(filepath.Join(repo, filepath.FromSlash(f.Path)), p.Path) {
			in = append(in, f)
		}
	}
	return in
}

func fileTotal(st git.Stats, file string) git.LineStat {
	a, b := st.Unstaged[file], st.Staged[file]
	return git.LineStat{Added: a.Added + b.Added, Removed: a.Removed + b.Removed}
}

// fileLetter is the letter that says what happened to a file.
func fileLetter(f git.File) byte {
	switch {
	case f.Conflict:
		return 'U'
	case f.Untrack:
		return '?'
	case f.Y == '.':
		return f.X
	}
	return f.Y
}

// asideKind names files that are rarely what a change is about; "" for the rest.
func asideKind(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".ico", ".icns", ".heic", ".avif":
		return "image"
	case ".ttf", ".otf", ".woff", ".woff2":
		return "font"
	case ".lock", ".lockb", ".sum":
		return "lock file"
	case ".snap", ".map":
		return "generated file"
	}
	switch path.Base(p) {
	case "package-lock.json", "pnpm-lock.yaml", "npm-shrinkwrap.json":
		return "lock file"
	}
	return ""
}

// changeLines lists changed files with their line counts in at most room rows:
// conflicts first, then the rest in order, then images, lock files, and the
// like, with the ones in one folder on one row.
func changeLines(files []git.File, stats git.Stats, w, room int) []string {
	type row struct {
		code  byte
		path  string
		kind  string
		count int
	}
	var rows []row
	groups := map[string]int{} // folder, kind, and letter -> index in rows
	files = append([]git.File(nil), files...)
	rank := func(f git.File) int {
		switch {
		case f.Conflict:
			return 0
		case asideKind(f.Path) == "":
			return 1
		}
		return 2
	}
	sort.SliceStable(files, func(i, j int) bool { return rank(files[i]) < rank(files[j]) })
	for _, f := range files {
		r := row{code: fileLetter(f), path: f.Path, kind: asideKind(f.Path), count: 1}
		if r.kind != "" && !f.Conflict {
			key := path.Dir(f.Path) + "\x00" + r.kind + string(r.code)
			if i, ok := groups[key]; ok {
				rows[i].count++
				continue
			}
			groups[key] = len(rows)
		}
		rows = append(rows, r)
	}

	var out []string
	shown := 0
	for i, r := range rows {
		if i == room-1 && len(rows) > room {
			out = append(out, fit("   "+sDimmer.Render(fmt.Sprintf("… %d more", len(files)-shown)), w))
			break
		}
		shown += r.count
		right := renderSegs(statText(fileTotal(stats, r.path)))
		dir, base := path.Split(r.path)
		if r.count > 1 {
			right = sDimmer.Render(fmt.Sprintf("%d %ss", r.count, r.kind))
			if dir == "" {
				dir = "./"
			}
			base = ""
		}
		avail := max(4, w-8-lipgloss.Width(right))
		if dw := avail - lipgloss.Width(base); lipgloss.Width(dir) > dw {
			dir = tail(dir, max(0, dw))
		}
		left := "   " + statusStyle(r.code).Render(string(r.code)) + " " + sDimmer.Render(dir) + sText.Render(fit(base, min(avail, lipgloss.Width(base))))
		out = append(out, joinEnds(left, right, w))
	}
	return out
}

// commitLines lists commits in at most room rows. The first ahead ones are
// marked as not pushed, and commits by someone other than me name the author.
func commitLines(commits []git.Commit, ahead int, me string, w, room int) []string {
	var out []string
	for i, c := range commits[:min(len(commits), max(0, room))] {
		mark := "   "
		if i < ahead {
			mark = " " + sGreen.Render("↑") + " "
		}
		right := sDimmer.Render(fmt.Sprintf("%4s", shortWhen(c.When)))
		if me != "" && !strings.EqualFold(c.Author, me) && w >= 60 {
			right = sDimmer.Render(fit(c.Author, min(18, lipgloss.Width(c.Author)))+"  ") + right
		}
		out = append(out, joinEnds(mark+sText.Render(fit(c.Subject, max(4, w-6-lipgloss.Width(right)))), right, w))
	}
	return out
}
