package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/launch"
)

// What can be done with the file on screen, the same on every repo screen.

func init() {
	hasFile := func(c *actx) bool { return c.m.currentFile() != "" }
	register(
		action{id: "file.menu", cat: "Open", key: "o", on: onRepo,
			suggest: func(c *actx) bool { return onCommit(c) && c.m.listFocused() },
			name: func(c *actx) string {
				if onCommit(c) && c.m.listFocused() {
					return "What to do with  " + c.row.commit.Hash + "…"
				}
				return "Open, copy, or change the file…"
			},
			run: func(c *actx) tea.Cmd { c.m.openFileMenu(); return nil }},
		action{id: "file.show", cat: "Open", on: onDiff, when: hasFile, name: named("Open in Files at this line"),
			run: func(c *actx) tea.Cmd { return c.m.showInFiles() }},
		action{id: "file.open", cat: "Open", on: onRepo, when: hasFile, name: named("Open in the default app"),
			run: func(c *actx) tea.Cmd { return c.m.launchFile(launch.OpenFile) }},
		action{id: "file.reveal", cat: "Open", on: onRepo, when: hasFile, name: named("Show in file manager"),
			run: func(c *actx) tea.Cmd { return c.m.launchFile(launch.Reveal) }},
	)
}

// fileMenu is what the file menu lists, in this order.
var fileMenu = []string{
	"file.show", "search.reveal", "file.edit", "file.open", "file.reveal", "open.line-on-remote",
	"history.file", "history.restore", "resolve.take", "stage.ignore", "copy.relative-path", "copy.file-path", "copy.remote-url",
	"file.rename", "file.duplicate", "file.delete",
	"open.folder", "open.terminal", "open.remote", "open.git-tool",
}

// currentFile is the file on screen, relative to commentRepo: the one in the
// pane with the focus, or the one selected in the list ("" for none).
func (m *model) currentFile() string {
	switch m.mode {
	case modeFiles:
		if !m.fs.focusPreview {
			rel, _ := m.selectedFilePath()
			return rel
		}
		return m.pv.relPath
	case modeSearch:
		return m.pv.relPath
	case modeChanges, modeLog:
		return m.cursorPath()
	}
	return ""
}

// openFileMenu lists what can be done with the file and its repo.
func (m *model) openFileMenu() {
	c := m.context()
	menu, title := fileMenu, m.currentFile()
	if title == "" {
		title = filepath.Base(m.commentRepo())
	}
	if onCommit(c) && m.listFocused() {
		menu, title = commitMenu, c.row.commit.Hash+" "+c.row.commit.Subject
	}
	byID := map[string]command{}
	for _, a := range m.actions(c, false) {
		if _, dup := byID[a.id]; dup || !slices.Contains(menu, a.id) || !a.applies(c) {
			continue
		}
		byID[a.id] = command{cat: a.cat, name: a.name(c), key: a.key, warn: a.warn,
			run: func(m *model) (tea.Model, tea.Cmd) { return m, m.execute(a, c) }}
	}
	var cs []command
	for _, id := range menu {
		if cmd, ok := byID[id]; ok {
			cs = append(cs, cmd)
		}
	}
	m.openPicker(ansi.Truncate(title, 60, "…"), cs)
}

// existingFile is the full path of the current file, or "" with a message when
// it isn't there: deleted, or in a commit from before it moved.
func (m *model) existingFile() string {
	rel := m.currentFile()
	if rel == "" {
		m.flash = "no file here"
		return ""
	}
	abs := filepath.Join(m.commentRepo(), filepath.FromSlash(rel))
	if fi, err := os.Stat(abs); err != nil || fi.IsDir() {
		m.flash = fmt.Sprintf("%s isn't on disk any more", rel)
		return ""
	}
	return abs
}

func (m *model) launchFile(with func(string) launch.Command) tea.Cmd {
	abs := m.existingFile()
	if abs == "" {
		return nil
	}
	cmd := m.launch("open", filepath.Dir(abs), with(abs), nil)
	if strings.HasPrefix(m.flash, "opened ") { // it names the folder
		m.flash = "opened " + filepath.Base(abs)
	}
	return cmd
}

// showInFiles opens the diff's file in Files, at the cursor's line.
func (m *model) showInFiles() tea.Cmd {
	if m.existingFile() == "" {
		return nil
	}
	line := m.editLine()
	if m.commentsOnPreview() && m.pv.doc != nil {
		line = m.pv.doc.LineAt(m.pv.cur)
	}
	back := "1 back to Changes"
	if m.mode == modeLog {
		back = "3 back to Log"
	}
	cmd := m.openFiles(m.commentRepo(), true, m.currentFile(), line, true)
	m.flash = back
	return cmd
}
