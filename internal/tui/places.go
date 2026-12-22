package tui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
	"github.com/liliumapps/hop/internal/rank"
)

// The Places list. Without a filter it is grouped: pinned places, repos that
// need attention, then every folder with its repos. Typing turns it into one
// flat list, best match first.

const (
	attentionCap = 8   // repos listed under NEEDS ATTENTION
	loadAllMax   = 400 // up to this many repos, every status is loaded

	recent = 14 * 24 * time.Hour // local work older than this no longer needs attention
)

// listRow is a display row: a place (index into m.items), a heading, or a gap.
type listRow struct {
	item  int // -1 for headings and gaps
	title string
	count int
	group bool   // a folder heading its repos
	path  bool   // show the folder the place is in
	bare  bool   // folder row with nothing below it
	base  string // folder row: name it from here, as it stands for the folders above it too
}

func (m *model) filtering() bool { return strings.TrimSpace(m.input.Value()) != "" }

// rebuild recomputes the list and keeps the selected place selected.
func (m *model) rebuild() {
	keep := ""
	if p, ok := m.selected(); ok {
		keep = p.Path
	}
	words := strings.Fields(m.input.Value())
	opt := rank.Options{Usage: m.env.Usage, Now: time.Now().Unix(), Fuzzy: true, Cwd: m.env.Cwd, Pins: m.pins.Set()}
	here, root := "", ""
	if sc, ok := m.scope(); ok {
		opt.Here, opt.Cwd = &sc, sc.Path // nearest to the opened folder first
		root = sc.Path
	} else if c := m.env.Current; c != nil {
		opt.Here = c
		if len(words) == 0 {
			here = c.Path
		}
	}
	var places []place.Place
	for _, p := range m.ix.Places {
		if root != "" && (p.Path == root || !place.Within(p.Path, root)) {
			continue
		}
		// Packages show once you search; the list is about repos.
		if p.Kind == place.Unit && len(words) == 0 && p.Path != here && !m.pinned(p.Path) {
			continue
		}
		places = append(places, p)
	}
	var found []place.Place
	if p, ok := m.ix.Get(here); here != "" && ok && m.include(p) {
		found = append(found, p)
	}
	for _, c := range rank.Rank(places, words, opt) {
		if c.Place.Path != here && m.include(c.Place) {
			found = append(found, c.Place)
		}
	}
	m.total = len(found)
	m.items, m.lrows = m.items[:0], m.lrows[:0]
	if len(words) > 0 || m.dirtyOnly {
		for _, p := range found[:min(len(found), m.limit())] {
			m.addRow(p, true)
		}
	} else {
		m.groupPlaces(found[:min(len(found), m.limit())], root)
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

// toStart selects where the list starts: the current place, else the first
// repo, with the top of the list in view.
func (m *model) toStart() {
	m.cur, m.loff = 0, 0
	if m.filtering() {
		return
	}
	first := -1
	for i, p := range m.items {
		if c := m.env.Current; c != nil && p.Path == c.Path {
			first = i
			break
		}
		if first < 0 && p.Kind != place.Group {
			first = i
		}
	}
	m.cur = max(0, first)
	m.keepListInView()
}

func (m *model) addRow(p place.Place, path bool) {
	m.items = append(m.items, p)
	m.lrows = append(m.lrows, listRow{item: len(m.items) - 1, path: path})
}

func (m *model) heading(title string, count int) {
	if len(m.lrows) > 0 {
		m.lrows = append(m.lrows, listRow{item: -1})
	}
	m.lrows = append(m.lrows, listRow{item: -1, title: title, count: count})
}

// groupPlaces lays places out by section. Folders keep the order of their
// best ranked place, so what you use most stays near the top.
func (m *model) groupPlaces(places []place.Place, root string) {
	var pins, att, rest []place.Place
	for _, p := range places {
		switch {
		case m.pinned(p.Path):
			pins = append(pins, p)
		default:
			rest = append(rest, p)
		}
	}
	att, rest = m.takeAttention(rest)
	if len(pins) > 0 {
		m.heading("PINNED", len(pins))
		for _, p := range pins {
			m.addRow(p, true)
		}
	}
	if len(att) > 0 {
		m.heading("NEEDS ATTENTION", len(att))
		for _, p := range att {
			m.addRow(p, true)
		}
	}
	type folder struct {
		self    *place.Place
		members []place.Place
	}
	folders := map[string]*folder{}
	var order []string
	get := func(dir string) *folder {
		f := folders[dir]
		if f == nil {
			f = &folder{}
			folders[dir] = f
			order = append(order, dir)
		}
		return f
	}
	for _, p := range rest {
		if p.Kind == place.Group {
			p := p
			get(p.Path).self = &p
			continue
		}
		dir := filepath.Dir(p.Path)
		if p.Kind == place.Unit {
			dir = filepath.Dir(place.RepoOf(p))
		}
		f := get(dir)
		f.members = append(f.members, p)
	}
	gap := func() {
		if len(m.lrows) > 0 {
			m.lrows = append(m.lrows, listRow{item: -1})
		}
	}
	// Repos right in the opened folder come first, without a heading.
	if f := folders[root]; root != "" && f != nil {
		gap()
		for _, p := range f.members {
			m.addRow(p, false)
		}
	}
	// A folder whose only content is another folder is shown as one row, "ws/src/".
	base := map[string]string{}
	repos := map[string]int{}
	for _, dir := range order {
		if folders[dir].self != nil {
			repos[dir] = len(m.wsRepos(dir))
		}
	}
	merged := map[string]bool{}
	for _, dir := range order {
		if folders[dir].self == nil || len(folders[dir].members) > 0 || dir == root {
			continue
		}
		if c := m.env.Current; c != nil && c.Path == dir {
			continue
		}
		into := ""
		for _, sub := range order {
			if sub != dir && len(sub) > len(into) && repos[sub] > 0 && repos[sub] == repos[dir] && place.Within(sub, dir) {
				into = sub
			}
		}
		if into == "" {
			continue
		}
		merged[dir] = true
		if up := filepath.Dir(dir); base[into] == "" || len(up) < len(base[into]) {
			base[into] = up
		}
	}
	addFolder := func(dir string) {
		m.items = append(m.items, *folders[dir].self)
		m.lrows = append(m.lrows, listRow{item: len(m.items) - 1, group: true, base: base[dir]})
	}
	var bare []string // folders with nothing left to list below them
	for _, dir := range order {
		f := folders[dir]
		if dir == root || merged[dir] {
			continue
		}
		if f.self != nil && len(f.members) == 0 {
			bare = append(bare, dir)
			continue
		}
		gap()
		if f.self != nil {
			addFolder(dir)
		} else {
			m.lrows = append(m.lrows, listRow{item: -1, title: tildify(dir), group: true})
		}
		for _, p := range f.members {
			m.addRow(p, false)
		}
	}
	if len(bare) > 0 {
		m.heading("MORE FOLDERS", len(bare))
		for _, dir := range bare {
			addFolder(dir)
			m.lrows[len(m.lrows)-1].bare = true
		}
	}
	if len(m.lrows) > 0 && m.lrows[0].item < 0 && m.lrows[0].title == "" {
		m.lrows = m.lrows[1:]
	}
}

// takeAttention moves the repos that need attention out of places, most
// urgent first and at most attentionCap of them.
func (m *model) takeAttention(places []place.Place) (att, rest []place.Place) {
	now := time.Now()
	for _, p := range places {
		if p.Kind == place.Repo && m.urgency(p.Path, now) > 0 {
			att = append(att, p)
		}
	}
	sort.SliceStable(att, func(i, j int) bool {
		a, b := att[i].Path, att[j].Path
		if ua, ub := m.urgency(a, now), m.urgency(b, now); ua != ub {
			return ua > ub
		}
		return m.states[a].st.Touched.After(m.states[b].st.Touched)
	})
	att = att[:min(len(att), attentionCap)]
	taken := map[string]bool{}
	for _, p := range att {
		taken[p.Path] = true
	}
	for _, p := range places {
		if !taken[p.Path] {
			rest = append(rest, p)
		}
	}
	return att, rest
}

// urgency ranks why a repo needs attention: conflicts and failed jobs, then new
// upstream commits, then recent local work. 0 is nothing to do now.
func (m *model) urgency(repo string, now time.Time) int {
	rs := m.states[repo]
	if rs == nil || !rs.loaded {
		return 0
	}
	switch {
	case rs.jobErr != "" || (rs.st.Conflicted() && now.Sub(rs.st.Touched) < recent):
		return 3
	case rs.newUp > 0:
		return 2
	case rs.st.Err != nil: // often just a folder that is gone: after the rest
		return 1
	case (rs.st.Dirty() || rs.st.Ahead > 0) && now.Sub(rs.st.Touched) < recent:
		return 1
	}
	return 0
}

// regroup lays the list out again once statuses are in. The selected row
// stays where it is on screen, or on top while nothing was selected yet.
func (m *model) regroup() {
	if m.dirtyOnly {
		m.rebuild()
		return
	}
	if m.filtering() {
		return
	}
	for _, p := range m.ix.Places {
		if rs := m.states[p.Path]; rs != nil && rs.loading {
			return // more to come: lay out once
		}
	}
	y := m.rowOf(m.cur) - m.loff
	m.rebuild()
	if !m.moved {
		m.toStart()
	} else {
		m.loff = m.rowOf(m.cur) - y
	}
	m.keepListInView()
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

// keepListInView scrolls the list so the cursor, and the heading right above
// it, are visible.
func (m *model) keepListInView() {
	h := m.bodyHeight()
	row := m.rowOf(m.cur)
	top := row
	for top > 0 && m.lrows[top-1].item < 0 {
		top--
	}
	if top < m.loff {
		m.loff = top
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
		if it := m.lrows[i].item; it >= 0 {
			out = append(out, m.items[it])
		}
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
		if lr.item < 0 || lr.group {
			continue
		}
		p := m.items[lr.item]
		c.name = max(c.name, lipgloss.Width(m.placeLabel(p)))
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

// whereLabel is the folder a place is in. "src" says little, so the folder
// above it stands in.
func whereLabel(path string, full bool) string {
	dir := filepath.Dir(path)
	if full {
		return tildify(dir)
	}
	if b := filepath.Base(dir); b != "src" {
		return b
	}
	return filepath.Base(filepath.Dir(dir))
}

func branchLabel(st git.Status) string {
	if st.Detached {
		return "@" + st.Branch
	}
	return st.Branch
}

func (m *model) placeLabel(p place.Place) string {
	name := p.Name
	if m.env.Current != nil && p.Path == m.env.Current.Path {
		name += " · here"
	}
	return name
}

func (m *model) listBody(w, h int) []string {
	switch {
	case len(m.ix.Places) == 0 && m.scanning:
		return []string{"", sDim.Render("  Looking for repos…")}
	case len(m.ix.Places) == 0:
		return []string{"", sText.Render("  No repos yet"), "",
			sDim.Render("  cd into a repo and hop learns the folder around it,"),
			sDim.Render("  or add scan roots in the settings (^k, Edit hop settings).")}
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
		switch {
		case lr.item < 0 && lr.title == "":
			out = append(out, "")
		case lr.item < 0 && lr.group:
			out = append(out, fit("  "+sSection.Render(tail(lr.title, w-3)), w))
		case lr.item < 0:
			out = append(out, fit("  "+sSection.Render(lr.title)+sDimmer.Render(fmt.Sprintf("  %d", lr.count)), w))
		case lr.group || m.items[lr.item].Kind == place.Group:
			out = append(out, m.folderRow(lr, w))
		default:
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
	segs := []seg{rowCursor(sel, true), m.stateDot(p), {" ", plain}}
	segs = append(segs, padSegs([]seg{{m.placeLabel(p), name}}, c.name)...)
	segs = append(segs, gap)
	state := m.stateSegs(rs, rs != nil && rs.st.Conflicted())
	// A long state (many counts, a job's error) pushes what follows aside.
	all := c.state + colGap + c.more
	stateW := min(all, max(c.state, segsWidth(state)))
	segs = append(segs, padSegs(state, stateW)...)
	if room := all - stateW - colGap; room > 0 {
		// An unusual branch, then the folder when it is not in the heading.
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
			where := whereLabel(p.Path, m.filtering())
			if m.filtering() {
				where = tail(where, left) // a path: its end says most
			}
			more = append(more, seg{fit(where, left), sDimmer})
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

// folderRow is a folder: its name, where it is, and what its repos need.
func (m *model) folderRow(lr listRow, w int) string {
	p := m.items[lr.item]
	sel := lr.item == m.cur
	name, up := p.Name, filepath.Dir(p.Path)
	if lr.base != "" {
		up = lr.base
		if rel, err := filepath.Rel(up, p.Path); err == nil {
			name = filepath.ToSlash(rel)
		}
	}
	if sc, ok := m.scope(); ok {
		if rel, err := filepath.Rel(sc.Path, p.Path); err == nil {
			name = filepath.ToSlash(rel)
		}
	}
	changed, total := 0, 0
	for _, r := range m.wsRepos(p.Path) {
		total++
		if rs := m.states[r]; rs != nil && rs.loaded && rs.st.Dirty() {
			changed++
		}
	}
	right := []seg{{fmt.Sprintf("%d repo%s", total, plural(total)), sDimmer}}
	if total == 0 {
		right[0].text = "no repos"
	}
	if changed > 0 {
		right = append([]seg{{fmt.Sprintf("%d changed", changed), sDimmer}, {"  ·  ", sDimmer}}, right...)
	}
	head := sSection
	if lr.bare {
		head = sText
	}
	if sel {
		head = plain.Bold(true)
	}
	left := []seg{rowCursor(sel, true), {name + "/", head}}
	if lr.bare {
		left[1].text = "  " + left[1].text // in line with the repos
	}
	room := w - segsWidth(left) - segsWidth(right) - 3
	if dir := tildify(up); room >= 8 {
		left = append(left, seg{"  " + tail(dir, room-2), sDimmer})
	}
	left = padSegs(left, max(1, w-segsWidth(right)-1))
	return line(w, sel, append(append(left, right...), seg{" ", plain})...)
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
	repos := 0
	for _, p := range m.items {
		if p.Kind == place.Repo {
			repos++
		}
	}
	var s string
	switch {
	case m.filtering():
		s = fmt.Sprintf("%d match", m.total)
		if m.total != 1 {
			s += "es"
		}
	default:
		s = fmt.Sprintf("%d repo%s", repos, plural(repos))
	}
	if m.dirtyOnly {
		s += " with changes"
	}
	if m.scanning {
		s += "  scanning…"
	}
	return s
}
