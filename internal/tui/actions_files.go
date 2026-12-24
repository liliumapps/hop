package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/state"
)

// Actions for Views, Files, Search, rich Preview pane, and Quick Open.

func init() {
	inFiles := func(c *actx) bool { return c.screen == onFiles }
	inDefaultFiles := func(c *actx) bool {
		return c.screen == onFiles && (c.m.fs.view.ID == "" || c.m.fs.view.ID == "files")
	}
	inPreviewScreen := func(c *actx) bool {
		return (c.screen == onFiles && !c.m.filesDiff) || c.screen == onSearch || (c.screen == onChanges && c.m.changesPreview)
	}
	hasPreviewDoc := func(c *actx) bool {
		return inPreviewScreen(c) && c.m.pv.relPath != ""
	}
	canToggleRaw := func(c *actx) bool {
		return hasPreviewDoc(c) && c.m.pv.doc != nil && c.m.pv.doc.CanToggleRaw
	}
	hasOutline := func(c *actx) bool {
		return hasPreviewDoc(c) && c.m.pv.doc != nil && len(c.m.pv.doc.Outline) > 0
	}

	register(
		// View switching & top-bar customization
		action{id: "views.switch", cat: "View", key: "^v", on: onAny,
			when: func(c *actx) bool { dir, _ := c.m.finderTarget(); return dir != "" },
			name: named("Switch view (including on-demand)…"),
			run:  func(c *actx) tea.Cmd { c.m.openViewSwitcher(); return nil }},
		action{id: "views.configure-project", cat: "View", on: onRepo,
			when: func(c *actx) bool { return c.m.viewRoot != "" },
			name: named("Choose the tabs for this project…"),
			run:  func(c *actx) tea.Cmd { c.m.openTopBarConfigurator(true); return nil }},
		action{id: "views.configure-global", cat: "View", on: onRepo,
			when: func(c *actx) bool { return c.m.viewRoot != "" },
			name: named("Choose the tabs for every project…"),
			run:  func(c *actx) tea.Cmd { c.m.openTopBarConfigurator(false); return nil }},
		action{id: "views.pin-project", cat: "View", on: onRepo,
			when: func(c *actx) bool { return c.m.activeView.ID != "" && c.m.viewRoot != "" },
			name: func(c *actx) string {
				if c.m.isInBar(c.m.activeView.ID) {
					return "Unpin " + c.m.activeView.Name + " from top bar (this project)"
				}
				return "Pin " + c.m.activeView.Name + " to top bar (this project)"
			},
			run: func(c *actx) tea.Cmd { c.m.toggleViewInTopBar(c.m.activeView.ID, true); return nil }},
		action{id: "views.pin-global", cat: "View", on: onRepo,
			when: func(c *actx) bool { return c.m.activeView.ID != "" && c.m.viewRoot != "" },
			name: func(c *actx) string {
				if c.m.isInBar(c.m.activeView.ID) {
					return "Unpin " + c.m.activeView.Name + " from top bar (global)"
				}
				return "Pin " + c.m.activeView.Name + " to top bar (global)"
			},
			run: func(c *actx) tea.Cmd { c.m.toggleViewInTopBar(c.m.activeView.ID, false); return nil }},

		action{id: "view.files", cat: "View", key: "^p", on: onList,
			when: func(c *actx) bool { return c.hasPlace },
			name: func(c *actx) string { return "Browse files in " + c.place.Name },
			run:  func(c *actx) tea.Cmd { return c.m.openPlaceFiles(c.place.Folder()) }},
		action{id: "file.quick-open", cat: "Search", key: "^p", on: onRepo,
			name: named("Quick Open file / recent files…"),
			run:  func(c *actx) tea.Cmd { return c.m.openQuickOpen() }},
		action{id: "search.text", cat: "Search", key: "^f", on: onAny,
			when: func(c *actx) bool { dir, _ := c.m.finderTarget(); return dir != "" },
			name: named("Search text across files (grep)"),
			run: func(c *actx) tea.Cmd {
				if c.m.mode == modeSearch {
					c.m.setSearchEditing(true)
					c.m.sr.input.CursorEnd()
					return nil
				}
				dir, isGit := c.m.finderTarget()
				if c.m.mode == modeList && c.repo == "" && c.hasWS {
					c.m.searchIn(c.ws)
					dir, isGit = c.ws.Top(), false
				}
				cmd := c.m.openView(dir, isGit, "search")
				c.m.setSearchEditing(true)
				c.m.sr.input.CursorEnd()
				return cmd
			}},

		// Changes rendered preview toggle & Files git diff peek toggle (symmetric p)
		action{id: "preview.toggle", cat: "Preview", key: "p", on: onChanges,
			when: func(c *actx) bool { return c.file() },
			name: func(c *actx) string {
				if c.m.changesPreview {
					return "Show diff"
				}
				return "Show rendered file preview"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleChangesPreview() }},
		action{id: "preview.toggle", cat: "Preview", key: "p", on: onFiles,
			when: func(c *actx) bool { return c.m.fs.isGit },
			name: func(c *actx) string {
				if c.m.filesDiff {
					return "Show file preview"
				}
				return "Peek git diff for file"
			},
			run: func(c *actx) tea.Cmd { return c.m.toggleFilesDiff() }},

		// Resizable sidebar & navigation history
		action{id: "hop.sidebar-narrower", cat: "View", key: "<", on: onRepo,
			when: func(c *actx) bool { return !c.m.hideSide },
			name: named("Narrow sidebar"),
			run:  func(c *actx) tea.Cmd { return c.m.resizeSidebar(-3) }},
		action{id: "hop.sidebar-wider", cat: "View", key: ">", on: onRepo,
			when: func(c *actx) bool { return !c.m.hideSide },
			name: named("Widen sidebar"),
			run:  func(c *actx) tea.Cmd { return c.m.resizeSidebar(3) }},
		action{id: "hop.sidebar-reset", cat: "View", on: onRepo,
			when: func(c *actx) bool { return c.m.sideW > 0 },
			name: named("Reset sidebar width"),
			run: func(c *actx) tea.Cmd {
				c.m.sideW = 0
				c.m.syncGlobalState()
				c.m.flash = "sidebar width reset"
				return c.m.refreshAfterSidebarResize()
			}},
		action{id: "file.history-back", cat: "Go", key: "alt+left", on: onRepo,
			when: func(c *actx) bool { return len(c.m.navHist) > 0 && c.m.navIdx > 0 },
			name: named("Previous file in jump history"),
			run:  func(c *actx) tea.Cmd { return c.m.navBack() }},
		action{id: "file.history-forward", cat: "Go", key: "alt+right", on: onRepo,
			when: func(c *actx) bool { return c.m.navIdx >= 0 && c.m.navIdx+1 < len(c.m.navHist) },
			name: named("Next file in jump history"),
			run:  func(c *actx) tea.Cmd { return c.m.navForward() }},

		// Feedback for a coding agent
		action{id: "agent.add", cat: "Agent", key: "A", on: onRepo,
			when: func(c *actx) bool { return c.m.currentFile() != "" },
			name: func(c *actx) string {
				if n := len(c.marked()); n > 0 {
					return "Comment on " + countFiles(n) + "…"
				}
				if _, ok := c.m.noteAtCursor(); ok {
					return "Edit the comment…"
				}
				return "Comment for an agent…"
			},
			run: func(c *actx) tea.Cmd { return c.m.comment() }},
		action{id: "agent.delete", cat: "Agent", key: "X", on: onRepo,
			when: func(c *actx) bool { _, ok := c.m.noteAtCursor(); return ok },
			name: named("Delete the comment"),
			run:  func(c *actx) tea.Cmd { return c.m.deleteComment() }},
		action{id: "agent.next", cat: "Agent", key: ")", on: onRepo, when: func(c *actx) bool { return len(c.m.rev.Notes()) > 0 },
			name: named("Next comment"), run: func(c *actx) tea.Cmd { return c.m.jumpComment(1) }},
		action{id: "agent.previous", cat: "Agent", key: "(", on: onRepo, when: func(c *actx) bool { return len(c.m.rev.Notes()) > 0 },
			name: named("Previous comment"), run: func(c *actx) tea.Cmd { return c.m.jumpComment(-1) }},
		action{id: "agent.copy", cat: "Agent", key: "^y", on: onRepo,
			when:    func(c *actx) bool { return len(c.m.rev.Notes()) > 0 },
			suggest: func(c *actx) bool { return len(c.m.rev.Notes()) > 0 },
			name: func(c *actx) string {
				return fmt.Sprintf("Copy feedback for AI (%d note%s)", len(c.m.rev.Notes()), plural(len(c.m.rev.Notes())))
			},
			run: func(c *actx) tea.Cmd { return c.m.copyTray() }},
		action{id: "agent.edit", cat: "Agent", on: onRepo,
			when: func(c *actx) bool { return len(c.m.rev.Notes()) > 0 },
			name: func(c *actx) string {
				return fmt.Sprintf("Edit feedback for AI (%d)…", len(c.m.rev.Notes()))
			},
			run: func(c *actx) tea.Cmd { c.m.openTrayPicker(); return nil }},
		action{id: "agent.send", cat: "Agent", key: "a", on: onRepo, name: named("Send feedback to an agent…"),
			when:    func(c *actx) bool { return len(c.m.rev.Notes()) > 0 },
			suggest: func(c *actx) bool { return true },
			run:     func(c *actx) tea.Cmd { return c.m.sendToAgent() }},

		// Basic file operations in Files view (palette-first)
		action{id: "file.new", cat: "Files", on: onFiles,
			when: func(c *actx) bool { return c.m.fs.root != "" },
			name: named("New file…"),
			run:  func(c *actx) tea.Cmd { return c.m.newFilePrompt() }},
		action{id: "file.rename", cat: "Files", on: onFiles,
			when: func(c *actx) bool { _, ok := c.m.selectedFilePath(); return ok },
			name: named("Rename / move file…"),
			run:  func(c *actx) tea.Cmd { return c.m.renameFilePrompt() }},
		action{id: "file.duplicate", cat: "Files", on: onFiles,
			when: func(c *actx) bool { _, ok := c.m.selectedFilePath(); return ok },
			name: named("Duplicate file…"),
			run:  func(c *actx) tea.Cmd { return c.m.duplicateFilePrompt() }},
		action{id: "file.delete", cat: "Files", on: onFiles, warn: true,
			when: func(c *actx) bool { _, ok := c.m.selectedFilePath(); return ok },
			name: named("Move file to the Trash…"),
			run:  func(c *actx) tea.Cmd { return c.m.deleteFileConfirm() }},

		// Search view helpers
		action{id: "search.reveal", cat: "Search", on: onSearch,
			when: func(c *actx) bool { _, ok := c.m.currentSearchMatch(); return ok },
			name: named("Reveal matched file in Files tree"),
			run: func(c *actx) tea.Cmd {
				hit, ok := c.m.currentSearchMatch()
				if !ok {
					return nil
				}
				return c.m.openFiles(c.m.sr.root, c.m.sr.isGit, hit.Path, hit.Line, false)
			}},
		action{id: "hop.refresh", cat: "Search", key: "r", on: onSearch, name: named("Re-run search & reload preview"),
			run: func(c *actx) tea.Cmd {
				cmds := []tea.Cmd{c.m.runSearchNow()}
				if c.m.sr.isGit {
					cmds = append(cmds, c.m.requestStatus(c.m.sr.root, true), c.m.requestGitInfo(c.m.sr.root))
				}
				if c.m.pv.absPath != "" {
					c.m.pv.key = ""
					cmds = append(cmds, c.m.requestPreview(c.m.pv.absPath, c.m.pv.relPath, true))
				}
				return tea.Batch(cmds...)
			}},

		// Files sidebar actions
		action{id: "files.ignored", cat: "Files", key: ".", on: onFiles,
			name: func(c *actx) string {
				if c.m.fs.showIgnored {
					return "Hide gitignored & junk files"
				}
				return "Show gitignored & hidden files"
			},
			run: func(c *actx) tea.Cmd {
				c.m.fs.showIgnored = !c.m.fs.showIgnored
				c.m.fs.focusPreview = c.m.hideSide
				if c.m.fs.root != "" && (c.m.fs.view.ID == "" || c.m.fs.view.ID == "files") {
					c.m.st.EnsureProject(c.m.fs.root).ShowIgnored = state.BoolPtr(c.m.fs.showIgnored)
				}
				if c.m.fs.showIgnored {
					c.m.flash = "showing gitignored & hidden files"
				} else {
					c.m.flash = "hiding gitignored & junk files"
				}
				return c.m.loadFileTree(c.m.fs.root, c.m.fs.isGit)
			}},
		action{id: "files.view", cat: "Files", key: "t", on: onFiles, when: inDefaultFiles,
			name: func(c *actx) string {
				next := (c.m.fs.kind + 1) % 3
				return "File view: " + fileViewNames[next]
			},
			run: func(c *actx) tea.Cmd {
				c.m.fs.kind = (c.m.fs.kind + 1) % 3
				c.m.fs.cur, c.m.fs.off = 0, 0
				c.m.fs.focusPreview = c.m.hideSide
				c.m.rebuildFilesSidebar()
				c.m.saveProjectState()
				c.m.flash = "files: " + fileViewNames[c.m.fs.kind]
				return c.m.previewSelectedFile()
			}},
		action{id: "files.docs", cat: "Files", key: "d", on: onFiles, when: inDefaultFiles,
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
				c.m.fs.focusPreview = c.m.hideSide
				c.m.rebuildFilesSidebar()
				c.m.saveProjectState()
				c.m.flash = "files: " + fileViewNames[c.m.fs.kind]
				return c.m.previewSelectedFile()
			}},
		action{id: "hop.sidebar", cat: "Files", key: "b", on: onFiles | onSearch,
			name: func(c *actx) string {
				if c.m.hideSide {
					return "Show sidebar"
				}
				return "Hide sidebar"
			},
			run: func(c *actx) tea.Cmd {
				c.m.hideSide = !c.m.hideSide
				c.m.syncGlobalState()
				if c.screen == onFiles {
					c.m.fs.focusPreview = c.m.hideSide
				} else {
					c.m.sr.focusRight = c.m.hideSide
				}
				if !c.m.hideSide {
					c.m.pv.selStart = -1
				}
				if c.m.pv.absPath != "" {
					return c.m.requestPreview(c.m.pv.absPath, c.m.pv.relPath, true)
				}
				return nil
			}},
		action{id: "hop.refresh", cat: "Files", key: "r", on: onFiles, name: named("Refresh files & preview"),
			run: func(c *actx) tea.Cmd {
				cmds := []tea.Cmd{c.m.loadFileTree(c.m.fs.root, c.m.fs.isGit)}
				if c.m.fs.isGit {
					cmds = append(cmds, c.m.requestStatus(c.m.fs.root, true), c.m.requestGitInfo(c.m.fs.root))
				}
				if c.m.pv.absPath != "" {
					c.m.pv.key = ""
					cmds = append(cmds, c.m.requestPreview(c.m.pv.absPath, c.m.pv.relPath, true))
				}
				return tea.Batch(cmds...)
			}},

		// Preview pane controls
		action{id: "preview.raw", cat: "Preview", key: "m", on: onRepo, when: canToggleRaw,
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
		action{id: "preview.wrap", cat: "Preview", key: "w", on: onRepo, when: hasPreviewDoc,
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
		action{id: "preview.follow", cat: "Preview", key: "F", on: onRepo, when: hasPreviewDoc,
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
		action{id: "preview.outline", cat: "Preview", key: "O", on: onRepo, when: hasOutline,
			name: named("Jump to heading / symbol…"),
			run:  func(c *actx) tea.Cmd { c.m.openOutlinePicker(); return nil }},
		action{id: "go.line", cat: "Preview", on: onFiles | onSearch, when: hasPreviewDoc,
			name: named("Go to line…"),
			run:  goToPreviewLine},
		action{id: "search.in-file", cat: "Search", key: "/", on: onFiles, when: hasPreviewDoc,
			name: named("Search in file…"),
			run:  func(c *actx) tea.Cmd { c.m.openPreviewSearch(); return nil }},

		// Copy (AI-friendly)
		action{id: "copy.snippet", cat: "Copy", key: "C", on: onRepo,
			when: func(c *actx) bool {
				return (inPreviewScreen(c) && c.m.pv.doc != nil) ||
					(c.screen == onFiles && c.m.filesDiff && c.m.diffLen() > 0) ||
					((c.screen == onChanges || c.screen == onLog) && c.m.cursorPath() != "")
			},
			name: named("Copy AI code snippet (fenced + path:line)"),
			run: func(c *actx) tea.Cmd {
				if inPreviewScreen(c) {
					return c.m.copyPreview(false, true)
				}
				return c.m.copyDiffSnippet()
			}},
		action{id: "copy.reference", cat: "Copy", key: "Y", on: onFiles | onSearch,
			when: func(c *actx) bool {
				return hasPreviewDoc(c) || (c.screen == onFiles && c.m.filesDiff && c.m.diffLen() > 0)
			},
			name: named("Copy path:line reference"),
			run: func(c *actx) tea.Cmd {
				if c.screen == onFiles && c.m.filesDiff {
					return c.m.copyLine(true)
				}
				return c.m.copyPreview(true, false)
			}},
		action{id: "copy.text", cat: "Copy", key: "y", on: onFiles | onSearch,
			when: func(c *actx) bool {
				return hasPreviewDoc(c) || (c.screen == onFiles && c.m.filesDiff && c.m.diffLen() > 0)
			},
			name: named("Copy line / selection"),
			run: func(c *actx) tea.Cmd {
				if c.screen == onFiles && c.m.filesDiff {
					return c.m.copyLine(false)
				}
				return c.m.copyPreview(false, false)
			}},
		action{id: "copy.file-path", cat: "Copy", on: onFiles | onSearch, when: hasPreviewDoc,
			name: named("Copy file path"),
			run:  func(c *actx) tea.Cmd { return c.m.copy(c.m.pv.absPath) }},
		action{id: "copy.relative-path", cat: "Copy", on: onFiles | onSearch, when: hasPreviewDoc,
			name: named("Copy relative path"),
			run:  func(c *actx) tea.Cmd { return c.m.copy(c.m.pv.relPath) }},
		action{id: "copy.remote-url", cat: "Copy", on: onFiles | onSearch,
			when: func(c *actx) bool { return c.m.viewIsGit && c.m.pv.relPath != "" },
			name: named("Copy remote URL to this line"),
			run: func(c *actx) tea.Cmd {
				ln := 0
				if c.m.pv.doc != nil {
					ln = c.m.pv.doc.LineAt(c.m.pv.cur)
				}
				u, err := git.RemoteURL(context.Background(), c.m.viewRoot, c.m.pv.relPath, ln)
				if err != nil {
					c.m.flash = err.Error()
					return nil
				}
				return c.m.copy(u)
			}},
		action{id: "open.line-on-remote", cat: "Open", on: onFiles | onSearch,
			when: func(c *actx) bool { return c.m.viewIsGit && c.m.pv.relPath != "" },
			name: named("Open this line on remote"),
			run: func(c *actx) tea.Cmd {
				ln := 0
				if c.m.pv.doc != nil {
					ln = c.m.pv.doc.LineAt(c.m.pv.cur)
				}
				return call(c.m, c.m.openRemote(c.m.viewRoot, c.m.pv.relPath, ln))
			}},

		// Open / Go from Files & Search views
		action{id: "file.edit", cat: "Open", key: "e", on: onFiles | onSearch,
			name: named("Edit file at this line"),
			run: func(c *actx) tea.Cmd {
				root := c.m.viewRoot
				if c.m.pv.relPath != "" {
					ln := 1
					if c.m.pv.doc != nil {
						ln = c.m.pv.doc.LineAt(c.m.pv.cur)
					}
					return c.m.edit(root, c.m.pv.relPath, ln)
				}
				return c.m.edit(root, "", 0)
			}},
		action{id: "open.folder", cat: "Open", on: onFiles | onSearch, name: named("Open folder in file manager"),
			run: func(c *actx) tea.Cmd { return c.m.open(c.m.viewRoot) }},
		action{id: "open.git-tool", cat: "Open", key: "g", on: onFiles | onSearch, when: hasRepo, name: named("Open git tool"),
			run: func(c *actx) tea.Cmd { return c.m.handoff(c.repo) }},
		action{id: "go.cd", cat: "Go", on: onFiles | onSearch,
			when: func(c *actx) bool { return c.m.viewRoot != "" },
			name: func(c *actx) string { return "Go to " + filepath.Base(c.m.viewRoot) + " (cd)" },
			run:  func(c *actx) tea.Cmd { _, cmd := c.m.choose(c.m.viewRoot); return cmd }},
		action{id: "go.places", cat: "Go", key: "0", on: onRepo,
			when: func(c *actx) bool { return !c.m.atHome() },
			name: func(c *actx) string { return "Back to " + c.m.backName() },
			run:  func(c *actx) tea.Cmd { return call(c.m, (*model).goBack) }},
		action{id: "file.previous", cat: "Files", key: "[", on: onFiles, when: inFiles, name: named("Previous file"),
			run: func(c *actx) tea.Cmd { return c.m.stepFileInFiles(-1) }},
		action{id: "file.next", cat: "Files", key: "]", on: onFiles, when: inFiles, name: named("Next file"),
			run: func(c *actx) tea.Cmd { return c.m.stepFileInFiles(1) }},
		action{id: "search.previous", cat: "Search", key: "[", on: onSearch,
			when: func(c *actx) bool { return len(c.m.sr.matches) > 0 },
			name: named("Previous match"),
			run: func(c *actx) tea.Cmd {
				if c.m.sr.cur > 0 {
					c.m.sr.cur--
					c.m.keepSearchInView()
					return c.m.previewSearchMatch()
				}
				return nil
			}},
		action{id: "search.next", cat: "Search", key: "]", on: onSearch,
			when: func(c *actx) bool { return len(c.m.sr.matches) > 0 },
			name: named("Next match"),
			run: func(c *actx) tea.Cmd {
				if c.m.sr.cur < len(c.m.sr.matches)-1 {
					c.m.sr.cur++
					c.m.keepSearchInView()
					return c.m.previewSearchMatch()
				}
				return nil
			}},
	)
}

func goToPreviewLine(c *actx) tea.Cmd {
	c.m.ask("Go to line", "enter go · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || m.pv.doc == nil {
			m.flash = "not a line number"
			return m, nil
		}
		if m.pv.doc.NumWidth == 0 && m.pv.doc.CanToggleRaw {
			m.pv.raw = true
			m.pv.pendingL = n
			if m.mode == modeFiles {
				m.fs.focusPreview = true
			} else {
				m.sr.focusRight = true
			}
			return m, m.requestPreview(m.pv.absPath, m.pv.relPath, false)
		}
		row := m.pv.doc.RowForLine(n)
		h := m.diffRows()
		if m.mode == modeFiles {
			m.fs.focusPreview = true
		} else {
			m.sr.focusRight = true
		}
		m.pv.scrollTo(max(0, row-h/3), h)
		m.pv.moveCursor(row, h)
		return m, m.blameLater()
	})
	return nil
}
