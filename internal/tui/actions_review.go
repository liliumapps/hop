package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
)

// Review (moving around the diff), Copy, and Open actions of the changes view.

func init() {
	setLayout := func(l layout) action {
		return action{cat: "Review", on: onChanges,
			name: func(c *actx) string {
				if c.m.layout == l {
					return "Layout: " + layoutNames[l] + "  •"
				}
				return "Layout: " + layoutNames[l]
			},
			run: func(c *actx) tea.Cmd {
				c.m.layout = l
				c.m.relayout()
				c.m.syncGlobalState()
				return nil
			}}
	}
	inDiff := func(c *actx) bool { return !c.m.changesPreview }
	hasPath := func(c *actx) bool { return c.m.cursorPath() != "" }
	register(
		action{cat: "Review", key: "n", on: onChanges,
			name: func(c *actx) string {
				if c.m.changesPreview && c.m.pv.search != "" {
					return "Next match"
				}
				if !c.m.changesPreview && c.m.dsearch != "" {
					return "Next match"
				}
				return "Next hunk"
			},
			run: func(c *actx) tea.Cmd { return c.m.nextMatchOrHunk(1) }},
		action{cat: "Review", key: "N", on: onChanges,
			name: func(c *actx) string {
				if c.m.changesPreview && c.m.pv.search != "" {
					return "Previous match"
				}
				if !c.m.changesPreview && c.m.dsearch != "" {
					return "Previous match"
				}
				return "Previous hunk"
			},
			run: func(c *actx) tea.Cmd { return c.m.nextMatchOrHunk(-1) }},
		action{cat: "Review", key: "]", on: onChanges, name: named("Next file"), run: func(c *actx) tea.Cmd { return c.m.selectFile(1) }},
		action{cat: "Review", key: "[", on: onChanges, name: named("Previous file"), run: func(c *actx) tea.Cmd { return c.m.selectFile(-1) }},
		action{cat: "Review", key: "}", on: onChanges, name: named("Next section"), run: func(c *actx) tea.Cmd { return c.m.jumpSection(1) }},
		action{cat: "Review", key: "{", on: onChanges, name: named("Previous section"), run: func(c *actx) tea.Cmd { return c.m.jumpSection(-1) }},
		action{cat: "Review", key: "v", on: onChanges, when: inDiff, hidden: true, name: named("Next layout"), run: func(c *actx) tea.Cmd { c.m.cycleLayout(); return nil }},
		setLayout(layoutAuto), setLayout(layoutInline), setLayout(layoutSplit),
		action{cat: "Review", on: onChanges, name: named("Go to line…"), run: goToLine},
		action{cat: "Review", key: "c", on: onChanges, when: inDiff,
			name: func(c *actx) string {
				if c.m.fullCtx {
					return "Show changes only"
				}
				return "Show whole file"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleWholeFile() }},
		action{cat: "Review", key: "b", on: onChanges,
			name: func(c *actx) string {
				if c.m.hideSide {
					return "Show sidebar"
				}
				return "Hide sidebar"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleSidebar() }},

		action{cat: "Copy", key: "y", on: onChanges, when: hasPath, name: named("Copy line / selection"), run: func(c *actx) tea.Cmd {
			if c.m.changesPreview {
				return c.m.copyPreview(false, false)
			}
			return c.m.copyLine(false)
		}},
		action{cat: "Copy", key: "Y", on: onChanges, when: hasPath, name: named("Copy line reference (path:line)"), run: func(c *actx) tea.Cmd {
			if c.m.changesPreview {
				return c.m.copyPreview(true, false)
			}
			return c.m.copyLine(true)
		}},
		action{cat: "Copy", on: onChanges, when: hasPath, name: named("Copy file path"),
			run: func(c *actx) tea.Cmd { return c.m.copy(filepath.Join(c.repo, c.m.cursorPath())) }},
		action{cat: "Copy", on: onChanges, when: hasPath, name: named("Copy relative path"),
			run: func(c *actx) tea.Cmd { return c.m.copy(c.m.cursorPath()) }},
		action{cat: "Copy", on: onChanges, when: hasPath, name: named("Copy remote URL to this line"),
			run: func(c *actx) tea.Cmd {
				_, n := c.m.cursorText()
				u, err := git.RemoteURL(context.Background(), c.repo, c.m.cursorPath(), n)
				if err != nil {
					c.m.flash = err.Error()
					return nil
				}
				return c.m.copy(u)
			}},
		action{cat: "Copy", on: onChanges, when: func(c *actx) bool { return c.m.raw != "" }, name: named("Copy diff as a patch"),
			run: func(c *actx) tea.Cmd { return c.m.copy(c.m.raw) }},
		action{cat: "Open", on: onChanges, when: hasPath, name: named("Open this line on remote"),
			run: func(c *actx) tea.Cmd {
				_, n := c.m.cursorText()
				return call(c.m, c.m.openRemote(c.repo, c.m.cursorPath(), n))
			}},
		action{cat: "Open", key: "e", on: onChanges, name: named("Edit file at this line"), run: func(c *actx) tea.Cmd { return c.m.editHere() }},
	)
}

func goToLine(c *actx) tea.Cmd {
	c.m.ask("Go to line", "enter go · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
		n, err := strconv.Atoi(v)
		if err != nil || m.dv == nil {
			m.flash = "not a line number"
			return m, nil
		}
		for i := 0; i < m.dv.Len(); i++ {
			if _, ln := m.dv.TextAt(i); ln >= n {
				m.focusDiff = true
				m.moveCursor(i)
				return m, m.blameLater()
			}
		}
		m.flash = fmt.Sprintf("line %d is not in this diff (try Show whole file)", n)
		return m, nil
	})
	return nil
}
