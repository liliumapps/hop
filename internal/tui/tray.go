package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/alecthomas/chroma/v2/lexers"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/herdr"
	"github.com/liliumapps/hop/internal/launch"
	"github.com/liliumapps/hop/internal/review"
)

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
func (m *model) buildTrayItem() (review.Note, bool) {
	inPreview := (m.mode == modeFiles && !m.filesDiff) ||
		m.mode == modeSearch ||
		(m.mode == modeChanges && m.changesPreview)

	if inPreview {
		if m.pv.doc == nil || m.pv.relPath == "" {
			return review.Note{}, false
		}
		lo, hi, active := m.pv.selRange()
		m.pv.selStart = -1
		if !active {
			lo, hi = m.pv.cur, m.pv.cur
		}
		ref := m.pv.doc.FormatRangeRef(lo, hi)
		body := m.pv.doc.RangeText(lo, hi)
		return review.Note{
			Repo: m.previewProjectRoot(),
			Ref:  ref,
			Lang: m.pv.doc.Lang,
			Body: body,
		}, true
	}

	// Diff pane (Changes, Log, or Files diff peek).
	refPath := m.cursorPath()
	if m.mode == modeFiles && m.filesDiff {
		refPath = m.pv.relPath
	}
	if refPath == "" || m.diffLen() == 0 {
		return review.Note{}, false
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
	ref, lang, body := m.diffSnippet(refPath, lo, hi)
	if body == "" {
		return review.Note{}, false
	}
	return review.Note{Repo: m.rowRepo(), Ref: ref, Lang: lang, Body: body}, true
}

// diffSnippet returns rows lo..hi of the diff as code to paste: where it is
// ("path:3-9"), the language of its code block, and the text.
func (m *model) diffSnippet(path string, lo, hi int) (ref, lang, body string) {
	lang = strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if lx := lexers.Match(filepath.Base(path)); lx != nil && len(lx.Config().Aliases) > 0 {
		lang = lx.Config().Aliases[0]
	}
	if m.dv == nil {
		var lines []string
		for i := max(0, lo); i <= hi && i < len(m.diff); i++ {
			lines = append(lines, ansi.Strip(m.diff[i]))
		}
		return path, lang, strings.Join(lines, "\n")
	}
	body, first, last, patch := m.dv.Snippet(lo, hi)
	if patch {
		lang = "diff"
	}
	switch {
	case last > first:
		path = fmt.Sprintf("%s:%d-%d", path, first, last)
	case first > 0:
		path = fmt.Sprintf("%s:%d", path, first)
	}
	return path, lang, body
}

// addToTrayPrompt captures the active snippet and asks what to say about it.
func (m *model) addToTrayPrompt() tea.Cmd {
	it, ok := m.buildTrayItem()
	if !ok {
		m.flash = "nothing selected to add"
		return nil
	}
	m.askOptional("Feedback on "+it.Ref, "what should change? · enter add · esc cancel", "", func(m *model, note string) (tea.Model, tea.Cmd) {
		it.Note = note
		m.saved(m.rev.AddNote(it))
		if m.flash == "" {
			n := len(m.rev.Notes())
			m.flash = fmt.Sprintf("added to the prompt (%d note%s)  ·  a send to agent  ·  ^y copy", n, plural(n))
		}
		return m, nil
	})
	return nil
}

// formatNotes renders notes as one Markdown prompt.
func formatNotes(notes []review.Note) string {
	var b strings.Builder
	for i, it := range notes {
		if i > 0 {
			b.WriteString("\n\n")
		}
		fmt.Fprintf(&b, "### %d. `%s`\n", i+1, it.Ref)
		if it.Note != "" {
			fmt.Fprintf(&b, "> %s\n\n", it.Note)
		}
		fence := "```"
		if strings.Contains(it.Body, "```") {
			fence = "~~~~"
		}
		fmt.Fprintf(&b, "%s%s\n%s\n%s", fence, it.Lang, it.Body, fence)
	}
	return b.String()
}

func (m *model) copyTray() tea.Cmd {
	notes := m.rev.Notes()
	if len(notes) == 0 {
		m.flash = "no feedback yet (A adds the code under the cursor)"
		return nil
	}
	cmd := m.copy(formatNotes(notes))
	if !strings.HasPrefix(m.flash, "copy failed") && !strings.HasPrefix(m.flash, "no clipboard") {
		m.flash = fmt.Sprintf("copied the prompt (%d note%s)", len(notes), plural(len(notes)))
	}
	return cmd
}

// ---- sending to an agent ----

const agentIntro = "Please address this review feedback on the code in this repository. " +
	"Each item names a file and lines, shows the code as I saw it, and says what I want (no comment: take a second look).\n\n"

// maxPromptArg is the longest prompt passed on the command line; longer ones
// go through a file.
const maxPromptArg = 100_000

type agentMsg struct {
	repo  string
	notes []review.Note
	file  string
	err   error
}

// notesFor is the feedback on one repository.
func (m *model) notesFor(repo string) []review.Note {
	var out []review.Note
	for _, n := range m.rev.Notes() {
		if n.Repo == repo {
			out = append(out, n)
		}
	}
	return out
}

// sendToAgent hands the feedback on this repository to a coding agent.
func (m *model) sendToAgent() tea.Cmd {
	repo := m.activeProjectRoot()
	if repo == "" {
		repo = m.rowRepo()
	}
	notes := m.notesFor(repo)
	if len(notes) == 0 {
		m.flash = "no feedback on " + filepath.Base(repo) + " yet (A adds the code under the cursor)"
		return nil
	}
	var cs []command
	if m.env.Herdr != nil { // agents already at work here come first
		running, err := m.env.Herdr.Agents(repo, m.env.HerdrPane)
		if err != nil {
			m.flash = err.Error()
		}
		for _, a := range running {
			cs = append(cs, command{cat: "Running", name: a.Label(), run: func(m *model) (tea.Model, tea.Cmd) {
				return m, m.promptAgent(a, notes)
			}})
		}
	}
	choices, err := launch.Agents(m.env.Agent)
	if err != nil && len(cs) == 0 {
		m.flash = err.Error()
		return nil
	}
	if len(choices) == 1 && len(cs) == 0 {
		return m.runAgent(choices[0], repo, notes)
	}
	for _, c := range choices {
		cs = append(cs, command{cat: "Agent", name: c.Name, run: func(m *model) (tea.Model, tea.Cmd) {
			return m, m.runAgent(c, repo, notes)
		}})
	}
	m.openPicker(fmt.Sprintf("Send %d note%s to", len(notes), plural(len(notes))), cs)
	return nil
}

// agentPrompt is the notes as a prompt. A very long one goes to file instead.
func agentPrompt(notes []review.Note) (prompt, file string, err error) {
	prompt = agentIntro + formatNotes(notes)
	if len(prompt) <= maxPromptArg {
		return prompt, "", nil
	}
	f, err := os.CreateTemp("", "hop-feedback-*.md")
	if err != nil {
		return "", "", err
	}
	_, werr := f.WriteString(prompt)
	if err := errors.Join(werr, f.Close()); err != nil {
		return "", "", err
	}
	return "Please read the review feedback in " + f.Name() + " and address it.", f.Name(), nil
}

type promptedMsg struct {
	notes []review.Note
	err   error
}

// promptAgent sends the notes to an agent already running in Herdr. A file
// with a long prompt stays: the agent reads it later.
func (m *model) promptAgent(a herdr.Agent, notes []review.Note) tea.Cmd {
	prompt, _, err := agentPrompt(notes)
	if err != nil {
		m.flash = err.Error()
		return nil
	}
	h := m.env.Herdr
	m.flash = "sending…"
	return func() tea.Msg { return promptedMsg{notes, h.Prompt(a.ID, prompt)} }
}

func (m *model) finishPrompt(p promptedMsg) tea.Cmd {
	if p.err != nil {
		m.flash = p.err.Error() + ". Your notes are kept"
		return nil
	}
	m.flash = ""
	m.askToClear("Sent. ", p.notes)
	return nil
}

func (m *model) askToClear(lead string, notes []review.Note) {
	m.confirm(fmt.Sprintf("%sClear the %d note%s you sent?", lead, len(notes), plural(len(notes))), func(m *model) (tea.Model, tea.Cmd) {
		m.saved(m.rev.RemoveNotes(notes))
		return m, nil
	})
}

func (m *model) runAgent(c launch.AgentChoice, repo string, notes []review.Note) tea.Cmd {
	prompt, file, err := agentPrompt(notes)
	if err != nil {
		m.flash = err.Error()
		return nil
	}
	lc := c.Command(prompt, repo)
	if _, err := exec.LookPath(lc.Args[0]); err != nil {
		m.flash = lc.Args[0] + " not found"
		return nil
	}
	cmd := exec.Command(lc.Args[0], lc.Args[1:]...)
	cmd.Dir = repo
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return agentMsg{repo, notes, file, err} })
}

// finishAgent runs when the agent exits: the notes stay unless the user is
// done with them.
func (m *model) finishAgent(a agentMsg) tea.Cmd {
	if a.file != "" {
		_ = os.Remove(a.file)
	}
	refresh := m.refreshNow(true)
	if a.err != nil {
		m.flash = "the agent stopped: " + a.err.Error() + ". Your notes are kept"
		return refresh
	}
	m.askToClear("", a.notes)
	return refresh
}

func (m *model) openTrayPicker() {
	notes := m.rev.Notes()
	if len(notes) == 0 {
		m.flash = "no feedback yet (A adds the code under the cursor)"
		return
	}
	cs := []command{
		{cat: "Agent", name: "Send to agent…", key: "a", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.sendToAgent() }},
		{cat: "Agent", name: fmt.Sprintf("Copy all %d note%s as one prompt", len(notes), plural(len(notes))), key: "^y",
			run: func(m *model) (tea.Model, tea.Cmd) { return m, m.copyTray() }},
		{cat: "Agent", name: "Clear all notes…", warn: true, run: func(m *model) (tea.Model, tea.Cmd) {
			m.confirm(fmt.Sprintf("Delete all %d note%s?", len(notes), plural(len(notes))), func(m *model) (tea.Model, tea.Cmd) {
				m.saved(m.rev.RemoveNotes(notes))
				return m, nil
			})
			return m, nil
		}},
	}
	for i, it := range notes {
		label := it.Ref
		if it.Note != "" {
			label += "  " + it.Note
		}
		cs = append(cs, command{cat: fmt.Sprintf("#%d", i+1), name: "Remove  " + label, run: func(m *model) (tea.Model, tea.Cmd) {
			m.saved(m.rev.RemoveNotes([]review.Note{it}))
			if len(m.rev.Notes()) > 0 {
				m.openTrayPicker()
			}
			return m, nil
		}})
	}
	m.openPicker(fmt.Sprintf("Feedback for your agent · %d", len(notes)), cs)
}
