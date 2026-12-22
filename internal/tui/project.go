package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
)

// A project can bring commands in its .hop.toml. Anyone who can change the
// repo can change them, so hop asks before running one, and asks again when
// the file changes. Trust covers that file, not the scripts it calls.

// projectRoot is the folder whose .hop.toml applies.
func projectRoot(c *actx) string {
	if c.repo != "" {
		return c.repo
	}
	if c.screen != onList {
		return c.m.viewRoot
	}
	return ""
}

func (m *model) projectActions(c *actx) []action {
	root := projectRoot(c)
	if root == "" {
		return nil
	}
	// Read fresh each time: what runs is what was hashed.
	rc := config.LoadRepoConfig(root)
	trusted := m.trust.Has(root, rc)
	var out []action
	for _, cc := range rc.Commands {
		a := m.userAction(cc, func(c *actx) tea.Cmd { return m.runCustom(c, cc) })
		a.tier = tierProject
		if !trusted {
			run := a
			a.confirm, a.suggest, a.warn = nil, nil, true
			a.run = func(c *actx) tea.Cmd { return m.askTrust(root, rc, cc, func() tea.Cmd { return m.execute(run, c) }) }
		}
		out = append(out, a)
	}
	return out
}

func (m *model) askTrust(root string, rc config.RepoConfig, cc config.Command, run func() tea.Cmd) tea.Cmd {
	n := len(rc.Commands)
	m.openPicker(filepath.Base(root)+"/"+config.RepoFile+" can run anything as you. Trust it?", []command{
		{name: "Read " + config.RepoFile + " first", run: func(m *model) (tea.Model, tea.Cmd) {
			return m, m.edit(root, config.RepoFile, 1)
		}},
		{name: fmt.Sprintf("Trust its %d command%s, and run  %s", n, plural(n), plainText(cc.Run)), warn: true, run: func(m *model) (tea.Model, tea.Cmd) {
			if err := m.trust.Add(root, rc); err != nil {
				m.flash = "could not save the trust: " + err.Error()
				return m, nil
			}
			return m, run()
		}},
		{name: "Don't run it", run: func(m *model) (tea.Model, tea.Cmd) { return m, nil }},
	})
	return nil
}

// plainText makes text from a file safe to show on one line: no terminal
// codes, and nothing that reorders what you read.
func plainText(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "\n", " ⏎ ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return '�'
		}
		return r
	}, s)
}
