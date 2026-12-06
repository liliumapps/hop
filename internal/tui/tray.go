package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/alecthomas/chroma/v2/lexers"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// trayItem is one collected code/diff snippet with an optional review note,
// assembled into a single Markdown prompt for AI agents.
type trayItem struct {
	repo      string
	path      string
	startLine int
	endLine   int
	ref       string // e.g. "internal/tui/model.go:42-50"
	lang      string
	body      string
	note      string
}

// canAddToTray reports whether the current screen has a file/diff selection to capture.
func (m *model) canAddToTray() bool {
	switch m.mode {
	case modeFiles:
		if m.filesDiff {
			return m.diffLen() > 0 && m.pv.relPath != ""
		}
		return m.pv.doc != nil && m.pv.relPath != ""
	case modeSearch:
		return m.pv.doc != nil && m.pv.relPath != ""
	case modeChanges, modeLog:
		if m.changesPreview {
			return m.pv.doc != nil && m.pv.relPath != ""
		}
		return m.cursorPath() != "" && m.diffLen() > 0
	}
	return false
}

// buildTrayItem captures the active visual selection, hunk, or line from the current pane.
func (m *model) buildTrayItem() (trayItem, bool) {
	inPreview := (m.mode == modeFiles && !m.filesDiff) ||
		m.mode == modeSearch ||
		(m.mode == modeChanges && m.changesPreview)

	if inPreview {
		if m.pv.doc == nil || m.pv.relPath == "" {
			return trayItem{}, false
		}
		lo, hi, active := m.pv.selRange()
		m.pv.selStart = -1
		if !active {
			lo, hi = m.pv.cur, m.pv.cur
		}
		ref := m.pv.doc.FormatRangeRef(lo, hi)
		body := m.pv.doc.RangeText(lo, hi)
		return trayItem{
			repo:      m.previewProjectRoot(),
			path:      m.pv.relPath,
			startLine: m.pv.doc.LineAt(lo),
			endLine:   m.pv.doc.LineAt(hi),
			ref:       ref,
			lang:      m.pv.doc.Lang,
			body:      body,
		}, true
	}

	// Diff pane (Changes, Log, or Files diff peek).
	refPath := m.cursorPath()
	if m.mode == modeFiles && m.filesDiff {
		refPath = m.pv.relPath
	}
	if refPath == "" || m.diffLen() == 0 {
		return trayItem{}, false
	}
	lo, hi, active := m.diffSelRange()
	m.dsel = -1
	if !active && m.dv != nil {
		// When no explicit visual selection is active on a diff, capture the
		// current hunk if cursor is on/in a hunk, else the cursor line.
		hs := m.dv.Hunks()
		if len(hs) > 0 {
			hIdx := m.dv.HunkAt(m.dcur)
			start := hs[hIdx]
			end := m.dv.Len() - 1
			if hIdx+1 < len(hs) {
				end = hs[hIdx+1] - 1
			}
			// Clamp huge hunks to a reasonable window around cursor if > 60 lines.
			if end-start > 60 {
				lo = max(start, m.dcur-15)
				hi = min(end, m.dcur+15)
			} else {
				lo, hi = start, end
			}
		}
	}
	startLine, endLine := 0, 0
	var lines []string
	for i := lo; i <= hi && i < m.diffLen(); i++ {
		if m.dv != nil {
			t, n := m.dv.TextAt(i)
			lines = append(lines, t)
			if n > 0 {
				if startLine == 0 {
					startLine = n
				}
				endLine = n
			}
		} else if i < len(m.diff) {
			lines = append(lines, ansi.Strip(m.diff[i]))
		}
	}
	ref := refPath
	switch {
	case startLine > 0 && endLine > startLine:
		ref = fmt.Sprintf("%s:%d-%d", refPath, startLine, endLine)
	case startLine > 0:
		ref = fmt.Sprintf("%s:%d", refPath, startLine)
	}
	lang := strings.TrimPrefix(strings.ToLower(filepath.Ext(refPath)), ".")
	if lx := lexers.Match(filepath.Base(refPath)); lx != nil && len(lx.Config().Aliases) > 0 {
		lang = lx.Config().Aliases[0]
	}
	return trayItem{
		repo:      m.rowRepo(),
		path:      refPath,
		startLine: startLine,
		endLine:   endLine,
		ref:       ref,
		lang:      lang,
		body:      strings.Join(lines, "\n"),
	}, true
}

// addToTrayPrompt captures the active snippet and asks for an optional review note.
func (m *model) addToTrayPrompt() tea.Cmd {
	it, ok := m.buildTrayItem()
	if !ok {
		m.flash = "nothing selected to add to tray"
		return nil
	}
	m.askOptional("Add to AI tray · "+it.ref, "optional note · enter add · esc cancel", "", func(m *model, note string) (tea.Model, tea.Cmd) {
		it.note = note
		m.tray = append(m.tray, it)
		m.flash = fmt.Sprintf("added to AI tray (%d item%s · ^y copy all)", len(m.tray), plural(len(m.tray)))
		return m, nil
	})
	return nil
}

// formatTrayMarkdown renders all collected tray items into one clean Markdown prompt.
func (m *model) formatTrayMarkdown() string {
	var b strings.Builder
	for i, it := range m.tray {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "### %d. `%s`\n", i+1, it.ref)
		if it.note != "" {
			fmt.Fprintf(&b, "> %s\n\n", it.note)
		}
		fence := "```"
		if strings.Contains(it.body, "```") {
			fence = "~~~~"
		}
		fmt.Fprintf(&b, "%s%s\n%s\n%s", fence, it.lang, it.body, fence)
	}
	return b.String()
}

func (m *model) copyTray() tea.Cmd {
	if len(m.tray) == 0 {
		m.flash = "AI tray is empty (press A to add)"
		return nil
	}
	n := len(m.tray)
	cmd := m.copy(m.formatTrayMarkdown())
	if !strings.HasPrefix(m.flash, "copy failed") && !strings.HasPrefix(m.flash, "no clipboard") {
		m.flash = fmt.Sprintf("copied AI tray (%d item%s)", n, plural(n))
	}
	return cmd
}

func (m *model) openTrayPicker() {
	if len(m.tray) == 0 {
		m.flash = "AI tray is empty (press A to add a snippet)"
		return
	}
	var cs []command
	cs = append(cs,
		command{
			cat:  "Tray",
			name: fmt.Sprintf("Copy all %d item%s as Markdown prompt", len(m.tray), plural(len(m.tray))),
			key:  "^y",
			run:  func(m *model) (tea.Model, tea.Cmd) { return m, m.copyTray() },
		},
		command{
			cat:  "Tray",
			name: "Clear AI tray",
			run: func(m *model) (tea.Model, tea.Cmd) {
				m.tray = nil
				m.flash = "cleared AI tray"
				return m, nil
			},
		},
	)
	for i, it := range m.tray {
		idx := i
		label := it.ref
		if it.note != "" {
			label += "  — " + it.note
		}
		cs = append(cs, command{
			cat:  fmt.Sprintf("#%d", i+1),
			name: "Remove  " + label,
			run: func(m *model) (tea.Model, tea.Cmd) {
				if idx >= 0 && idx < len(m.tray) {
					m.tray = append(m.tray[:idx], m.tray[idx+1:]...)
					m.flash = fmt.Sprintf("removed item (%d left)", len(m.tray))
					if len(m.tray) > 0 {
						m.openTrayPicker()
					}
				}
				return m, nil
			},
		})
	}
	m.openPicker(fmt.Sprintf("AI Review Tray · %d item%s", len(m.tray), plural(len(m.tray))), cs)
}
