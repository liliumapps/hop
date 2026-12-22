package tui

import (
	"context"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/plugins"
)

// Events tell [[hook]] commands and hop.on() what happened. Code calls emit;
// after each update the events go out. Whatever a script starts from an event
// is quiet: it causes no events, so hooks cannot set each other off.

type hookMsg struct {
	event string
	err   error
}

func (m *model) emit(e plugins.Event) { m.events = append(m.events, e) }

// afterUpdate notices an opened repo, sends events, and shows a script's
// question that waited for the prompt or palette to close.
func (m *model) afterUpdate() tea.Cmd {
	open := ""
	if m.mode != modeList && m.viewIsGit && len(m.repos) <= 1 {
		open = m.viewRoot
	}
	if open != m.opened {
		m.opened = open
		if open != "" {
			m.emit(plugins.Event{Name: "repo.opened", Repo: open, OK: true})
		}
	}
	return tea.Batch(m.sendEvents(), m.nextJSCall())
}

func (m *model) sendEvents() tea.Cmd {
	if len(m.events) == 0 {
		return nil
	}
	var cmds []tea.Cmd
	var wait []plugins.Event
	for _, e := range m.events {
		// The repo's status is being read: tell the hook once it is known.
		rs := m.states[e.Repo]
		if e.Name != "repo.removed" && rs != nil && rs.loading {
			wait = append(wait, e)
			continue
		}
		e.Context = m.contextFor(e.Repo)
		for _, h := range m.env.Hooks {
			if h.On == e.Name && m.matches(h.When, e.Context) {
				cmds = append(cmds, m.runHook(h, e))
			}
		}
		if m.js == nil && m.jsStarting {
			m.jsEvents = append(m.jsEvents, e)
			continue
		}
		cmds = append(cmds, m.sendJSEvent(e))
	}
	m.events = wait
	return tea.Batch(cmds...)
}

func (m *model) sendJSEvent(e plugins.Event) tea.Cmd {
	if m.js == nil || !m.js.Listens(e.Name) {
		return nil
	}
	h := m.js
	run := h.NewRun()
	m.jsRuns[run] = &jsRun{name: e.Name, repo: e.Repo, hook: true, quiet: true}
	return func() tea.Msg { return jsDoneMsg{run, h.Emit(run, e)} }
}

func (m *model) runHook(h config.Hook, e plugins.Event) tea.Cmd {
	sem := m.sem
	dir := e.Repo
	if dir == "" || e.Name == "repo.removed" {
		dir, _ = os.UserHomeDir()
	}
	env := append(os.Environ(), e.Env()...)
	return func() tea.Msg {
		sem <- struct{}{}
		defer func() { <-sem }()
		_, err := runShell(context.Background(), h.Run, dir, env)
		return hookMsg{e.Name, err}
	}
}
