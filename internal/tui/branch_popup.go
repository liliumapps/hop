package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/liliumapps/hop/internal/git"
)

// branchPopup shows upstream, ahead/behind sync, working-tree counts, stashes,
// and last fetch time for the active repo, along with quick git sync actions.
type branchPopup struct {
	open bool
	repo string
	cur  int
}

type branchAction struct {
	key  string
	name string
	warn bool
	run  func(m *model, repo string) tea.Cmd
}

// activeGitRepo returns the git repo path for the current repo view, or "" for non-git folders / Places.
func (m *model) activeGitRepo() string {
	switch m.mode {
	case modeChanges, modeLog:
		return m.rowRepo()
	case modeFiles:
		if m.fs.isGit {
			return m.fs.root
		}
	case modeSearch:
		if m.sr.isGit {
			return m.sr.root
		}
	}
	return ""
}

func (m *model) openBranchPopup() tea.Cmd {
	repo := m.activeGitRepo()
	if repo == "" {
		return nil
	}
	m.bp = branchPopup{open: true, repo: repo, cur: 0}
	var cmds []tea.Cmd
	if rs := m.states[repo]; rs == nil || !rs.loaded {
		cmds = append(cmds, m.requestStatus(repo, false))
	}
	if g := m.gits[repo]; g == nil || !g.loaded {
		cmds = append(cmds, m.requestGitInfo(repo))
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (m *model) openCompareWithBase(repo string) tea.Cmd {
	gi := m.gitInfo(repo)
	gi.path = ""
	if m.cmp[repo] != nil {
		delete(m.cmp, repo)
		if m.mode == modeLog {
			m.buildRows()
		}
	}
	var cmd tea.Cmd
	if m.mode != modeLog || m.repo != repo {
		cmd = m.openView(repo, true, "log")
	}
	m.selKey = repo + "\x00base"
	for i, row := range m.rows {
		if row.base {
			m.ccur = i
			m.fixFileCursor(1)
			return tea.Batch(cmd, m.selectionChanged())
		}
	}
	return cmd
}

// branchPopupActions mirror the Branch and Sync palette actions, with the
// same keys where those have one (f U P B -).
func (m *model) branchPopupActions(repo string) []branchAction {
	var st *git.Status
	if rs := m.states[repo]; rs != nil && rs.loaded && rs.st.Err == nil {
		s := rs.st
		st = &s
	}
	var out []branchAction
	add := func(key, name string, warn bool, run func(m *model, r string) tea.Cmd) {
		out = append(out, branchAction{key: key, name: name, warn: warn, run: run})
	}
	add("f", "Fetch", false, func(m *model, r string) tea.Cmd { return m.fetch(r) })
	pullLabel := "Pull (fast-forward only)"
	if st != nil && st.Behind > 0 {
		pullLabel = fmt.Sprintf("Pull %d commit%s (fast-forward)", st.Behind, plural(st.Behind))
	}
	add("U", pullLabel, false, func(m *model, r string) tea.Cmd {
		return m.op(r, "pulled", func(ctx context.Context) error { return git.Pull(ctx, r) })
	})
	diverged := st != nil && st.Behind > 0 && st.Ahead > 0 && st.Upstream != ""
	if diverged {
		add("r", fmt.Sprintf("Pull %d commit%s with rebase", st.Behind, plural(st.Behind)), false, func(m *model, r string) tea.Cmd {
			return m.op(r, "rebased", func(ctx context.Context) error { return git.PullRebase(ctx, r) })
		})
	}
	if st != nil && !st.Detached && (st.Ahead > 0 || st.Upstream == "") {
		label := "Push and set upstream…"
		if st.Upstream != "" {
			label = fmt.Sprintf("Push %d commit%s…", st.Ahead, plural(st.Ahead))
		}
		ahead, noUp := st.Ahead, st.Upstream == ""
		add("P", label, true, func(m *model, r string) tea.Cmd {
			m.confirm(m.pushQuestion(r, ahead, noUp), func(m *model) (tea.Model, tea.Cmd) {
				return m, m.op(r, "pushed", func(ctx context.Context) error { return git.Push(ctx, r, noUp) })
			})
			return nil
		})
	}
	if diverged {
		ahead, behind, up := st.Ahead, st.Behind, st.Upstream
		add("F", fmt.Sprintf("Force push %d commit%s (with lease)…", ahead, plural(ahead)), true, func(m *model, r string) tea.Cmd {
			m.confirm(fmt.Sprintf("Overwrite %s with your %d commit%s? Its %d commit%s that you don't have are dropped.", up, ahead, plural(ahead), behind, plural(behind)),
				func(m *model) (tea.Model, tea.Cmd) {
					return m, m.op(r, "force pushed", func(ctx context.Context) error { return git.ForcePush(ctx, r) })
				})
			return nil
		})
	}
	add("B", "Switch branch…", false, func(m *model, r string) tea.Cmd { return m.branchPicker(r) })
	add("-", "Switch to previous branch", false, func(m *model, r string) tea.Cmd {
		return m.op(r, "switched to previous branch", func(ctx context.Context) error { return git.SwitchPrevious(ctx, r) })
	})
	add("n", "New branch…", false, func(m *model, r string) tea.Cmd {
		m.ask("New branch from "+m.branchOf(r), "enter create · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
			return m, m.op(r, "switched to new branch "+v, func(ctx context.Context) error { return git.Switch(ctx, r, v, true) })
		})
		return nil
	})
	if st != nil && !st.Detached {
		add("m", "Merge a branch into "+st.Branch+"…", false, func(m *model, r string) tea.Cmd { return m.mergePicker(r) })
		add("R", "Rebase "+st.Branch+" onto a branch…", false, func(m *model, r string) tea.Cmd { return m.rebasePicker(r) })
	}
	add("d", "Delete a branch…", true, func(m *model, r string) tea.Cmd { return m.deletePicker(r) })
	add("x", "Clean up merged and gone branches…", true, func(m *model, r string) tea.Cmd { return m.cleanUpBranches(r) })
	add("c", "Compare with branch base", false, func(m *model, r string) tea.Cmd { return m.openCompareWithBase(r) })
	add("C", "Compare two refs…", false, func(m *model, r string) tea.Cmd { return m.comparePicker(r, "") })
	add("w", "Switch worktree…", false, func(m *model, r string) tea.Cmd { return m.worktreePicker(r) })
	return out
}

func (m *model) updateBranchPopup(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	acts := m.branchPopupActions(m.bp.repo)
	switch k.String() {
	case "esc", "q", "ctrl+c":
		m.bp.open = false
		return m, nil
	case "up", "k", "ctrl+p":
		if m.bp.cur > 0 {
			m.bp.cur--
		}
		return m, nil
	case "down", "j", "ctrl+n":
		if m.bp.cur < len(acts)-1 {
			m.bp.cur++
		}
		return m, nil
	case "enter":
		if m.bp.cur >= 0 && m.bp.cur < len(acts) {
			repo := m.bp.repo
			act := acts[m.bp.cur]
			m.bp.open = false
			return m, act.run(m, repo)
		}
		m.bp.open = false
		return m, nil
	default:
		ks := k.String()
		for _, act := range acts {
			if act.key == ks {
				repo := m.bp.repo
				m.bp.open = false
				return m, act.run(m, repo)
			}
		}
	}
	return m, nil
}

func (m *model) branchPopupInfoRows(repo string) [][2]string {
	rows := [][2]string{{"Branch", sCyan.Render(m.branchOf(repo))}}
	rs := m.states[repo]
	if rs != nil && rs.loaded && rs.st.Err == nil {
		st := rs.st
		if st.Upstream != "" {
			rows = append(rows, [2]string{"Upstream", st.Upstream})
		} else {
			rows = append(rows, [2]string{"Upstream", sDimmer.Render("not tracking a remote")})
		}
		switch {
		case st.Ahead == 0 && st.Behind == 0 && st.Upstream != "":
			rows = append(rows, [2]string{"Sync", sGreen.Render("in sync")})
		case st.Ahead > 0 && st.Behind > 0:
			rows = append(rows, [2]string{"Sync", sGreen.Render(fmt.Sprintf("↑%d ahead", st.Ahead)) + sDimmer.Render("  ·  ") + sRed.Render(fmt.Sprintf("↓%d behind", st.Behind))})
		case st.Ahead > 0:
			rows = append(rows, [2]string{"Sync", sGreen.Render(fmt.Sprintf("↑%d commit%s ahead", st.Ahead, plural(st.Ahead)))})
		case st.Behind > 0:
			rows = append(rows, [2]string{"Sync", sRed.Render(fmt.Sprintf("↓%d commit%s behind", st.Behind, plural(st.Behind)))})
		default:
			rows = append(rows, [2]string{"Sync", sDim.Render("local only")})
		}
		staged, mod, untracked, conf := st.Counts()
		if staged+mod+untracked+conf == 0 {
			rows = append(rows, [2]string{"Status", sGreen.Render("working tree clean")})
		} else {
			var parts []string
			if staged > 0 {
				parts = append(parts, sGreen.Render(fmt.Sprintf("%d staged", staged)))
			}
			if mod > 0 {
				parts = append(parts, sYellow.Render(fmt.Sprintf("%d modified", mod)))
			}
			if untracked > 0 {
				parts = append(parts, sDim.Render(fmt.Sprintf("%d untracked", untracked)))
			}
			if conf > 0 {
				parts = append(parts, sRed.Render(fmt.Sprintf("%d conflicted", conf)))
			}
			rows = append(rows, [2]string{"Status", strings.Join(parts, sDimmer.Render(" · "))})
		}
		if st.Stashes > 0 {
			rows = append(rows, [2]string{"Stashes", sDim.Render(fmt.Sprintf("≡%d stashed", st.Stashes))})
		}
	} else {
		rows = append(rows, [2]string{"Status", sDim.Render("loading…")})
	}
	if g := m.gits[repo]; g != nil && g.loaded {
		if g.fetched.IsZero() {
			rows = append(rows, [2]string{"Fetched", sDim.Render("never fetched")})
		} else {
			rows = append(rows, [2]string{"Fetched", git.Ago(g.fetched) + sDimmer.Render("  ("+g.fetched.Local().Format("2006-01-02 15:04")+")")})
		}
	} else {
		rows = append(rows, [2]string{"Fetched", sDim.Render("checking…")})
	}
	return rows
}

func (m *model) branchPopupLayout() (boxW, boxH, x0, y0, actY0 int) {
	info := m.branchPopupInfoRows(m.bp.repo)
	acts := m.branchPopupActions(m.bp.repo)
	boxW = min(64, max(36, m.width-8))
	// top border + info rows + mid divider + action rows + bottom divider + footer + bottom border
	boxH = 1 + len(info) + 1 + len(acts) + 1 + 1 + 1
	x0 = max(0, (m.width-boxW)/2)
	y0 = max(2, (m.height-boxH)/2)
	actY0 = y0 + 1 + len(info) + 1
	return boxW, boxH, x0, y0, actY0
}

func (m *model) branchPopupMouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	acts := m.branchPopupActions(m.bp.repo)
	boxW, boxH, x0, y0, actY0 := m.branchPopupLayout()
	switch e.Button {
	case tea.MouseButtonWheelUp:
		if m.bp.cur > 0 {
			m.bp.cur--
		}
	case tea.MouseButtonWheelDown:
		if m.bp.cur < len(acts)-1 {
			m.bp.cur++
		}
	case tea.MouseButtonLeft:
		if e.Action != tea.MouseActionPress {
			return m, nil
		}
		if e.X < x0 || e.X >= x0+boxW || e.Y < y0 || e.Y >= y0+boxH {
			m.bp.open = false
			return m, nil
		}
		idx := e.Y - actY0
		if idx >= 0 && idx < len(acts) {
			repo := m.bp.repo
			act := acts[idx]
			m.bp.open = false
			return m, act.run(m, repo)
		}
	}
	return m, nil
}

func (m *model) branchPopupLines() []string {
	repo := m.bp.repo
	info := m.branchPopupInfoRows(repo)
	acts := m.branchPopupActions(repo)
	if m.bp.cur >= len(acts) {
		m.bp.cur = max(0, len(acts)-1)
	}
	boxW, _, _, _, _ := m.branchPopupLayout()
	iw := boxW - 2

	border := sBox
	side := border.Render("│")
	titleText := " Branch · " + filepath.Base(repo) + " "
	top := border.Render("╭─") + sTitle.Render(titleText) + border.Render(strings.Repeat("─", max(0, iw-1-lipgloss.Width(titleText)))+"╮")
	mid := border.Render("├") + sDivider.Render(strings.Repeat("─", iw)) + border.Render("┤")
	bot := border.Render("╰" + strings.Repeat("─", iw) + "╯")
	wrap := func(s string) string { return side + fit(s, iw) + side }

	lines := make([]string, 0, len(info)+len(acts)+5)
	lines = append(lines, top)
	for _, r := range info {
		lines = append(lines, wrap("  "+sDim.Render(fit(r[0], 10))+"  "+r[1]))
	}
	lines = append(lines, mid)
	for i, a := range acts {
		sel := i == m.bp.cur
		segs := []seg{rowCursor(sel, true), {fit(a.key, 3), sKey}, {a.name, plain}}
		if a.warn {
			segs = append(segs, seg{"  ⚠", sYellow})
		}
		lines = append(lines, side+styledLine(iw, rowHL(sel, true), segs...)+side)
	}
	lines = append(lines, mid)
	foot := "  " + sDim.Render("↑↓ move  ·  enter run  ·  esc close")
	lines = append(lines, wrap(foot), bot)
	return lines
}

func (m *model) withBranchPopup(frame string) string {
	if !m.bp.open {
		return frame
	}
	boxW, _, x0, y0, _ := m.branchPopupLayout()
	if boxW < 30 {
		return frame
	}
	return overlay(frame, m.branchPopupLines(), x0, y0, m.width)
}
