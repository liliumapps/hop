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
		return action{id: "review.layout-" + layoutIDs[l], hidden: true, cat: "Review", on: onDiff,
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
		action{id: "review.next-hunk", cat: "Review", key: "n", on: onDiff,
			name: func(c *actx) string {
				if c.m.changesPreview && c.m.pv.search != "" {
					return "Next match"
				}
				if !c.m.changesPreview && c.m.dsearch != "" {
					return "Next match"
				}
				if onConflict(c) {
					return "Next conflict"
				}
				return "Next hunk"
			},
			run: func(c *actx) tea.Cmd { return c.m.nextMatchOrHunk(1) }},
		action{id: "review.previous-hunk", cat: "Review", key: "N", on: onDiff,
			name: func(c *actx) string {
				if c.m.changesPreview && c.m.pv.search != "" {
					return "Previous match"
				}
				if !c.m.changesPreview && c.m.dsearch != "" {
					return "Previous match"
				}
				if onConflict(c) {
					return "Previous conflict"
				}
				return "Previous hunk"
			},
			run: func(c *actx) tea.Cmd { return c.m.nextMatchOrHunk(-1) }},
		action{id: "file.next", cat: "Review", key: "]", on: onDiff, name: named("Next file / commit"), run: func(c *actx) tea.Cmd { return c.m.selectFile(1) }},
		action{id: "file.previous", cat: "Review", key: "[", on: onDiff, name: named("Previous file / commit"), run: func(c *actx) tea.Cmd { return c.m.selectFile(-1) }},
		action{id: "review.next-section", cat: "Review", key: "}", on: onDiff,
			name: func(c *actx) string {
				if c.m.focusDiff && c.m.dv != nil && len(c.m.dv.FileRows()) > 0 {
					return "Next file in diff"
				}
				return "Next section"
			},
			run: func(c *actx) tea.Cmd {
				if c.m.focusDiff && c.m.dv != nil && len(c.m.dv.FileRows()) > 0 {
					return c.m.jumpDiffFile(1)
				}
				return c.m.jumpSection(1)
			}},
		action{id: "review.previous-section", cat: "Review", key: "{", on: onDiff,
			name: func(c *actx) string {
				if c.m.focusDiff && c.m.dv != nil && len(c.m.dv.FileRows()) > 0 {
					return "Previous file in diff"
				}
				return "Previous section"
			},
			run: func(c *actx) tea.Cmd {
				if c.m.focusDiff && c.m.dv != nil && len(c.m.dv.FileRows()) > 0 {
					return c.m.jumpDiffFile(-1)
				}
				return c.m.jumpSection(-1)
			}},
		action{id: "review.jump-to-file", cat: "Review", key: "O", on: onDiff,
			when: func(c *actx) bool { return !c.m.changesPreview && c.m.dv != nil && len(c.m.dv.FileRows()) > 0 },
			name: named("Jump to file in diff…"),
			run:  func(c *actx) tea.Cmd { c.m.openCommitFilesPicker(); return nil }},
		action{id: "review.layout", cat: "Review", key: "v", on: onDiff, when: inDiff,
			name: func(c *actx) string {
				return "Layout: " + layoutNames[c.m.layout] + ", change to " + layoutNames[(c.m.layout+1)%3]
			},
			run: func(c *actx) tea.Cmd { c.m.cycleLayout(); return nil }},
		setLayout(layoutAuto), setLayout(layoutInline), setLayout(layoutSplit),
		action{id: "go.line", cat: "Review", on: onDiff, name: named("Go to line…"), run: goToLine},
		action{id: "review.mark", cat: "Review", key: "x", on: onChanges, when: func(c *actx) bool { return c.file() },
			suggest: func(c *actx) bool { return c.file() },
			name: func(c *actx) string {
				if n := len(c.marked()); n > 0 {
					return "Mark " + countFiles(n) + " reviewed"
				}
				if c.m.fileReviewed(c.repo, c.row.file.Path) {
					return "Mark as not reviewed"
				}
				if c.m.focusDiff && !c.m.changesPreview {
					return "Mark hunk reviewed"
				}
				return "Mark file reviewed"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleReviewed() }},
		action{id: "review.since", cat: "Review", key: "L", on: onChanges, name: named("Show changes since your last look"),
			run: func(c *actx) tea.Cmd { return c.m.jumpSince() }},
		action{id: "review.mark-all", cat: "Review", key: "M", on: onChanges, name: named("Mark everything as seen"),
			when: func(c *actx) bool { return len(c.m.repos) == 1 && c.m.env.SnapDir != "" },
			run:  func(c *actx) tea.Cmd { return c.m.markAllSeen(c.repo) }},
		action{id: "review.whole-file", cat: "Review", key: "w", on: onDiff, when: inDiff,
			name: func(c *actx) string {
				if c.m.fullCtx {
					return "Show changes only"
				}
				return "Show whole file"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleWholeFile() }},
		action{id: "hop.sidebar", cat: "Review", key: "b", on: onDiff,
			name: func(c *actx) string {
				if c.m.hideSide {
					return "Show sidebar"
				}
				return "Hide sidebar"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleSidebar() }},

		action{id: "copy.text", cat: "Copy", key: "y", on: onDiff, when: hasPath, name: named("Copy line / selection"), run: func(c *actx) tea.Cmd {
			if c.m.changesPreview {
				return c.m.copyPreview(false, false)
			}
			return c.m.copyLine(false)
		}},
		action{id: "copy.reference", cat: "Copy", key: "Y", on: onDiff, when: hasPath, name: named("Copy line reference (path:line)"), run: func(c *actx) tea.Cmd {
			if c.m.changesPreview {
				return c.m.copyPreview(true, false)
			}
			return c.m.copyLine(true)
		}},
		action{id: "copy.file-path", cat: "Copy", on: onDiff, when: hasPath, name: named("Copy file path"),
			run: func(c *actx) tea.Cmd { return c.m.copy(filepath.Join(c.repo, c.m.cursorPath())) }},
		action{id: "copy.relative-path", cat: "Copy", on: onDiff, when: hasPath, name: named("Copy relative path"),
			run: func(c *actx) tea.Cmd { return c.m.copy(c.m.cursorPath()) }},
		action{id: "copy.remote-url", cat: "Copy", on: onDiff, when: hasPath, name: named("Copy remote URL to this line"),
			run: func(c *actx) tea.Cmd {
				_, n := c.m.cursorText()
				u, err := git.RemoteURL(context.Background(), c.repo, c.m.cursorPath(), n)
				if err != nil {
					c.m.flash = err.Error()
					return nil
				}
				return c.m.copy(u)
			}},
		action{id: "copy.patch", cat: "Copy", on: onDiff, when: func(c *actx) bool { return c.m.raw != "" }, name: named("Copy diff as a patch"),
			run: func(c *actx) tea.Cmd { return c.m.copy(c.m.raw) }},
		action{id: "open.line-on-remote", cat: "Open", on: onDiff, when: hasPath, name: named("Open this line on remote"),
			run: func(c *actx) tea.Cmd {
				_, n := c.m.cursorText()
				return call(c.m, c.m.openRemote(c.repo, c.m.cursorPath(), n))
			}},
		action{id: "file.edit", cat: "Open", key: "e", on: onDiff, name: named("Edit file at this line"), run: func(c *actx) tea.Cmd { return c.m.editHere() }},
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
