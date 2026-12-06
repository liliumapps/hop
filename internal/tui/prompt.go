package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// prompt asks for a line of text (commit message, branch name) or a yes/no
// confirmation in the two bottom lines.
type prompt struct {
	active     bool
	title      string
	hint       string
	confirm    bool // y/N instead of text
	allowEmpty bool // Enter submits even when empty (optional note)
	input      textinput.Model
	submit     func(m *model, value string) (tea.Model, tea.Cmd)
	editor     func(m *model, value string) (tea.Model, tea.Cmd) // ctrl+e, when set
	cancel     func(m *model) (tea.Model, tea.Cmd)               // esc or "no", when set
}

// ask opens a text prompt (requires non-empty input).
func (m *model) ask(title, hint, initial string, submit func(m *model, value string) (tea.Model, tea.Cmd)) {
	ti := textinput.New()
	ti.Prompt = "› "
	ti.PromptStyle = sAccent
	ti.SetValue(initial)
	ti.CursorEnd()
	ti.Focus()
	m.prompt = prompt{active: true, title: title, hint: hint, input: ti, submit: submit}
}

// askOptional opens a text prompt where pressing Enter with empty input is allowed.
func (m *model) askOptional(title, hint, initial string, submit func(m *model, value string) (tea.Model, tea.Cmd)) {
	m.ask(title, hint, initial, submit)
	m.prompt.allowEmpty = true
}

// confirm asks a yes/no question; yes runs do.
func (m *model) confirm(question string, do func(m *model) (tea.Model, tea.Cmd)) {
	m.prompt = prompt{active: true, title: question, hint: "y yes · any other key cancels", confirm: true,
		submit: func(m *model, _ string) (tea.Model, tea.Cmd) { return do(m) }}
}

func (m *model) updatePrompt(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.prompt
	if p.confirm {
		m.prompt.active = false
		if k.String() == "y" || k.String() == "Y" {
			return p.submit(m, "")
		}
		if p.cancel != nil {
			return p.cancel(m)
		}
		m.flash = "cancelled"
		return m, nil
	}
	switch k.String() {
	case "esc", "ctrl+c":
		m.prompt.active = false
		if p.cancel != nil {
			return p.cancel(m)
		}
		return m, nil
	case "ctrl+e":
		if p.editor != nil {
			m.prompt.active = false
			return p.editor(m, m.prompt.input.Value())
		}
	case "enter":
		v := strings.TrimSpace(m.prompt.input.Value())
		if v == "" && !p.allowEmpty {
			return m, nil
		}
		m.prompt.active = false
		return p.submit(m, v)
	}
	var cmd tea.Cmd
	m.prompt.input, cmd = m.prompt.input.Update(k)
	return m, cmd
}

// promptLines draws the prompt in place of the status line and footer.
func (m *model) promptLines() [2]string {
	p := m.prompt
	title := " " + sTitle.Render(p.title)
	if p.hint != "" {
		title += "   " + sDimmer.Render("("+p.hint+")")
	}
	if p.confirm {
		return [2]string{fit(title, m.width), fit(" "+sYellow.Render("y/N"), m.width)}
	}
	return [2]string{fit(title, m.width), fit(" "+p.input.View(), m.width)}
}
