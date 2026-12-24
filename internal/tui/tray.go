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

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/herdr"
	"github.com/liliumapps/hop/internal/launch"
	"github.com/liliumapps/hop/internal/review"
)

// maxHunkRows is the most of a hunk that a comment on it quotes.
const maxHunkRows = 60

// noteHere is an empty comment on what is selected: the lines, the line or
// hunk under the cursor, or from a list of files the whole file.
func (m *model) noteHere() (review.Note, bool) {
	n := review.Note{Repo: m.commentRepo(), Path: m.currentFile()}
	if n.Path == "" {
		return review.Note{}, false
	}
	n.Ref = n.Path
	if r, ok := m.currentRow(); !m.paneFocused() && (m.mode == modeFiles || m.mode == modeSearch || ok && r.isFile()) {
		return n, true
	}

	if m.commentsOnPreview() {
		d := m.pv.doc
		if d == nil || d.Len() == 0 {
			return n, true
		}
		lo, hi, _ := m.pv.selRange()
		lo, hi = d.SourceRows(lo, hi)
		body := d.RangeText(lo, hi)
		n.Ref = d.FormatRangeRef(lo, hi)
		if strings.TrimSpace(body) == "" && n.Ref == n.Path {
			return n, true // a picture
		}
		n.Lang, n.Body = d.Lang, body
		for i := hi; i >= lo; i-- {
			if text, line := d.TextAt(i); line > 0 || d.NumWidth == 0 {
				n.Code, n.Line = strings.TrimSpace(text), line
				break
			}
		}
		return n, true
	}

	lo, hi, selected := m.diffSelRange()
	if m.dv == nil {
		if m.diffLen() > 0 {
			_, n.Lang, n.Body = m.diffSnippet(n.Path, lo, hi)
		}
		return n, true
	}
	if first, last, ok := m.dv.HunkRows(m.dcur); ok && !selected {
		lo, hi = first, min(last, first+maxHunkRows-1)
	}
	for hi > lo {
		if _, ok := m.dv.CodeAt(hi); ok {
			break
		}
		hi--
	}
	code, ok := m.dv.CodeAt(hi)
	if !ok {
		return n, true // the file's heading
	}
	n.Ref, n.Lang, n.Body = m.diffSnippet(n.Path, lo, hi)
	n.Code = strings.TrimSpace(code)
	_, n.Line = m.dv.TextAt(hi)
	n.Old = m.dv.KindAt(hi) == diffview.Del
	return n, true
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

// formatNotes renders notes as one Markdown prompt.
func formatNotes(notes []review.Note) string {
	var b strings.Builder
	item := 0
	for i := 0; i < len(notes); i++ {
		it := notes[i]
		item++
		if item > 1 {
			b.WriteString("\n\n")
		}
		refs := "`" + it.Ref + "`"
		for it.WholeFile() && i+1 < len(notes) && notes[i+1].WholeFile() && notes[i+1].Repo == it.Repo && notes[i+1].Ref != notes[i].Ref && notes[i+1].Note == it.Note {
			i++ // one comment on several files
			refs += ", `" + notes[i].Ref + "`"
		}
		fmt.Fprintf(&b, "### %d. %s\n", item, refs)
		if it.Note != "" {
			fmt.Fprintf(&b, "> %s\n", strings.ReplaceAll(it.Note, "\n", "\n> "))
		}
		if it.Body == "" { // about the whole file
			continue
		}
		if it.Note != "" {
			b.WriteString("\n")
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
		m.flash = "no feedback yet (A comments on the line under the cursor)"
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
	"Each item names a file, with lines and the code as I saw it unless it is about the whole file, and says what I want (no comment: take a second look).\n\n"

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
		m.flash = "no feedback on " + filepath.Base(repo) + " yet (A comments on the line under the cursor)"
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
		m.flash = "no feedback yet (A comments on the line under the cursor)"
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
			label += "  " + strings.ReplaceAll(it.Note, "\n", " ")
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
