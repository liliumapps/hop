package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

// A folder of repos (a workspace) gets a dashboard: aligned columns in the
// list, a summary in the preview, and folder-wide commands.

const wsMaxRepos = 40 // repos summarised per folder

// wsInfo is the per-folder summary: each repo's latest commit and fetch time.
type wsInfo struct {
	loading bool
	latest  map[string]git.Commit
	fetched map[string]time.Time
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

// wsPreview describes a folder: repos needing attention, branches in use,
// and recent commits across its repos.
func (m *model) wsPreview(p place.Place, w int, add, section func(string)) {
	repos := m.wsRepos(p.Path)
	rel := func(r string) string {
		s, _ := filepath.Rel(p.Path, r)
		return filepath.ToSlash(s)
	}
	nameW := 12
	for _, r := range repos {
		nameW = max(nameW, len(rel(r)))
	}
	nameW = min(nameW, w/2)

	var attention []string
	branches := map[string]int{}
	for _, r := range repos {
		rs := m.states[r]
		if rs == nil || !rs.loaded || rs.st.Err != nil {
			continue
		}
		branches[rs.st.Branch]++
		if why := needsAttention(rs.st); why != "" {
			attention = append(attention, "  "+fit(rel(r), nameW)+"  "+sYellow.Render(why))
		}
	}
	add(sDim.Render(fmt.Sprintf("%d repos", len(repos))))
	if len(attention) > 0 {
		section("Needs attention")
		for i, a := range attention {
			if i == previewRepos {
				add(sDim.Render(fmt.Sprintf("  … %d more   tab shows only these", len(attention)-i)))
				break
			}
			add(a)
		}
	} else if len(branches) > 0 {
		add(sGreen.Render("all clean and in sync"))
	}
	if len(branches) > 0 {
		section("Branches")
		type bc struct {
			b string
			n int
		}
		var list []bc
		for b, n := range branches {
			list = append(list, bc{b, n})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].n > list[j].n || list[i].n == list[j].n && list[i].b < list[j].b })
		var parts []string
		for _, x := range list {
			parts = append(parts, sCyan.Render(x.b)+sDim.Render(fmt.Sprintf(" ×%d", x.n)))
		}
		add("  " + strings.Join(parts, "   "))
	}
	if ws := m.ws[p.Path]; ws != nil && len(ws.latest) > 0 {
		type rc struct {
			repo string
			c    git.Commit
			at   time.Duration
		}
		var list []rc
		for r, c := range ws.latest {
			list = append(list, rc{r, c, parseAgo(c.When)})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].at < list[j].at })
		section("Recent activity")
		for i, x := range list {
			if i == 5 {
				break
			}
			when := shortWhen(x.c.When)
			room := max(4, w-2-nameW-2-8-len(when)-2)
			add("  " + fit(rel(x.repo), nameW) + "  " + sOrange.Render(fit(x.c.Hash, 8)) + fit(x.c.Subject, room) + "  " + sDim.Render(when))
		}
	}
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

// wsStatusLine summarises the opened folder in full screen.
func (m *model) wsStatusLine() string {
	sc, ok := m.scope()
	if !ok {
		return ""
	}
	att, loaded, total := m.wsSummary(sc.Path)
	left := " " + sAccent.Render(sc.Name) + "  "
	switch {
	case loaded < total:
		left += sDim.Render(fmt.Sprintf("checking %d of %d repos…", loaded, total))
	case att == 0:
		left += sGreen.Render(fmt.Sprintf("all %d repos clean and in sync", total))
	default:
		left += sYellow.Render(fmt.Sprintf("%d of %d repos need attention", att, total))
	}
	right := ""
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
			right = "fetched " + git.Ago(newest)
		}
		if never > 0 {
			right += fmt.Sprintf(" (%d never)", never)
		}
	}
	switch jl := m.jobLine(); {
	case jl != "":
		right = jl
	case m.flash != "":
		right = sYellow.Render(m.flash)
	default:
		right = sDimmer.Render(right)
	}
	return joinEnds(left, right, m.width)
}

// workspaceCommands are the folder-wide commands.
func (m *model) workspaceCommands() []command {
	p, ok := m.wsDir()
	if !ok {
		return nil
	}
	dir, name := p.Path, p.Name
	repos := m.wsRepos(dir)
	if len(repos) == 0 {
		return nil
	}
	return []command{
		{cat: "Workspace", name: fmt.Sprintf("Changes across all repos in %s", name), suggest: len(m.scopes) > 0, run: func(m *model) (tea.Model, tea.Cmd) {
			return m, m.openMultiChanges(dir, name)
		}},
		{cat: "Workspace", name: fmt.Sprintf("Fetch all %d repos", len(repos)), run: func(m *model) (tea.Model, tea.Cmd) {
			return m, m.forAll(dir, "Fetching", "fetched", false, git.Fetch)
		}},
		{cat: "Workspace", name: "Pull all (fast-forward, skips repos with changes)…", warn: true,
			run: guarded(fmt.Sprintf("Pull every clean repo in %s (fast-forward only)?", name), func(m *model) (tea.Model, tea.Cmd) {
				return m, m.forAll(dir, "Pulling", "pulled", true, git.Pull)
			})},
		{cat: "Workspace", name: "Pull all with rebase (skips repos with changes)…", warn: true,
			run: guarded(fmt.Sprintf("Pull every clean repo in %s with rebase? Conflicts are aborted and reported.", name), func(m *model) (tea.Model, tea.Cmd) {
				return m, m.forAll(dir, "Pulling with rebase", "rebased", true, git.PullRebase)
			})},
		{cat: "Workspace", name: "Switch all to branch…", warn: true, run: func(m *model) (tea.Model, tea.Cmd) {
			m.ask("Switch every clean repo in "+name+" that has this branch", "enter switch · esc cancel", "", func(m *model, b string) (tea.Model, tea.Cmd) {
				return m, m.forAll(dir, "Switching to "+b+":", "switched to "+b, true, func(ctx context.Context, r string) error {
					for _, have := range git.Branches(ctx, r) {
						if have == b {
							return git.Switch(ctx, r, b, false)
						}
					}
					return errSkip
				})
			})
			return m, nil
		}},
		{cat: "Copy", name: "Copy repo list", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.copy(strings.Join(repos, "\n")) }},
		{cat: "Open", name: "Open " + name + " in editor", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.edit(dir, "", 0) }},
	}
}

// forAll runs fn on every repo in dir in parallel. Progress shows in the
// status line as each repo finishes. cleanOnly skips repos with changes.
func (m *model) forAll(dir, doing, done string, cleanOnly bool, fn func(ctx context.Context, repo string) error) tea.Cmd {
	repos := m.wsRepos(dir)
	dirty := map[string]bool{}
	for _, r := range repos {
		if rs := m.states[r]; rs != nil && rs.loaded {
			dirty[r] = rs.st.Dirty()
		}
		if !cleanOnly || !dirty[r] {
			m.state(r).busy = strings.ToLower(doing)
		}
	}
	j, spin := m.startJob(fmt.Sprintf("%s %d repo%s in %s", doing, len(repos), plural(len(repos)), filepath.Base(dir)), len(repos))
	id := j.id
	ch := make(chan jobStep, len(repos)+1)
	sem := m.sem
	go func() {
		var wg sync.WaitGroup
		for _, r := range repos {
			if cleanOnly && dirty[r] {
				ch <- jobStep{id: id, repo: r, skipped: true, ch: ch}
				continue
			}
			wg.Add(1)
			go func(r string) {
				defer wg.Done()
				sem <- struct{}{}
				err := fn(context.Background(), r)
				<-sem
				ch <- jobStep{id: id, repo: r, err: err, skipped: errors.Is(err, errSkip), ch: ch}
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
	if j.skipped > 0 {
		res += fmt.Sprintf(" · skipped %d", j.skipped)
	}
	if j.failed > 0 {
		res += fmt.Sprintf(" · %d failed (%s)", j.failed, j.err)
	}
	delete(m.ws, last.dir)
	cmds := []tea.Cmd{m.endJob(j.id, res, j.failed > 0)}
	for _, repo := range last.repos {
		m.state(repo).busy = ""
		cmds = append(cmds, m.requestStatus(repo, true))
	}
	return tea.Batch(append(cmds, m.requestWorkspace(last.dir))...)
}

// openMultiChanges opens one changes view over every repo in dir with changes.
func (m *model) openMultiChanges(dir, name string) tea.Cmd {
	var dirty []string
	for _, r := range m.wsRepos(dir) {
		if rs := m.states[r]; rs != nil && rs.loaded && rs.st.Dirty() {
			dirty = append(dirty, r)
		}
	}
	if len(dirty) == 0 {
		m.flash = "no repo in " + filepath.Base(dir) + " has changes"
		return nil
	}
	if len(dirty) == 1 {
		return m.openChanges(dirty[0])
	}
	m.ccur, m.coff, m.dscroll, m.dcur = 0, 0, 0, 0
	m.diff, m.diffKey, m.dv, m.dd, m.dfiles, m.selKey = nil, "", nil, nil, nil, ""
	m.rows = nil
	m.repo, m.repos, m.multiRoot = dirty[0], dirty, name
	m.buildRows()
	cmds := []tea.Cmd{tea.EnterAltScreen, tea.EnableMouseCellMotion}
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
