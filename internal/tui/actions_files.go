package tui

import (
	"context"
	"path/filepath"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/state"
)

// Actions for the Files tab, rich Preview pane, Quick Open, and Repo Grep.

func init() {
	inFiles := func(c *actx) bool { return c.screen == onFiles }
	hasPreviewDoc := func(c *actx) bool {
		return (c.screen == onFiles && c.m.pv.relPath != "") || (c.screen == onChanges && c.m.changesPreview && c.m.pv.relPath != "")
	}
	canToggleRaw := func(c *actx) bool {
		return hasPreviewDoc(c) && c.m.pv.doc != nil && c.m.pv.doc.CanToggleRaw
	}
	hasOutline := func(c *actx) bool {
		return hasPreviewDoc(c) && c.m.pv.doc != nil && len(c.m.pv.doc.Outline) > 0
	}

	register(
		// Navigation / View switching
		action{cat: "View", key: "1", on: onRepo,
			when: func(c *actx) bool { return c.repo != "" && c.screen != onChanges },
			name: named("Switch to Changes view"),
			run:  func(c *actx) tea.Cmd { return c.m.openChanges(c.repo) }},
		action{cat: "View", key: "2", on: onChanges,
			when: func(c *actx) bool { return c.repo != "" },
			name: named("Switch to Files view"),
			run: func(c *actx) tea.Cmd {
				rel := c.m.cursorPath()
				return c.m.openFiles(c.repo, true, rel, 0, false)
			}},
		action{cat: "View", key: "^p", on: onList,
			when: func(c *actx) bool { return c.hasPlace },
			name: func(c *actx) string { return "Browse files in " + c.place.Name },
			run:  func(c *actx) tea.Cmd { return c.m.openPlaceFiles(c.place.Path) }},
		action{cat: "Search", key: "^p", on: onRepo,
			name: named("Quick Open file…"),
			run:  func(c *actx) tea.Cmd { return c.m.openQuickOpen() }},
		action{cat: "Search", key: "^f", on: onAny,
			when: func(c *actx) bool { dir, _ := c.m.finderTarget(); return dir != "" },
			name: named("Search text across files (grep)…"),
			run:  func(c *actx) tea.Cmd { return c.m.openGrep() }},

		// Changes rendered preview toggle
		action{cat: "Preview", key: "p", on: onChanges,
			when: func(c *actx) bool { return c.file() },
			name: func(c *actx) string {
				if c.m.changesPreview {
					return "Show diff"
				}
				return "Show rendered file preview"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleChangesPreview() }},

		// Files sidebar actions
		action{cat: "Files", key: ".", on: onFiles,
			name: func(c *actx) string {
				if c.m.fs.showIgnored {
					return "Hide gitignored & junk files"
				}
				return "Show gitignored & hidden files"
			},
			run: func(c *actx) tea.Cmd {
				c.m.fs.showIgnored = !c.m.fs.showIgnored
				if c.m.fs.root != "" {
					c.m.st.EnsureProject(c.m.fs.root).ShowIgnored = state.BoolPtr(c.m.fs.showIgnored)
				}
				if c.m.fs.showIgnored {
					c.m.flash = "showing gitignored & hidden files"
				} else {
					c.m.flash = "hiding gitignored & junk files"
				}
				return c.m.loadFileTree(c.m.fs.root, c.m.fs.isGit)
			}},
		action{cat: "Files", key: "t", on: onFiles,
			name: func(c *actx) string {
				next := (c.m.fs.kind + 1) % 3
				return "File view: " + fileViewNames[next]
			},
			run: func(c *actx) tea.Cmd {
				c.m.fs.kind = (c.m.fs.kind + 1) % 3
				c.m.fs.cur, c.m.fs.off = 0, 0
				c.m.rebuildFilesSidebar()
				c.m.saveProjectState()
				c.m.flash = "files: " + fileViewNames[c.m.fs.kind]
				return c.m.previewSelectedFile()
			}},
		action{cat: "Files", key: "d", on: onFiles,
			name: func(c *actx) string {
				if c.m.fs.kind == fvDocs {
					return "Show all files (tree)"
				}
				return "Show docs & Markdown only"
			},
			run: func(c *actx) tea.Cmd {
				if c.m.fs.kind == fvDocs {
					c.m.fs.kind = fvTree
				} else {
					c.m.fs.kind = fvDocs
				}
				c.m.fs.cur, c.m.fs.off = 0, 0
				c.m.rebuildFilesSidebar()
				c.m.saveProjectState()
				c.m.flash = "files: " + fileViewNames[c.m.fs.kind]
				return c.m.previewSelectedFile()
			}},
		action{cat: "Files", key: "b", on: onFiles,
			name: func(c *actx) string {
				if c.m.hideSide {
					return "Show sidebar"
				}
				return "Hide sidebar"
			},
			run: func(c *actx) tea.Cmd {
				c.m.hideSide = !c.m.hideSide
				c.m.syncGlobalState()
				if c.m.hideSide {
					c.m.fs.focusPreview = true
				}
				if c.m.pv.absPath != "" {
					return c.m.requestPreview(c.m.pv.absPath, c.m.pv.relPath, true)
				}
				return nil
			}},
		action{cat: "Files", key: "r", on: onFiles, name: named("Refresh files & preview"),
			run: func(c *actx) tea.Cmd {
				cmds := []tea.Cmd{c.m.loadFileTree(c.m.fs.root, c.m.fs.isGit)}
				if c.m.fs.isGit {
					cmds = append(cmds, c.m.requestStatus(c.m.fs.root, true))
				}
				if c.m.pv.absPath != "" {
					c.m.pv.key = ""
					cmds = append(cmds, c.m.requestPreview(c.m.pv.absPath, c.m.pv.relPath, true))
				}
				return tea.Batch(cmds...)
			}},

		// Preview pane controls
		action{cat: "Preview", key: "m", on: onRepo, when: canToggleRaw,
			name: func(c *actx) string {
				if c.m.pv.raw {
					return "Show rendered preview"
				}
				return "Show raw source"
			},
			run: func(c *actx) tea.Cmd {
				c.m.pv.raw = !c.m.pv.raw
				c.m.pv.selStart = -1
				c.m.saveCurrentFilePos()
				if c.m.pv.raw {
					c.m.flash = "raw view"
				} else {
					c.m.flash = "rendered view"
				}
				return c.m.requestPreview(c.m.pv.absPath, c.m.pv.relPath, false)
			}},
		action{cat: "Preview", key: "w", on: onRepo, when: hasPreviewDoc,
			name: func(c *actx) string {
				if c.m.pv.wrap {
					return "Disable soft wrap"
				}
				return "Enable soft wrap"
			},
			run: func(c *actx) tea.Cmd {
				c.m.pv.wrap = !c.m.pv.wrap
				c.m.st.Global.PreviewWrap = state.BoolPtr(c.m.pv.wrap)
				if c.m.pv.wrap {
					c.m.pv.x = 0
					c.m.flash = "soft wrap on"
				} else {
					c.m.flash = "soft wrap off"
				}
				return c.m.requestPreview(c.m.pv.absPath, c.m.pv.relPath, true)
			}},
		action{cat: "Preview", key: "F", on: onRepo, when: hasPreviewDoc,
			name: func(c *actx) string {
				if c.m.pv.follow {
					return "Stop follow (tail) mode"
				}
				return "Follow file updates (tail)"
			},
			run: func(c *actx) tea.Cmd {
				c.m.pv.follow = !c.m.pv.follow
				if c.m.pv.follow {
					c.m.pv.moveCursor(max(0, c.m.pv.len()-1), c.m.diffRows())
					c.m.flash = "follow mode on"
				} else {
					c.m.flash = "follow mode off"
				}
				return nil
			}},
		action{cat: "Preview", key: "O", on: onRepo, when: hasOutline,
			name: named("Jump to heading / symbol…"),
			run:  func(c *actx) tea.Cmd { c.m.openOutlinePicker(); return nil }},
		action{cat: "Preview", on: onFiles, when: hasPreviewDoc,
			name: named("Go to line…"),
			run:  goToPreviewLine},
		action{cat: "Search", key: "/", on: onFiles, when: hasPreviewDoc,
			name: named("Search in file…"),
			run:  func(c *actx) tea.Cmd { c.m.openPreviewSearch(); return nil }},

		// Copy (AI-friendly)
		action{cat: "Copy", key: "C", on: onRepo,
			when: func(c *actx) bool {
				return (c.screen == onFiles && c.m.pv.doc != nil) || (c.screen == onChanges && c.m.cursorPath() != "")
			},
			name: named("Copy AI code snippet (fenced + path:line)"),
			run: func(c *actx) tea.Cmd {
				if c.screen == onFiles || c.m.changesPreview {
					return c.m.copyPreview(false, true)
				}
				return c.m.copyDiffSnippet()
			}},
		action{cat: "Copy", key: "Y", on: onFiles, when: hasPreviewDoc,
			name: named("Copy path:line reference"),
			run:  func(c *actx) tea.Cmd { return c.m.copyPreview(true, false) }},
		action{cat: "Copy", key: "y", on: onFiles, when: hasPreviewDoc,
			name: named("Copy line / selection"),
			run:  func(c *actx) tea.Cmd { return c.m.copyPreview(false, false) }},
		action{cat: "Copy", on: onFiles, when: hasPreviewDoc,
			name: named("Copy file path"),
			run:  func(c *actx) tea.Cmd { return c.m.copy(c.m.pv.absPath) }},
		action{cat: "Copy", on: onFiles, when: hasPreviewDoc,
			name: named("Copy relative path"),
			run:  func(c *actx) tea.Cmd { return c.m.copy(c.m.pv.relPath) }},
		action{cat: "Copy", on: onFiles,
			when: func(c *actx) bool { return c.m.fs.isGit && c.m.pv.relPath != "" },
			name: named("Copy remote URL to this line"),
			run: func(c *actx) tea.Cmd {
				ln := 0
				if c.m.pv.doc != nil {
					ln = c.m.pv.doc.LineAt(c.m.pv.cur)
				}
				u, err := git.RemoteURL(context.Background(), c.m.fs.root, c.m.pv.relPath, ln)
				if err != nil {
					c.m.flash = err.Error()
					return nil
				}
				return c.m.copy(u)
			}},

		// Open / Go from Files view
		action{cat: "Open", key: "e", on: onFiles,
			name: named("Edit file at this line"),
			run: func(c *actx) tea.Cmd {
				if c.m.pv.relPath != "" {
					ln := 1
					if c.m.pv.doc != nil {
						ln = c.m.pv.doc.LineAt(c.m.pv.cur)
					}
					return c.m.edit(c.m.fs.root, c.m.pv.relPath, ln)
				}
				return c.m.edit(c.m.fs.root, "", 0)
			}},
		action{cat: "Open", key: "o", on: onFiles, name: named("Open folder in file manager"),
			run: func(c *actx) tea.Cmd { return c.m.open(c.m.fs.root) }},
		action{cat: "Open", key: "g", on: onFiles, when: hasRepo, name: named("Open git tool"),
			run: func(c *actx) tea.Cmd { return c.m.handoff(c.repo) }},
		action{cat: "Go", on: onFiles, when: inFiles,
			name: func(c *actx) string { return "Go to " + filepath.Base(c.m.fs.root) + " (cd)" },
			run:  func(c *actx) tea.Cmd { _, cmd := c.m.choose(c.m.fs.root); return cmd }},
		action{cat: "Go", key: "esc", on: onFiles, name: named("Back to list"),
			run: func(c *actx) tea.Cmd { return call(c.m, (*model).leaveRepoView) }},
		action{cat: "Files", key: "[", on: onFiles, name: named("Previous file"),
			run: func(c *actx) tea.Cmd { return c.m.stepFileInFiles(-1) }},
		action{cat: "Files", key: "]", on: onFiles, name: named("Next file"),
			run: func(c *actx) tea.Cmd { return c.m.stepFileInFiles(1) }},
	)
}

func goToPreviewLine(c *actx) tea.Cmd {
	c.m.ask("Go to line", "enter go · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || m.pv.doc == nil {
			m.flash = "not a line number"
			return m, nil
		}
		// If currently in rendered mode without source line numbers, switch to raw so line numbers match!
		if m.pv.doc.NumWidth == 0 && m.pv.doc.CanToggleRaw {
			m.pv.raw = true
			m.pv.pendingL = n
			m.fs.focusPreview = true
			return m, m.requestPreview(m.pv.absPath, m.pv.relPath, false)
		}
		row := m.pv.doc.RowForLine(n)
		h := m.diffRows()
		m.fs.focusPreview = true
		m.pv.scrollTo(max(0, row-h/3), h)
		m.pv.moveCursor(row, h)
		return m, m.blameLater()
	})
	return nil
}
