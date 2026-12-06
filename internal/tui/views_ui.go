package tui

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/views"
)

// tabHit records the horizontal screen bounds of a clickable top-bar item (row 0).
type tabHit struct {
	x0, x1 int
	id     string // view ID, or "__places__" for the breadcrumb
}

// resolveProjectViews computes allViews and barViews for (root, isGit).
func (m *model) resolveProjectViews(root string, isGit bool) {
	if root != m.viewRoot || isGit != m.viewIsGit || len(m.allViews) == 0 {
		m.viewRoot = root
		m.viewIsGit = isGit
		m.repoCfg = config.LoadRepoConfig(root)
	}
	var projBar []string
	if p := m.st.Project(root); p != nil {
		projBar = p.TopBar
	}
	m.allViews, m.barViews = views.Resolve(
		root, isGit,
		m.env.Views, m.env.ViewSpecs, m.repoCfg,
		m.st.Global.TopBar, projBar,
	)
	m.applyHideEmpty()
}

// applyHideEmpty drops hide_empty file views with 0 matches from the visible top bar
// (unless that view is currently active).
func (m *model) applyHideEmpty() {
	if m.fs.root != m.viewRoot || len(m.fs.entries) == 0 {
		return
	}
	filtered := make([]views.View, 0, len(m.barViews))
	for _, v := range m.barViews {
		if v.HideEmpty && v.Kind == views.KindFiles && v.HasFileFilter() && v.ID != m.activeView.ID {
			if len(views.FilterEntries(v, m.fs.entries)) == 0 {
				continue
			}
		}
		filtered = append(filtered, v)
	}
	if len(filtered) > 0 {
		m.barViews = filtered
	}
}

func (m *model) findView(id string) (views.View, bool) {
	for _, v := range m.allViews {
		if v.ID == id {
			return v, true
		}
	}
	return views.View{}, false
}

func (m *model) isInBar(id string) bool {
	for _, v := range m.barViews {
		if v.ID == id {
			return true
		}
	}
	return false
}

// openView opens root in viewID (or the project's saved / smart default view when viewID == "").
func (m *model) openView(root string, isGit bool, viewID string) tea.Cmd {
	if root == "" {
		return nil
	}
	m.resolveProjectViews(root, isGit)
	if viewID == "" {
		if p := m.st.Project(root); p != nil && p.ActiveView != "" {
			if _, ok := m.findView(p.ActiveView); ok {
				viewID = p.ActiveView
			}
		}
	}
	if viewID == "" {
		if !isGit {
			viewID = "files"
		} else if rs := m.states[root]; rs != nil && rs.loaded && rs.st.Err == nil && !rs.st.Dirty() {
			viewID = "files"
		} else {
			viewID = "changes"
		}
	}
	v, ok := m.findView(viewID)
	if !ok {
		if len(m.barViews) > 0 {
			v = m.barViews[0]
		} else if len(m.allViews) > 0 {
			v = m.allViews[0]
		} else {
			return nil
		}
	}
	return m.activateView(root, isGit, v, "", 0, false)
}

// activateView switches to v inside root.
func (m *model) activateView(root string, isGit bool, v views.View, selectRel string, line int, focusPreview bool) tea.Cmd {
	m.resolveProjectViews(root, isGit)
	switch v.Kind {
	case views.KindChanges:
		return m.openChangesWithView(root, v)
	case views.KindLog:
		return m.openLogWithView(root, v)
	case views.KindSearch:
		return m.openSearchView(root, isGit, v, false)
	default:
		return m.openFilesWithView(root, isGit, v, selectRel, line, focusPreview)
	}
}

// switchToView switches from the current repo view to v, carrying over the
// focused file when moving into Files.
func (m *model) switchToView(v views.View) tea.Cmd {
	if v.ID == m.activeView.ID && m.mode != modeList {
		return nil
	}
	selectRel := ""
	if v.ID == "files" && (m.mode == modeChanges || m.mode == modeLog) {
		selectRel = m.cursorPath()
	} else if v.ID == "files" && m.mode == modeSearch {
		if hit, ok := m.currentSearchMatch(); ok {
			return m.activateView(m.viewRoot, m.viewIsGit, v, hit.Path, hit.Line, false)
		}
	}
	return m.activateView(m.viewRoot, m.viewIsGit, v, selectRel, 0, false)
}

// openViewByIndex switches to the 1-based top-bar tab n (keys 1..9).
func (m *model) openViewByIndex(n int) tea.Cmd {
	if n < 1 || n > len(m.barViews) || m.viewRoot == "" {
		return nil
	}
	return m.switchToView(m.barViews[n-1])
}

// openViewByID switches to any applicable view (pinned or on-demand) in the current project.
func (m *model) openViewByID(id string) tea.Cmd {
	if id == "__places__" {
		_, cmd := m.leaveRepoView()
		return cmd
	}
	if id == "__tray__" {
		m.openTrayPicker()
		return nil
	}
	if m.viewRoot == "" {
		return nil
	}
	v, ok := m.findView(id)
	if !ok {
		m.flash = "unknown view: " + id
		return nil
	}
	return m.switchToView(v)
}

// handleTopBarClick checks if a left click on Y == 0 hit the breadcrumb or a view tab.
func (m *model) handleTopBarClick(x int) (tea.Cmd, bool) {
	for _, h := range m.topTabs {
		if x >= h.x0 && x < h.x1 {
			return m.openViewByID(h.id), true
		}
	}
	return nil, false
}

// openViewSwitcher opens a fuzzy picker of all applicable views (pinned 1..9 + on-demand).
func (m *model) openViewSwitcher() {
	if m.mode == modeList || m.viewRoot == "" {
		dir, isGit := m.finderTarget()
		if dir == "" {
			return
		}
		m.resolveProjectViews(dir, isGit)
	}
	barPos := map[string]int{}
	for i, v := range m.barViews {
		barPos[v.ID] = i + 1
	}
	var cs []command
	activeIdx := 0
	// Pinned top-bar views first.
	for _, v := range m.barViews {
		v := v
		label := v.Name
		if v.ID == m.activeView.ID && m.mode != modeList {
			label += "  •"
			activeIdx = len(cs)
		}
		cs = append(cs, command{
			cat:  "Top bar",
			name: label,
			key:  strconv.Itoa(barPos[v.ID]),
			run: func(m *model) (tea.Model, tea.Cmd) {
				return m, m.switchToView(v)
			},
		})
	}
	// On-demand views below.
	for _, v := range m.allViews {
		if barPos[v.ID] > 0 {
			continue
		}
		v := v
		cat := "On-demand"
		if !v.BuiltIn {
			cat = "Custom"
		}
		label := v.Name
		if v.ID == m.activeView.ID && m.mode != modeList {
			label += "  •"
			activeIdx = len(cs)
		}
		cs = append(cs, command{
			cat:  cat,
			name: label,
			run: func(m *model) (tea.Model, tea.Cmd) {
				return m, m.switchToView(v)
			},
		})
	}
	m.openPickerAt("Switch view · "+filepath.Base(m.viewRoot), cs, activeIdx)
}

// openTopBarConfigurator opens a live toggle picker to pin/unpin views on the top bar.
func (m *model) openTopBarConfigurator(projectOnly bool) {
	m.openTopBarConfiguratorAt(projectOnly, 0)
}

func (m *model) openTopBarConfiguratorAt(projectOnly bool, keepCur int) {
	if m.viewRoot == "" {
		return
	}
	title := "Top bar views (global)"
	if projectOnly {
		title = "Top bar views · " + filepath.Base(m.viewRoot)
	}
	m.resolveProjectViews(m.viewRoot, m.viewIsGit)
	inBar := map[string]bool{}
	for _, v := range m.barViews {
		inBar[v.ID] = true
	}
	var cs []command
	for i, v := range m.allViews {
		i, v := i, v
		mark := "[ ] "
		if inBar[v.ID] {
			mark = "[✓] "
		}
		cat := "Built-in"
		if !v.BuiltIn {
			cat = "Custom"
		}
		cs = append(cs, command{
			cat:  cat,
			name: mark + v.Name,
			run: func(m *model) (tea.Model, tea.Cmd) {
				m.toggleViewInTopBar(v.ID, projectOnly)
				m.openTopBarConfiguratorAt(projectOnly, i)
				return m, nil
			},
		})
	}
	m.openPickerAt(title, cs, keepCur)
}

// toggleViewInTopBar pins or unpins viewID in the global or current project's top bar.
func (m *model) toggleViewInTopBar(viewID string, projectOnly bool) {
	if m.viewRoot == "" {
		return
	}
	m.resolveProjectViews(m.viewRoot, m.viewIsGit)
	cur := make([]string, 0, len(m.barViews))
	found := false
	for _, v := range m.barViews {
		if v.ID == viewID {
			found = true
			continue
		}
		cur = append(cur, v.ID)
	}
	if !found {
		if len(cur) >= views.MaxBarTabs {
			m.flash = fmt.Sprintf("top bar is full (max %d tabs)", views.MaxBarTabs)
			return
		}
		cur = append(cur, viewID)
	}
	if len(cur) == 0 {
		m.flash = "keep at least one tab in the top bar"
		return
	}
	if projectOnly {
		m.st.EnsureProject(m.viewRoot).TopBar = cur
	} else {
		m.st.Global.TopBar = cur
	}
	m.resolveProjectViews(m.viewRoot, m.viewIsGit)
	if found {
		m.flash = "removed " + viewID + " from top bar"
	} else {
		m.flash = "pinned " + viewID + " to top bar"
	}
}

// viewSwitchActions returns dynamic Command Palette actions for every applicable
// view in the current project so on-demand views are always 1 palette search away.
func (m *model) viewSwitchActions(c *actx) []action {
	if c.screen == onList {
		return nil
	}
	barPos := map[string]int{}
	for i, v := range m.barViews {
		barPos[v.ID] = i + 1
	}
	var out []action
	for _, v := range m.allViews {
		if v.ID == m.activeView.ID {
			continue
		}
		v := v
		key := ""
		if n := barPos[v.ID]; n > 0 {
			key = strconv.Itoa(n)
		}
		label := "Switch to " + v.Name
		if key == "" {
			label += " (on-demand)"
		}
		out = append(out, action{
			cat:  "View",
			key:  key,
			on:   onRepo,
			name: named(label),
			run: func(c *actx) tea.Cmd {
				return c.m.openViewByID(v.ID)
			},
		})
	}
	return out
}

// topBar renders the unified repo/folder header with clickable breadcrumb,
// numbered tabs (1..9), ephemeral active on-demand tab, live badges, and git state.
func (m *model) topBar() string {
	m.topTabs = m.topTabs[:0]

	var name, repo string
	isGit := m.viewIsGit
	switch {
	case len(m.repos) > 1 && m.mode == modeChanges:
		name = m.multiRoot + " › all changes"
		repo = m.rowRepo()
		isGit = true
	case m.viewRoot != "":
		name = filepath.Base(m.viewRoot)
		if isGit {
			repo = m.viewRoot
		}
	default:
		name = filepath.Base(m.repo)
		repo = m.rowRepo()
		isGit = repo != ""
	}

	var b strings.Builder
	col := 0
	write := func(s string) {
		b.WriteString(s)
		col += lipgloss.Width(s)
	}
	writeHit := func(id, s string) {
		start := col
		write(s)
		m.topTabs = append(m.topTabs, tabHit{x0: start, x1: col, id: id})
	}

	writeHit("__places__", sTitle.Render("  hop")+sDimmer.Render(" › ")+sAccent.Render(name))

	if len(m.repos) <= 1 && len(m.barViews) > 0 {
		write("   ")
		inBar := false
		for i, v := range m.barViews {
			if i > 0 {
				write("  ")
			}
			label := fmt.Sprintf("%d %s%s", i+1, v.Name, m.tabBadge(v, repo))
			active := v.ID == m.activeView.ID
			if active {
				inBar = true
				writeHit(v.ID, sTabActive.Render(" "+label+" "))
			} else {
				writeHit(v.ID, sDim.Render(" "+label+" "))
			}
		}
		// Ephemeral active slot for an on-demand view not pinned to the top bar.
		if !inBar && m.activeView.ID != "" {
			write("  " + sDimmer.Render("·") + "  ")
			label := m.activeView.Name + m.tabBadge(m.activeView, repo)
			writeHit(m.activeView.ID, sTabActive.Render(" "+label+" "))
		}
	}
	if len(m.tray) > 0 {
		write("  ")
		writeHit("__tray__", sTabActive.Render(fmt.Sprintf(" ✦ %d ", len(m.tray))))
	}

	left := b.String()
	right := ""
	if rs := m.states[repo]; isGit && rs != nil && rs.loaded && rs.st.Err == nil {
		st := rs.st
		if len(m.repos) > 1 {
			right = sAccent.Render(filepath.Base(repo)) + "  "
		}
		right += sCyan.Render(st.Branch)
		if st.Upstream != "" {
			right += sDim.Render(" → " + st.Upstream)
		}
		if st.Ahead > 0 {
			right += sGreen.Render(fmt.Sprintf("  ↑%d", st.Ahead))
		}
		if st.Behind > 0 {
			right += sRed.Render(fmt.Sprintf("  ↓%d", st.Behind))
		}
		if g := m.gits[repo]; g != nil && g.loaded {
			if g.fetched.IsZero() {
				right += sDimmer.Render("  ·  never fetched")
			} else {
				right += sDimmer.Render("  ·  fetched " + shortWhen(git.Ago(g.fetched)))
			}
		}
	}
	gap := m.width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 2 {
		return fit(left, m.width)
	}
	return left + strings.Repeat(" ", gap) + right + " "
}

func (m *model) tabBadge(v views.View, repo string) string {
	switch v.Kind {
	case views.KindChanges:
		if rs := m.states[repo]; rs != nil && rs.loaded && len(rs.st.Files) > 0 {
			return fmt.Sprintf(" ●%d", len(rs.st.Files))
		}
	case views.KindLog:
		if rs := m.states[repo]; rs != nil && rs.loaded && rs.st.Ahead > 0 {
			return fmt.Sprintf(" ↑%d", rs.st.Ahead)
		}
	case views.KindSearch:
		if m.sr.viewID == v.ID && m.sr.root == m.viewRoot && len(m.sr.matches) > 0 {
			return fmt.Sprintf(" (%d)", len(m.sr.matches))
		}
	}
	return ""
}
