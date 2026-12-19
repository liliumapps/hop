package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/preview"
)

// A folder of repos (a workspace) gets a dashboard: aligned columns in the
// list, a summary in the preview, and folder-wide commands.

const (
	wsMaxRepos   = 40 // repos summarised per folder
	wsMaxEntries = 24 // top-level entries sampled for non-git folder previews
)

type folderEntry struct {
	name  string
	isDir bool
	size  int64
}

// wsInfo is the per-folder summary: each repo's latest commit, fetch time, and
// top-level directory entries (for non-git / mixed folder previews).
type wsInfo struct {
	loading   bool
	latest    map[string]git.Commit
	fetched   map[string]time.Time
	entries   []folderEntry
	dirCount  int
	fileCount int
}

type wsMsg struct {
	dir  string
	info wsInfo
}

// wsDir is the folder workspace commands act on: the opened folder, else the
// selected folder.
func (m *model) wsDir() (place.Place, bool) {
	if sc, ok := m.scope(); ok {
		return sc, true
	}
	if p, ok := m.selected(); ok && p.Kind == place.Group {
		return p, true
	}
	return place.Place{}, false
}

func (m *model) wsRepos(dir string) []string {
	var out []string
	for _, r := range m.ix.ReposUnder(dir) {
		out = append(out, r.Path)
	}
	return out
}

// requestWorkspace loads statuses, latest commits, and fetch times for a folder.
func (m *model) requestWorkspace(dir string) tea.Cmd {
	repos := m.wsRepos(dir)
	if len(repos) > wsMaxRepos {
		repos = repos[:wsMaxRepos]
	}
	cmds := make([]tea.Cmd, 0, len(repos)+1)
	for _, r := range repos {
		cmds = append(cmds, m.requestStatus(r, false))
	}
	if w := m.ws[dir]; w == nil {
		m.ws[dir] = &wsInfo{loading: true}
		sem := m.sem
		cmds = append(cmds, func() tea.Msg {
			info := wsInfo{latest: map[string]git.Commit{}, fetched: map[string]time.Time{}}
			info.entries, info.dirCount, info.fileCount = readFolderEntries(dir)
			var mu sync.Mutex
			var wg sync.WaitGroup
			for _, r := range repos {
				wg.Add(1)
				go func(r string) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					ctx := context.Background()
					cs, _ := git.Log(ctx, r, 1, "")
					f := git.LastFetch(ctx, r)
					mu.Lock()
					defer mu.Unlock()
					if len(cs) > 0 {
						info.latest[r] = cs[0]
					}
					info.fetched[r] = f
				}(r)
			}
			wg.Wait()
			return wsMsg{dir, info}
		})
	}
	return tea.Batch(cmds...)
}

// needsAttention describes why a repo needs a look, or "" when it is clean and in sync.
func needsAttention(st git.Status) string {
	var why []string
	s, mo, u, c := st.Counts()
	if c > 0 {
		why = append(why, fmt.Sprintf("%d conflicts", c))
	}
	if n := s + mo + u; n > 0 {
		why = append(why, fmt.Sprintf("%d changed", n))
	}
	if st.Ahead > 0 {
		why = append(why, fmt.Sprintf("%d to push", st.Ahead))
	}
	if st.Behind > 0 {
		why = append(why, fmt.Sprintf("%d to pull", st.Behind))
	}
	return strings.Join(why, ", ")
}

// wsSummary returns how many repos need attention and the loaded count.
func (m *model) wsSummary(dir string) (attention, loaded, total int) {
	repos := m.wsRepos(dir)
	for _, r := range repos {
		if rs := m.states[r]; rs != nil && rs.loaded {
			loaded++
			if rs.st.Err == nil && needsAttention(rs.st) != "" {
				attention++
			}
		}
	}
	return attention, loaded, len(repos)
}

// readFolderEntries samples top-level non-hidden directories and files in dir.
func readFolderEntries(dir string) (entries []folderEntry, dirCount, fileCount int) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, 0
	}
	var dirs, files []folderEntry
	for _, de := range des {
		name := de.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		if de.IsDir() {
			dirs = append(dirs, folderEntry{name: name, isDir: true})
			continue
		}
		var sz int64
		if fi, ierr := de.Info(); ierr == nil {
			sz = fi.Size()
		}
		files = append(files, folderEntry{name: name, size: sz})
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i].name) < strings.ToLower(dirs[j].name) })
	sort.Slice(files, func(i, j int) bool { return strings.ToLower(files[i].name) < strings.ToLower(files[j].name) })
	all := make([]folderEntry, 0, min(wsMaxEntries, len(dirs)+len(files)))
	all = append(all, dirs...)
	all = append(all, files...)
	if len(all) > wsMaxEntries {
		all = all[:wsMaxEntries]
	}
	return all, len(dirs), len(files)
}

func formatCompactSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// wsPreviewBody renders the redesigned Home folder preview: a tight 2-line split
// header with health rollup, color-coded repo status chips, compact clean-repo
// summary, tight Recent Activity columns, Branches, non-git Contents, and README.
func (m *model) wsPreviewBody(p place.Place, w, h int) []string {
	iw := max(1, w-1)
	var out []string
	add := func(s string) {
		if s == "" {
			out = append(out, fit("", w))
			return
		}
		out = append(out, fit(" "+s, w))
	}
	section := func(title, count string) {
		if len(out) > 0 && out[len(out)-1] != fit("", w) {
			add("")
		}
		if count != "" {
			add(sSection.Render(title) + sDim.Render("  "+count))
		} else {
			add(sSection.Render(title))
		}
	}

	repos := m.wsRepos(p.Path)
	ws := m.ws[p.Path]
	pv := m.previews[p.Path]

	rel := func(r string) string {
		s, err := filepath.Rel(p.Path, r)
		if err != nil || s == "." {
			return filepath.Base(r)
		}
		return filepath.ToSlash(s)
	}

	// Collect per-repo metrics for workspaces that contain git repos.
	type attItem struct {
		name  string
		st    git.Status
		newUp int
	}
	var attention []attItem
	var clean []string
	branches := map[string][]string{}
	loaded, dirtyRepos, pushRepos, pullRepos, newRepos, stashCount := 0, 0, 0, 0, 0, 0
	baseCounts := map[string]int{}
	for _, r := range repos {
		baseCounts[filepath.Base(r)]++
	}
	shortRepo := func(r string) string {
		if baseCounts[filepath.Base(r)] == 1 {
			return filepath.Base(r)
		}
		return rel(r)
	}
	for _, r := range repos {
		rs := m.states[r]
		if rs == nil || !rs.loaded || rs.st.Err != nil {
			continue
		}
		loaded++
		st := rs.st
		if st.Branch != "" {
			branches[st.Branch] = append(branches[st.Branch], shortRepo(r))
		}
		if st.Dirty() {
			dirtyRepos++
		}
		if st.Ahead > 0 {
			pushRepos++
		}
		if st.Behind > 0 {
			pullRepos++
			if rs.newUp > 0 {
				newRepos++
			}
		}
		stashCount += st.Stashes
		if needsAttention(st) != "" {
			attention = append(attention, attItem{name: rel(r), st: st, newUp: rs.newUp})
		} else {
			clean = append(clean, shortRepo(r))
		}
	}

	// Row 0 & Row 1: compact left/right-split folder header + hairline rule.
	left0 := " " + sTitle.Render(p.Name) + sDimmer.Render("  folder")
	left1 := " " + sDim.Render(tildify(p.Path))
	var right0, right1 string
	if len(repos) > 0 {
		r0 := []string{sDim.Render(fmt.Sprintf("%d repo%s", len(repos), plural(len(repos))))}
		switch {
		case loaded < len(repos):
			r0 = append(r0, sDimmer.Render(fmt.Sprintf("%d/%d loaded", loaded, len(repos))))
		case dirtyRepos > 0:
			r0 = append(r0, sYellow.Render(fmt.Sprintf("%d dirty", dirtyRepos)))
		default:
			r0 = append(r0, sGreen.Render("all clean"))
		}
		right0 = strings.Join(r0, sDimmer.Render(" · "))

		var r1 []string
		if pushRepos > 0 {
			r1 = append(r1, sGreen.Render(fmt.Sprintf("↑%d push", pushRepos)))
		}
		if pullRepos > 0 {
			r1 = append(r1, sRed.Render(fmt.Sprintf("↓%d pull", pullRepos)))
		}
		if newRepos > 0 {
			r1 = append(r1, sNew.Render(fmt.Sprintf("%d new", newRepos)))
		}
		if stashCount > 0 {
			r1 = append(r1, sAccent.Render(fmt.Sprintf("≡%d stash", stashCount)))
		}
		if ws != nil && len(ws.fetched) > 0 {
			var newest time.Time
			for _, t := range ws.fetched {
				if t.After(newest) {
					newest = t
				}
			}
			if !newest.IsZero() {
				r1 = append(r1, sDimmer.Render("fetched "+shortWhen(git.Ago(newest))))
			}
		}
		right1 = strings.Join(r1, sDimmer.Render(" · "))
	} else if ws != nil && !ws.loading {
		var parts []string
		if ws.dirCount > 0 {
			parts = append(parts, sDim.Render(fmt.Sprintf("%d folder%s", ws.dirCount, plural(ws.dirCount))))
		}
		if ws.fileCount > 0 {
			parts = append(parts, sDim.Render(fmt.Sprintf("%d file%s", ws.fileCount, plural(ws.fileCount))))
		}
		if len(parts) == 0 {
			parts = append(parts, sDimmer.Render("empty"))
		}
		right0 = strings.Join(parts, sDimmer.Render(" · "))
	}
	out = append(out, joinEnds(left0, right0, w))
	if right1 != "" {
		out = append(out, joinEnds(left1, right1, w))
	} else {
		out = append(out, fit(left1, w))
	}
	add(sDivider.Render(strings.Repeat("─", max(0, iw-1))))

	if len(repos) == 0 {
		m.wsNonGitBody(ws, pv, iw, h, &out, add, section)
		if len(out) > h {
			out = out[:h]
		}
		return out
	}

	// ---- Workspace with git repos ----
	rem := func() int { return h - len(out) }

	// 0) Active or failed workspace job progress & failure details
	if rep := m.wsJobs[p.Path]; rep != nil && (rep.running || len(rep.failures) > 0) && rem() >= 2 {
		if rep.running {
			prog := fmt.Sprintf("%d/%d", rep.done+rep.skipped+len(rep.failures), rep.total)
			if rep.done > 0 {
				prog += fmt.Sprintf(" · %d ok", rep.done)
			}
			if rep.skipped > 0 {
				prog += fmt.Sprintf(" · %d skipped", rep.skipped)
			}
			if len(rep.failures) > 0 {
				prog += fmt.Sprintf(" · %d failed", len(rep.failures))
			}
			add(sYellow.Render(rep.label+"…") + sDim.Render("  "+prog))
		} else {
			summary := fmt.Sprintf("%s %d", rep.label, rep.done)
			if rep.skipped > 0 {
				summary += fmt.Sprintf(" · %d skipped", rep.skipped)
			}
			summary += fmt.Sprintf(" · %d failed", len(rep.failures))
			add(sSection.Render("LAST RUN") + sDim.Render("  "+summary))
		}
		if len(rep.failures) > 0 && rem() > 0 {
			maxFail := min(len(rep.failures), max(2, min(6, rem()/2)))
			for i := 0; i < maxFail && rem() > 0; i++ {
				f := rep.failures[i]
				add("  " + sRed.Render("✗ "+f.name) + sDim.Render("  "+f.err))
			}
			if len(rep.failures) > maxFail && rem() > 0 {
				add(sDim.Render(fmt.Sprintf("  … +%d more failures", len(rep.failures)-maxFail)))
			}
		}
		if rem() > 0 {
			add("")
		}
	}

	// 1) NEEDS ATTENTION (or all-clean banner)
	if len(attention) > 0 {
		add(sSection.Render("NEEDS ATTENTION") + sDim.Render(fmt.Sprintf("  %d", len(attention))))
		maxAtt := min(len(attention), max(3, min(previewRepos, rem()/2+1)))
		attW := 10
		for i := 0; i < maxAtt; i++ {
			attW = max(attW, lipgloss.Width(attention[i].name))
		}
		attW = min(attW, max(12, min(26, iw*44/100)))
		badgeW := max(8, iw-2-attW-2)
		for i := 0; i < maxAtt && rem() > 0; i++ {
			it := attention[i]
			add("  " + fit(it.name, attW) + "  " + formatRepoStatusChips(it.st, it.newUp, badgeW))
		}
		if len(attention) > maxAtt && rem() > 0 {
			add(sDim.Render(fmt.Sprintf("  … %d more   tab shows only these", len(attention)-maxAtt)))
		}
	} else if loaded > 0 && rem() > 0 {
		add(sGreen.Render(fmt.Sprintf("✓ all %d repo%s clean and in sync", len(repos), plural(len(repos)))))
	}

	// 2) CLEAN repos (compact wrapped 1–2 line rollup)
	if len(clean) > 0 && rem() >= 3 {
		sort.Strings(clean)
		maxLines := 2
		if len(attention) == 0 {
			maxLines = 3
		}
		title := "CLEAN"
		if len(attention) == 0 {
			title = "REPOS"
		}
		section(title, fmt.Sprintf("%d", len(clean)))
		for _, ln := range packNames(clean, iw-2, maxLines) {
			if rem() <= 0 {
				break
			}
			add("  " + sDim.Render(ln))
		}
	}

	// 3) RECENT ACTIVITY (tight per-section repo column so commit subjects breathe)
	if ws != nil && len(ws.latest) > 0 && rem() >= 3 {
		type rc struct {
			repo string
			name string
			c    git.Commit
			at   time.Duration
		}
		list := make([]rc, 0, len(ws.latest))
		for r, c := range ws.latest {
			list = append(list, rc{repo: r, name: shortRepo(r), c: c, at: parseAgo(c.When)})
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].at != list[j].at {
				return list[i].at < list[j].at
			}
			return list[i].name < list[j].name
		})
		// Leave room for BRANCHES if there are non-default/multiple branches and height allows.
		showBranches := shouldShowBranches(branches)
		reserve := 0
		if showBranches && rem() >= 7 {
			reserve = 2 + min(len(branches), 2)
		}
		maxRecent := min(5, min(len(list), max(1, rem()-2-reserve)))
		if maxRecent > 0 {
			section("RECENT ACTIVITY", "")
			rcW := 8
			for i := 0; i < maxRecent; i++ {
				rcW = max(rcW, lipgloss.Width(list[i].name))
			}
			rcW = min(rcW, max(10, min(18, iw*30/100)))
			for i := 0; i < maxRecent && rem() > 0; i++ {
				x := list[i]
				when := shortWhen(x.c.When)
				hash := x.c.Hash
				if len(hash) > 7 {
					hash = hash[:7]
				}
				subjW := max(4, iw-2-rcW-2-8-lipgloss.Width(when)-3)
				add("  " + fit(x.name, rcW) + "  " + sOrange.Render(fit(hash, 7)) + " " + fit(x.c.Subject, subjW) + "  " + sDim.Render(when))
			}
		}
	}

	// 4) BRANCHES (shown when multiple branches or a non-main/master branch is active)
	if shouldShowBranches(branches) && rem() >= 3 {
		type bc struct {
			b     string
			repos []string
		}
		list := make([]bc, 0, len(branches))
		for b, rs := range branches {
			sort.Strings(rs)
			list = append(list, bc{b: b, repos: rs})
		}
		sort.Slice(list, func(i, j int) bool {
			if len(list[i].repos) != len(list[j].repos) {
				return len(list[i].repos) > len(list[j].repos)
			}
			return list[i].b < list[j].b
		})
		section("BRANCHES", "")
		if len(list) == 1 {
			x := list[0]
			add("  " + sCyan.Render(x.b) + sDim.Render(fmt.Sprintf(" ×%d", len(x.repos))))
		} else {
			for i, x := range list {
				if rem() <= 0 {
					break
				}
				if i == 3 && len(list) > 4 {
					add("  " + sDimmer.Render(fmt.Sprintf("+%d more branches", len(list)-i)))
					break
				}
				line := sCyan.Render(x.b) + sDim.Render(fmt.Sprintf(" ×%d", len(x.repos)))
				if x.b != "main" && x.b != "master" && len(x.repos) <= 3 {
					line += sDimmer.Render("  (" + strings.Join(x.repos, ", ") + ")")
				}
				add("  " + line)
			}
		}
	}

	// 5) README excerpt if remaining space permits
	if pv != nil && pv.readme != "" && rem() >= 4 {
		section("README", "")
		bodyRem := rem()
		if pv.readmeIsMD {
			for _, l := range preview.RenderExcerpt(pv.readme, iw-2, min(bodyRem, 10)) {
				add("  " + l)
			}
		} else {
			for _, l := range wrap(pv.readme, iw-2, min(bodyRem, 6)) {
				add("  " + sDim.Render(l))
			}
		}
	}

	if len(out) > h {
		out = out[:h]
	}
	return out
}

func (m *model) wsNonGitBody(ws *wsInfo, pv *previewCache, iw, h int, out *[]string, add func(string), section func(string, string)) {
	rem := func() int { return h - len(*out) }
	if ws == nil || ws.loading {
		add(sDim.Render("loading folder…"))
		return
	}
	if len(ws.entries) == 0 {
		add(sDimmer.Render("(empty folder)"))
	} else {
		add(sSection.Render("CONTENTS"))
		reserveReadme := 0
		if pv != nil && pv.readme != "" && rem() >= 8 {
			reserveReadme = min(7, rem()/2)
		}
		availRows := max(1, rem()-reserveReadme)
		twoCol := iw >= 46 && len(ws.entries) > 1
		shown := 0
		if twoCol {
			colW := (iw - 4) / 2
			maxRows := min(availRows, (len(ws.entries)+1)/2)
			if len(ws.entries) > maxRows*2 && maxRows > 1 {
				maxRows--
			}
			for r := 0; r < maxRows && rem() > 0; r++ {
				li := r * 2
				ri := li + 1
				leftCell := formatFolderCell(ws.entries[li], colW)
				if ri < len(ws.entries) {
					rightCell := formatFolderCell(ws.entries[ri], colW)
					add("  " + leftCell + "  " + rightCell)
					shown += 2
				} else {
					add("  " + leftCell)
					shown++
				}
			}
		} else {
			maxRows := min(availRows, len(ws.entries))
			if len(ws.entries) > maxRows && maxRows > 1 {
				maxRows--
			}
			for i := 0; i < maxRows && rem() > 0; i++ {
				add("  " + formatFolderCell(ws.entries[i], iw-2))
				shown++
			}
		}
		totalItems := ws.dirCount + ws.fileCount
		if totalItems > shown && rem() > 0 {
			add(sDimmer.Render(fmt.Sprintf("  … %d more   ^p browse files", totalItems-shown)))
		}
	}
	if pv != nil && pv.readme != "" && rem() >= 4 {
		section("README", "")
		bodyRem := rem()
		if pv.readmeIsMD {
			for _, l := range preview.RenderExcerpt(pv.readme, iw-2, min(bodyRem, 12)) {
				add("  " + l)
			}
		} else {
			for _, l := range wrap(pv.readme, iw-2, min(bodyRem, 6)) {
				add("  " + sDim.Render(l))
			}
		}
	}
}

func formatFolderCell(e folderEntry, w int) string {
	if e.isDir {
		return fit(sDim.Render("▸ ")+sOrange.Render(e.name+"/"), w)
	}
	sz := formatCompactSize(e.size)
	nameW := max(4, w-2-len(sz)-1)
	return "  " + fit(e.name, nameW) + " " + sDim.Render(sz)
}

func formatRepoStatusChips(st git.Status, newUp, maxW int) string {
	s, mo, u, c := st.Counts()
	var parts []string
	if c > 0 {
		parts = append(parts, sRed.Render(fmt.Sprintf("!%d", c)))
	}
	if n := s + mo + u; n > 0 {
		parts = append(parts, sYellow.Render(fmt.Sprintf("●%d", n)))
	}
	if st.Ahead > 0 {
		parts = append(parts, sGreen.Render(fmt.Sprintf("↑%d", st.Ahead)))
	}
	if st.Behind > 0 {
		if newUp > 0 {
			parts = append(parts, sNew.Render(fmt.Sprintf("↓%d new", st.Behind)))
		} else {
			parts = append(parts, sRed.Render(fmt.Sprintf("↓%d", st.Behind)))
		}
	}
	if st.Stashes > 0 {
		parts = append(parts, sAccent.Render(fmt.Sprintf("≡%d", st.Stashes)))
	}
	base := strings.Join(parts, "  ")
	if st.Branch != "" && st.Branch != "main" && st.Branch != "master" {
		rem := maxW - lipgloss.Width(base) - 4
		if rem >= 6 {
			br := st.Branch
			if lipgloss.Width(br) > rem {
				br = ansi.Truncate(br, rem, "…")
			}
			if base != "" {
				base += "  "
			}
			base += sCyan.Render("⎇ " + br)
		}
	}
	return base
}

func shouldShowBranches(branches map[string][]string) bool {
	if len(branches) == 0 {
		return false
	}
	if len(branches) > 1 {
		return true
	}
	for b := range branches {
		return b != "main" && b != "master"
	}
	return false
}

// packNames packs names with " · " into at most maxLines lines of width w,
// appending "· +N more" when additional names remain.
func packNames(names []string, w, maxLines int) []string {
	if len(names) == 0 || w < 8 || maxLines <= 0 {
		return nil
	}
	var lines []string
	cur := ""
	for i, name := range names {
		sep := ""
		if cur != "" {
			sep = " · "
		}
		cand := cur + sep + name
		lastLine := len(lines) == maxLines-1
		remAfter := len(names) - i - 1
		reserve := 0
		if lastLine && remAfter > 0 {
			reserve = len(fmt.Sprintf(" · +%d more", remAfter))
		}
		if lipgloss.Width(cand)+reserve <= w || (cur == "" && (!lastLine || remAfter == 0)) {
			cur = cand
			continue
		}
		if lastLine {
			more := fmt.Sprintf("+%d more", len(names)-i)
			if cur != "" {
				cur += " · " + more
			} else {
				cur = more
			}
			lines = append(lines, cur)
			return lines
		}
		lines = append(lines, cur)
		cur = name
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

// parseAgo turns "3 days ago" into a duration for sorting.
func parseAgo(s string) time.Duration {
	f := strings.Fields(s)
	if len(f) < 2 {
		return 1 << 62
	}
	var n int
	fmt.Sscanf(f[0], "%d", &n)
	unit := strings.TrimSuffix(strings.TrimSuffix(f[1], ","), "s")
	d := map[string]time.Duration{"second": time.Second, "minute": time.Minute, "hour": time.Hour, "day": 24 * time.Hour,
		"week": 7 * 24 * time.Hour, "month": 30 * 24 * time.Hour, "year": 365 * 24 * time.Hour}[unit]
	return time.Duration(n) * d
}

// wsHeaderSummary summarises the opened folder for the right side of the top bar.
func (m *model) wsHeaderSummary() string {
	sc, ok := m.scope()
	if !ok {
		return ""
	}
	att, loaded, total := m.wsSummary(sc.Path)
	var summary string
	switch {
	case loaded < total:
		summary = sDim.Render(fmt.Sprintf("checking %d of %d repos…", loaded, total))
	case att == 0:
		summary = sGreen.Render(fmt.Sprintf("all %d repos clean and in sync", total))
	default:
		summary = sYellow.Render(fmt.Sprintf("%d of %d repos need attention", att, total))
	}
	if ws := m.ws[sc.Path]; ws != nil && ws.fetched != nil {
		var newest time.Time
		never := 0
		for _, t := range ws.fetched {
			if t.IsZero() {
				never++
			} else if t.After(newest) {
				newest = t
			}
		}
		if !newest.IsZero() {
			summary += sDimmer.Render("  ·  fetched " + shortWhen(git.Ago(newest)))
		} else if never > 0 {
			summary += sDimmer.Render(fmt.Sprintf("  ·  %d never fetched", never))
		}
	}
	if rep := m.wsJobs[sc.Path]; rep != nil && len(rep.failures) > 0 {
		summary += sDimmer.Render("  ·  ") + sRed.Render(fmt.Sprintf("%d failed", len(rep.failures)))
	}
	return summary
}

// forAll runs fn on every repo in dir in parallel. Progress shows in the
// status line as each repo finishes. cleanOnly skips repos with changes.
func (m *model) forAll(dir, doing, done string, cleanOnly bool, fn func(ctx context.Context, repo string) error) tea.Cmd {
	return m.forAllNoted(dir, doing, done, cleanOnly, func(ctx context.Context, r string) (stepOut, error) {
		return stepOut{}, fn(ctx, r)
	})
}

// stepOut is what one repo of a workspace job reports besides its error: a
// note (what it did, or with errSkip why it was left alone) and the
// upstream commits a fetch brought in.
type stepOut struct {
	note  string
	newUp int
}

// skipBecause skips a repo with a reason shown in the job's result.
func skipBecause(why string) error { return fmt.Errorf("%w: %s", errSkip, why) }

// forAllNoted is forAll where each repo can report a note and new commits.
func (m *model) forAllNoted(dir, doing, done string, cleanOnly bool, fn func(ctx context.Context, repo string) (stepOut, error)) tea.Cmd {
	repos := m.wsRepos(dir)
	label := fmt.Sprintf("%s %d repo%s in %s", doing, len(repos), plural(len(repos)), filepath.Base(dir))
	return m.forReposNoted(dir, repos, label, doing, done, cleanOnly, fn)
}

// forReposNoted runs fn across an explicit list of repos in parallel as one
// tracked job with live progress, per-repo error recording, and partial-success
// reporting. dir may be "" when the repos are not tied to a workspace folder.
func (m *model) forReposNoted(dir string, repos []string, label, doing, done string, cleanOnly bool, fn func(ctx context.Context, repo string) (stepOut, error)) tea.Cmd {
	dirty := map[string]bool{}
	for _, r := range repos {
		rs := m.state(r)
		rs.jobErr = ""
		if rs.loaded && rs.st.Err == nil {
			dirty[r] = rs.st.Dirty()
		}
		if !cleanOnly || !dirty[r] {
			rs.busy = strings.ToLower(doing)
		}
	}
	j, spin := m.startJob(label, len(repos))
	j.dir = dir
	if dir != "" {
		if m.wsJobs == nil {
			m.wsJobs = map[string]*wsJobReport{}
		}
		m.wsJobs[dir] = &wsJobReport{label: doing, total: len(repos), running: true}
	}
	id := j.id
	ch := make(chan jobStep, len(repos)+1)
	sem := m.sem
	go func() {
		var wg sync.WaitGroup
		for _, r := range repos {
			if cleanOnly && dirty[r] {
				ch <- jobStep{id: id, repo: r, skipped: true, note: "has local changes", ch: ch}
				continue
			}
			wg.Add(1)
			go func(r string) {
				defer wg.Done()
				runOne := func() (stepOut, error) {
					sem <- struct{}{}
					defer func() { <-sem }()
					ctx := context.Background()
					if cleanOnly {
						if st := git.GetStatus(ctx, r); st.Err == nil && st.Dirty() {
							return stepOut{}, skipBecause("has local changes")
						}
					}
					return fn(ctx, r)
				}
				out, err := runOne()
				step := jobStep{id: id, repo: r, err: err, skipped: errors.Is(err, errSkip), note: out.note, newUp: out.newUp, ch: ch}
				if why, ok := strings.CutPrefix(errString(err), errSkip.Error()+": "); step.skipped && ok {
					step.note = why
				}
				ch <- step
			}(r)
		}
		wg.Wait()
		ch <- jobStep{id: id, final: true, dir: dir, doneLabel: done, repos: repos}
	}()
	return tea.Batch(spin, func() tea.Msg { return <-ch })
}

type skipErr struct{}

func (skipErr) Error() string { return "skipped" }

var errSkip error = skipErr{}

// finishForAll ends a multi-repo job: the result goes to the status line and
// the folder's numbers refresh.
func (m *model) finishForAll(j *job, last jobStep) tea.Cmd {
	res := fmt.Sprintf("%s %d", last.doneLabel, j.done)
	if len(j.updated) > 0 {
		res += " · " + listSome(j.updated, 4)
	}
	if len(j.left) > 0 {
		res += " · left alone: " + listSome(j.left, 3)
	} else if j.skipped > 0 {
		res += fmt.Sprintf(" · skipped %d", j.skipped)
	}
	failedAt := 0
	if j.failed > 0 {
		if j.done > 0 {
			failedAt = len(res)
		}
		detail := formatFailures(j.failures, 2)
		if detail == "" {
			detail = j.err
		}
		res += fmt.Sprintf(" · %d failed (%s)", j.failed, detail)
	}
	if last.dir != "" {
		if m.wsJobs == nil {
			m.wsJobs = map[string]*wsJobReport{}
		}
		if len(j.failures) > 0 {
			m.wsJobs[last.dir] = &wsJobReport{
				label:    last.doneLabel,
				total:    j.total,
				done:     j.done,
				skipped:  j.skipped,
				running:  false,
				failures: append([]repoFailure(nil), j.failures...),
			}
		} else {
			delete(m.wsJobs, last.dir)
		}
	}
	cmds := []tea.Cmd{m.endJobResult(j.id, res, j.failed > 0, failedAt)}
	for _, repo := range last.repos {
		m.state(repo).busy = ""
		cmds = append(cmds, m.requestStatus(repo, true))
		if (m.mode == modeChanges || m.mode == modeLog) && m.inChanges(repo) {
			m.diffKey = ""
			cmds = append(cmds, m.requestGitInfo(repo))
		}
	}
	if last.dir != "" {
		delete(m.ws, last.dir)
		cmds = append(cmds, m.requestWorkspace(last.dir))
	}
	return tea.Batch(cmds...)
}

// openMultiChanges opens one changes view over every repo in dir with changes.
func (m *model) openMultiChanges(dir, name string) tea.Cmd {
	var dirty []string
	unloaded := 0
	for _, r := range m.wsRepos(dir) {
		rs := m.states[r]
		if rs == nil || !rs.loaded {
			unloaded++
			continue
		}
		if rs.st.Dirty() {
			dirty = append(dirty, r)
		}
	}
	if len(dirty) == 0 {
		if unloaded > 0 {
			m.flash = fmt.Sprintf("still checking %d repo%s in %s…", unloaded, plural(unloaded), filepath.Base(dir))
			return m.requestWorkspace(dir)
		}
		m.flash = "no repo in " + filepath.Base(dir) + " has changes"
		return nil
	}
	if len(dirty) == 1 {
		return m.openChanges(dirty[0])
	}
	m.mode = modeChanges
	m.focusDiff = m.hideSide
	m.changesPreview = false
	m.dsel = -1
	m.ccur, m.coff, m.dscroll, m.dcur = 0, 0, 0, 0
	m.diff, m.diffKey, m.dv, m.dd, m.dfiles, m.selKey = nil, "", nil, nil, nil, ""
	m.rows = nil
	m.repo, m.repos, m.multiRoot = dirty[0], dirty, name
	m.buildRows()
	var cmds []tea.Cmd
	for _, r := range dirty {
		cmds = append(cmds, m.requestStatus(r, true))
	}
	return tea.Batch(append(cmds, m.requestDiff())...)
}

// joinEnds places left and right at the two ends of a line of width w.
func joinEnds(left, right string, w int) string {
	gap := w - visibleWidth(left) - visibleWidth(right) - 1
	if gap < 2 {
		return fit(left, w)
	}
	return left + strings.Repeat(" ", gap) + right + " "
}

// listSome joins the first n items and counts the rest.
func listSome(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:n], ", ") + fmt.Sprintf(" +%d more", len(items)-n)
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
