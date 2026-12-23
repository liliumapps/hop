package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
	"github.com/liliumapps/hop/internal/rank"
)

// The Places list: one row per workspace, and one per repo that is in none,
// last used first. Opening a workspace lists its repos the same way. Typing
// finds both, best match first.

// loadAllMax is the number of repos up to which every status is loaded.
const loadAllMax = 400

// listRow is a display row: a place (index into m.items).
type listRow struct {
	item int
	path bool // say where the place is
}

func (m *model) filtering() bool { return strings.TrimSpace(m.input.Value()) != "" }

// rebuild recomputes the list and keeps the selected place selected.
func (m *model) rebuild() {
	keep := ""
	if p, ok := m.selected(); ok {
		keep = p.Path
	}
	var found []place.Place
	if words := strings.Fields(m.input.Value()); len(words) > 0 {
		found = m.search(words)
	} else {
		found = m.overview()
	}
	m.total = len(found)
	m.items, m.lrows = m.items[:0], m.lrows[:0]
	for i, p := range found[:min(len(found), m.limit())] {
		m.items = append(m.items, p)
		m.lrows = append(m.lrows, listRow{item: i, path: true})
	}
	m.toStart()
	for i, p := range m.items {
		if p.Path == keep {
			m.cur = i
			break
		}
	}
	m.keepListInView()
}

// inScope returns whether a place is inside the opened folder.
func (m *model) inScope() func(place.Place) bool {
	sc, ok := m.scope()
	if !ok {
		return func(place.Place) bool { return true }
	}
	repos := map[string]bool{}
	for _, r := range m.wsRepos(sc.Path) {
		repos[r] = true
	}
	return func(p place.Place) bool {
		if p.Kind == place.Group {
			return p.Path != sc.Path && place.Within(p.Path, sc.Path)
		}
		return repos[place.RepoOf(p)]
	}
}

// search ranks what matches words, workspaces and repos alike.
func (m *model) search(words []string) []place.Place {
	opt := rank.Options{Usage: m.env.Usage, Now: time.Now().Unix(), Fuzzy: true, Cwd: m.env.Cwd, Here: m.env.Current, Pins: m.pins.Set()}
	if sc, ok := m.scope(); ok { // nearest to the opened folder first
		opt.Here, opt.Cwd = &sc, sc.Folder()
	}
	in := m.inScope()
	var places, out []place.Place
	for _, p := range m.ix.Places {
		if in(p) {
			places = append(places, p)
		}
	}
	for _, c := range rank.Rank(places, words, opt) {
		if m.include(c.Place) {
			out = append(out, c.Place)
		}
	}
	return out
}

// overview is the list without a filter: pinned places, then by last use.
// Repos in a workspace stay behind its row, except pinned ones and when only
// changed repos are shown.
func (m *model) overview() []place.Place {
	in := m.inScope()
	var pinned, out []place.Place
	for _, p := range m.ix.Places {
		switch {
		case !in(p) || !m.include(p):
		case m.pinned(p.Path):
			pinned = append(pinned, p)
		case p.Kind == place.Unit: // packages show once you search
		case p.Kind == place.Repo && !m.dirtyOnly && m.behindRow(p, in):
		default:
			out = append(out, p)
		}
	}
	last := m.ix.LastUsed(m.env.Usage)
	place.SortByUse(pinned, last)
	place.SortByUse(out, last)
	return append(pinned, out...)
}

// behindRow reports whether repo p is found by opening its workspace's row.
func (m *model) behindRow(p place.Place, in func(place.Place) bool) bool {
	ws, ok := m.ix.Get(p.Parent)
	return ok && in(ws)
}

// toStart selects where the list starts: the current place or the workspace it
// is in, else the first row.
func (m *model) toStart() {
	m.cur, m.loff = 0, 0
	if m.filtering() {
		return
	}
	if c := m.env.Current; c != nil {
		at := []string{c.Path, place.RepoOf(*c)}
		if r, ok := m.ix.Get(place.RepoOf(*c)); ok {
			at = append(at, r.Parent)
		}
	find:
		for _, path := range at {
			for i, p := range m.items {
				if p.Path == path && !m.pinned(path) {
					m.cur = i
					break find
				}
			}
		}
	}
	m.keepListInView()
}

// regroup lays the changed-only list out again once a status is in.
func (m *model) regroup() {
	if m.dirtyOnly {
		m.rebuild()
	}
}

// dropRepo takes a deleted repo off the list and out of the saved index. The
// cursor stays where it was when the selected place goes with it.
func (m *model) dropRepo(dir string) {
	if !m.inChanges(dir) { // an open changes view still shows the error
		delete(m.states, dir) // read again if a scan finds the repo later
	}
	delete(m.previews, dir)
	for _, w := range m.ws {
		delete(w.fetched, dir)
	}
	ix, ok := m.ix.WithoutRepo(dir)
	if !ok {
		return
	}
	m.ix = ix
	m.emit(plugins.Event{Name: "repo.removed", Repo: dir, OK: true})
	if m.env.SaveIndex != nil {
		m.env.SaveIndex(ix)
	}
	was, _ := m.selected()
	cur, y := m.cur, m.rowOf(m.cur)-m.loff
	m.rebuild()
	if !m.moved {
		m.toStart()
		return
	}
	if p, _ := m.selected(); p.Path != was.Path {
		m.cur = max(0, min(cur, len(m.items)-1))
	}
	m.loff = m.rowOf(m.cur) - y
	m.keepListInView()
}

func (m *model) include(p place.Place) bool {
	if !m.dirtyOnly {
		return true
	}
	if p.Kind == place.Group {
		return false
	}
	rs := m.states[place.RepoOf(p)]
	return rs == nil || !rs.loaded || rs.st.Dirty() || rs.st.Ahead > 0 || rs.st.Behind > 0
}

func (m *model) selected() (place.Place, bool) {
	if m.cur < 0 || m.cur >= len(m.items) {
		return place.Place{}, false
	}
	return m.items[m.cur], true
}

// rowOf is the display row of item i.
func (m *model) rowOf(i int) int {
	for r, lr := range m.lrows {
		if lr.item == i {
			return r
		}
	}
	return 0
}

// keepListInView scrolls the list so the cursor is visible.
func (m *model) keepListInView() {
	h := m.bodyHeight()
	row := m.rowOf(m.cur)
	if row < m.loff {
		m.loff = row
	}
	if row >= m.loff+h {
		m.loff = row - h + 1
	}
	m.loff = max(0, min(m.loff, max(0, len(m.lrows)-h)))
}

// visiblePlaces are the places on screen.
func (m *model) visiblePlaces() []place.Place {
	var out []place.Place
	for i := m.loff; i < min(len(m.lrows), m.loff+m.bodyHeight()); i++ {
		out = append(out, m.items[m.lrows[i].item])
	}
	return out
}

// badgeCmds loads git state for the rows on screen, or for every repo when
// the list is grouped or filtered by it.
func (m *model) badgeCmds() tea.Cmd {
	var cmds []tea.Cmd
	var repos []string
	for _, p := range m.ix.Places {
		if p.Kind == place.Repo {
			repos = append(repos, p.Path)
		}
	}
	if m.dirtyOnly || len(repos) <= loadAllMax {
		for _, r := range repos {
			cmds = append(cmds, m.requestStatus(r, false))
		}
	}
	for _, p := range m.visiblePlaces() {
		if p.Kind == place.Group {
			if len(repos) > loadAllMax {
				for _, r := range m.wsRepos(p.Path) {
					cmds = append(cmds, m.requestStatus(r, false))
				}
			}
			continue
		}
		cmds = append(cmds, m.requestStatus(place.RepoOf(p), false))
	}
	return tea.Batch(cmds...)
}

// ---- drawing ----

// defaultBranch reports whether b is where a repo normally sits, which is not
// worth noticing.
func defaultBranch(b string) bool {
	switch b {
	case "main", "master", "mainline", "trunk", "develop":
		return true
	}
	return false
}

// stateDot is the dot before a place: none when clean, yellow with changes,
// red with conflicts or errors.
func (m *model) stateDot(p place.Place) seg {
	if p.Kind == place.Unit {
		return seg{"◦", sDimmer}
	}
	rs := m.states[place.RepoOf(p)]
	switch {
	case rs == nil || !rs.loaded:
		return seg{"·", sDimmer}
	case rs.st.Err != nil || rs.st.Conflicted():
		return seg{"●", sRed}
	case rs.st.Dirty():
		return seg{"●", sYellow}
	}
	return seg{" ", plain}
}

// stateSegs says what a repo needs: "3 changed ↑2 ↓4 new", or "3 ↑2 ↓4 new"
// without words.
func (m *model) stateSegs(rs *repoState, words bool) []seg {
	if rs == nil || (!rs.loaded && rs.busy == "" && rs.jobErr == "") {
		return nil
	}
	if rs.busy != "" {
		return []seg{{progressive(rs.busy) + "…", sYellow}}
	}
	if rs.jobErr != "" {
		return []seg{{"✗ " + rs.jobErr, sRed}}
	}
	st := rs.st
	if st.Err != nil {
		return []seg{{"git error", sRed}}
	}
	var out []seg
	add := func(text string, s lipgloss.Style) {
		if len(out) > 0 {
			text = " " + text
		}
		out = append(out, seg{text, s})
	}
	_, _, _, conflicts := st.Counts()
	n := len(st.Files)
	switch {
	case conflicts > 0 && words:
		add(fmt.Sprintf("%d conflict%s", conflicts, plural(conflicts)), sRed)
	case conflicts > 0:
		add(fmt.Sprintf("!%d", conflicts), sRed)
	case n > 0 && words:
		add(fmt.Sprintf("%d changed", n), sYellow)
	case n > 0:
		add(fmt.Sprintf("%d", n), sYellow)
	}
	if st.Ahead > 0 {
		add(fmt.Sprintf("↑%d", st.Ahead), sGreen)
	}
	if st.Behind > 0 {
		if rs.newUp > 0 {
			add(fmt.Sprintf("↓%d new", st.Behind), sNew)
		} else {
			add(fmt.Sprintf("↓%d", st.Behind), sCyan)
		}
	}
	if st.Stashes > 0 {
		add(fmt.Sprintf("≡%d", st.Stashes), sDim)
	}
	return out
}

func segsWidth(ss []seg) int {
	w := 0
	for _, s := range ss {
		w += lipgloss.Width(s.text)
	}
	return w
}

// padSegs pads or cuts segments to exactly w cells.
func padSegs(ss []seg, w int) []seg {
	var out []seg
	left := w
	for _, s := range ss {
		if sw := lipgloss.Width(s.text); sw > left {
			s.text = fit(s.text, left)
		}
		left -= lipgloss.Width(s.text)
		out = append(out, s)
		if left <= 0 {
			return out
		}
	}
	return append(out, seg{strings.Repeat(" ", left), plain})
}

// colGap is the space between the columns.
const colGap = 3

// stateMax fits "12 ↑1 ↓3 ≡2"; a rare longer state should not widen every row.
const stateMax = 12

// listCols are the widths of the list's columns, the same on every row so
// scrolling does not shift them.
type listCols struct{ name, state, more, age int }

func (m *model) columns(w int) listCols {
	c := listCols{name: 12, state: 6, age: 4}
	for _, lr := range m.lrows {
		p := m.items[lr.item]
		c.name = max(c.name, lipgloss.Width(m.placeLabel(p)))
		if p.Kind == place.Group {
			c.state = max(c.state, segsWidth(m.wsState(p.Path).segs()))
			continue
		}
		if rs := m.states[place.RepoOf(p)]; rs != nil && rs.loaded {
			if rs.busy == "" && rs.jobErr == "" {
				c.state = max(c.state, segsWidth(m.stateSegs(rs, rs.st.Conflicted())))
			}
		}
	}
	c.name = min(c.name, max(14, w*42/100))
	if w < 56 {
		c.age = 0
	}
	room := w - 4 - c.name - colGap - c.age - 2
	c.state = max(1, min(c.state, stateMax, room-colGap))
	c.more = max(0, room-c.state-colGap)
	return c
}

// oddBranch is the branch when it is worth noticing: not the usual one.
func oddBranch(st git.Status) string {
	if st.Err != nil || (!st.Detached && defaultBranch(st.Branch)) {
		return ""
	}
	return branchLabel(st)
}

// whereLabel says where a place is: the workspace its repo is in, else the
// folder. In an opened workspace it is what tells repos with the same name
// apart, else nothing.
func (m *model) whereLabel(p place.Place) string {
	if p.Kind == place.Group {
		return ""
	}
	repo := place.RepoOf(p)
	if sc, ok := m.scope(); ok {
		same := 0
		for _, q := range m.items {
			if q.Name == p.Name {
				same++
			}
		}
		if rel, err := filepath.Rel(sc.Top(), filepath.Dir(repo)); err == nil && rel != "." && (same > 1 || sc.Dir != "") {
			return filepath.ToSlash(rel)
		}
		return ""
	}
	if r, ok := m.ix.Get(repo); ok {
		if ws, ok := m.ix.Get(r.Parent); ok {
			return ws.Name
		}
	}
	if m.filtering() {
		return tildify(filepath.Dir(repo))
	}
	return filepath.Base(filepath.Dir(repo))
}

func branchLabel(st git.Status) string {
	if st.Detached {
		return "@" + st.Branch
	}
	return st.Branch
}

func (m *model) placeLabel(p place.Place) string {
	name := p.Name
	if m.isHere(p) {
		name += " · here"
	}
	return name
}

// isHere reports whether p is the current place, or the workspace row that
// stands for it.
func (m *model) isHere(p place.Place) bool {
	c := m.env.Current
	if c == nil || p.Path == c.Path {
		return c != nil
	}
	if p.Kind != place.Group || m.filtering() {
		return false
	}
	r, ok := m.ix.Get(place.RepoOf(*c))
	return ok && r.Parent == p.Path
}

func (m *model) listBody(w, h int) []string {
	switch {
	case len(m.ix.Places) == 0 && m.scanning:
		return []string{"", sDim.Render("  Looking for repos…")}
	case len(m.ix.Places) == 0:
		return []string{"", sText.Render("  No repos yet"), "",
			sDim.Render("  cd into a repo and hop learns the folder around it,"),
			sDim.Render("  or set roots in the settings (^k, Edit hop settings).")}
	case len(m.items) == 0 && m.filtering():
		return []string{"", sText.Render("  Nothing matches “" + strings.TrimSpace(m.input.Value()) + "”"), "",
			sDim.Render("  esc clears the filter, ^r scans for new repos")}
	case len(m.items) == 0 && m.dirtyOnly:
		return []string{"", "  " + sGreen.Render("✓") + sText.Render(" Every repo is clean and in sync"), "", sDim.Render("  tab shows them all")}
	case len(m.items) == 0:
		return []string{"", sDim.Render("  No repos in this folder")}
	}
	cols := m.columns(w)
	out := make([]string, 0, h)
	for i := m.loff; i < len(m.lrows) && len(out) < h; i++ {
		lr := m.lrows[i]
		if m.items[lr.item].Kind == place.Group {
			out = append(out, m.wsRow(lr, cols, w))
		} else {
			out = append(out, m.placeRow(lr, cols, w))
		}
	}
	return out
}

func (m *model) placeRow(lr listRow, c listCols, w int) string {
	p := m.items[lr.item]
	sel := lr.item == m.cur
	rs := m.states[place.RepoOf(p)]
	name := sText
	if rs != nil && rs.loaded && rs.st.Err == nil && needsAttention(rs.st) == "" {
		name = sDim // nothing going on: step back
	}
	gap := seg{strings.Repeat(" ", colGap), plain}
	segs := []seg{rowCursor(sel, true), m.stateDot(p), m.pinMark(p)}
	segs = append(segs, padSegs([]seg{{m.placeLabel(p), name}}, c.name)...)
	segs = append(segs, gap)
	state := m.stateSegs(rs, rs != nil && rs.st.Conflicted())
	// A long state (many counts, a job's error) pushes what follows aside.
	all := c.state + colGap + c.more
	stateW := min(all, max(c.state, segsWidth(state)))
	segs = append(segs, padSegs(state, stateW)...)
	if room := all - stateW - colGap; room > 0 {
		// An unusual branch, then where it is.
		var more []seg
		left := room
		if rs != nil && rs.loaded {
			if b := oddBranch(rs.st); b != "" {
				b = fit(b, min(lipgloss.Width(b), left))
				more = append(more, seg{b, sCyan}, seg{"  ", plain})
				left -= lipgloss.Width(b) + 2
			}
		}
		if lr.path && left >= 8 {
			// A path: its end says most.
			more = append(more, seg{tail(m.whereLabel(p), left), sDimmer})
		}
		segs = append(segs, gap)
		segs = append(segs, padSegs(more, room)...)
	} else {
		segs = append(segs, seg{strings.Repeat(" ", all-stateW), plain})
	}
	if c.age > 0 {
		age := ""
		if rs != nil && rs.loaded && !rs.st.Touched.IsZero() {
			age = shortAge(rs.st.Touched)
		}
		segs = append(segs, seg{fmt.Sprintf(" %*s ", c.age, age), sDimmer})
	}
	return line(w, sel, segs...)
}

// pinMark is the cell between the dot and the name.
func (m *model) pinMark(p place.Place) seg {
	if m.pinned(p.Path) {
		return seg{"★", sAccent}
	}
	return seg{" ", plain}
}

// wsState sums up the repos of a workspace.
type wsState struct {
	repos, changed, conflicts, failed, incoming int
	touched                                     time.Time
}

func (m *model) wsState(path string) wsState {
	var s wsState
	for _, r := range m.wsRepos(path) {
		s.repos++
		rs := m.states[r]
		switch {
		case rs == nil || !rs.loaded:
			continue
		case rs.jobErr != "" || rs.st.Err != nil:
			s.failed++
		case rs.st.Conflicted():
			s.conflicts++
		case rs.st.Dirty():
			s.changed++
		}
		s.incoming += rs.newUp
		if rs.st.Touched.After(s.touched) {
			s.touched = rs.st.Touched
		}
	}
	return s
}

// segs says the most pressing thing about a workspace.
func (s wsState) segs() []seg {
	switch {
	case s.conflicts > 0:
		return []seg{{fmt.Sprintf("%d conflict%s", s.conflicts, plural(s.conflicts)), sRed}}
	case s.failed > 0:
		return []seg{{fmt.Sprintf("%d failed", s.failed), sRed}}
	case s.changed > 0:
		return []seg{{fmt.Sprintf("%d changed", s.changed), sYellow}}
	case s.incoming > 0:
		return []seg{{fmt.Sprintf("↓%d new", s.incoming), sNew}}
	}
	return nil
}

// wsRow is a workspace: what its repos need, how many there are, and the last
// commit or edit in any of them.
func (m *model) wsRow(lr listRow, c listCols, w int) string {
	p := m.items[lr.item]
	sel := lr.item == m.cur
	s := m.wsState(p.Path)
	dot := seg{"▸", sDimmer}
	switch {
	case s.conflicts > 0 || s.failed > 0:
		dot.style = sRed
	case s.changed > 0:
		dot.style = sYellow
	}
	gap := seg{strings.Repeat(" ", colGap), plain}
	segs := []seg{rowCursor(sel, true), dot, m.pinMark(p)}
	segs = append(segs, padSegs([]seg{{m.placeLabel(p), sText.Bold(true)}}, c.name)...)
	segs = append(segs, gap)
	segs = append(segs, padSegs(s.segs(), c.state)...)
	if c.more > 0 {
		segs = append(segs, gap)
		segs = append(segs, padSegs([]seg{{fmt.Sprintf("%d repo%s", s.repos, plural(s.repos)), sDimmer}}, c.more)...)
	}
	if left := colGap; c.more == 0 {
		segs = append(segs, seg{strings.Repeat(" ", left), plain})
	}
	if c.age > 0 {
		age := ""
		if !s.touched.IsZero() {
			age = shortAge(s.touched)
		}
		segs = append(segs, seg{fmt.Sprintf(" %*s ", c.age, age), sDimmer})
	}
	return line(w, sel, segs...)
}

// shortAge is how long ago t was: "5m", "3h", "2d", "6w".
func shortAge(t time.Time) string {
	if s := shortWhen(git.Ago(t)); s != "just now" {
		return s
	}
	return "now"
}

// listCount is the header's count.
func (m *model) listCount() string {
	var s string
	switch {
	case m.filtering():
		s = fmt.Sprintf("%d match", m.total)
		if m.total != 1 {
			s += "es"
		}
	case m.dirtyOnly:
		s = fmt.Sprintf("%d repo%s", m.total, plural(m.total))
	default:
		repos, in := 0, m.inScope()
		for _, p := range m.ix.Places {
			if p.Kind == place.Repo && in(p) {
				repos++
			}
		}
		s = fmt.Sprintf("%d repo%s", repos, plural(repos))
		if m.total != repos {
			s = fmt.Sprintf("%d place%s · ", m.total, plural(m.total)) + s
		}
	}
	if m.dirtyOnly {
		s += " with changes"
	}
	if m.scanning {
		s += "  scanning…"
	}
	return s
}
