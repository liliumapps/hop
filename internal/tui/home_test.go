package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/state"
)

// startIn is hop started in repo, with another repo in the index.
func startIn(t *testing.T, view string, keepOpen bool) (m *model, home, other string) {
	t.Helper()
	home, other = gitRepo(t), gitRepo(t)
	ix := place.NewIndex([]place.Place{
		{Path: home, Name: "home", Kind: place.Repo},
		{Path: other, Name: "other", Kind: place.Repo},
	}, 1, nil)
	m = newModel(Env{Index: ix, Usage: place.Usage{}, OpenDir: home, OpenView: view, KeepOpen: keepOpen})
	_, cmd := m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	drive(m, tea.Batch(cmd, m.Init()))
	return m, home, other
}

func TestStaysWhereStarted(t *testing.T) {
	for _, view := range []string{"changes", "files", "log", "search"} {
		m, home, _ := startIn(t, view, false)
		if view == "search" {
			press(m, "tab") // out of the box
		}
		press(m, "left", "backspace", "0")
		if m.quitting || !m.atHome() {
			t.Fatalf("%s: ←, backspace, or 0 left the repo", view)
		}
		if s := screenText(m); !strings.Contains(s, "All places") {
			t.Errorf("%s: 0 should say how to leave:\n%s", view, s)
		}
		press(m, "b", "b")
		if s := screenText(m); strings.Contains(s, "0 places") {
			t.Errorf("%s: the footer offers Places:\n%s", view, s)
		}
		press(m, "esc")
		if !m.quitting || m.activeProjectRoot() != home {
			t.Errorf("%s: esc should quit", view)
		}
	}
}

func TestKeepOpenStaysWhereStarted(t *testing.T) {
	m, _, _ := startIn(t, "changes", true)
	for _, k := range []string{"esc", "q"} {
		press(m, k)
		if m.quitting || !m.atHome() || m.flash != "ctrl+c quits" {
			t.Fatalf("%s: quitting=%v flash=%q", k, m.quitting, m.flash)
		}
	}
	press(m, "ctrl+c")
	if !m.quitting {
		t.Fatal("ctrl+c must quit")
	}
}

func TestBackToWhereStarted(t *testing.T) {
	for _, k := range []string{"0", "esc", "left"} {
		m, _, other := startIn(t, "changes", false)
		drive(m, m.openChanges(other))
		if m.atHome() {
			t.Fatal("the other repo is not open")
		}
		if s := screenText(m); !strings.Contains(s, "0 "+m.backName()) {
			t.Errorf("the footer does not lead back:\n%s", s)
		}
		press(m, k)
		if m.quitting || !m.atHome() {
			t.Errorf("%s should go back to the first repo", k)
		}
	}
}

func TestAllPlaces(t *testing.T) {
	m, _, _ := startIn(t, "files", false)
	drive(m, m.openViewByID("__places__")) // the name in the top bar
	if m.mode != modeList || len(m.items) != 2 || m.confined() {
		t.Fatalf("mode=%v items=%d", m.mode, len(m.items))
	}

	ws := place.Place{Path: "/w", Name: "w", Kind: place.Group}
	ix := place.NewIndex([]place.Place{ws,
		{Path: "/w/a", Name: "a", Kind: place.Repo, Parent: "/w"},
		{Path: "/x/far", Name: "far", Kind: place.Repo}}, 1, nil)
	m = newModel(Env{Index: ix, Usage: place.Usage{}, Scope: &ws})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	press(m, "ctrl+k")
	typeText(m, "all places")
	press(m, "enter")
	if m.confined() || !strings.Contains(screenText(m), "far") {
		t.Fatalf("still confined:\n%s", screenText(m))
	}
	press(m, "ctrl+k")
	typeText(m, "all places")
	if strings.Contains(screenText(m), "All places") {
		t.Error("All places is offered where it does nothing")
	}
}

func TestRestoreStaysInsideTheFolder(t *testing.T) {
	outside := gitRepo(t)
	ws := place.Place{Path: t.TempDir(), Name: "w", Kind: place.Group}
	inside := filepath.Join(ws.Path, "in")
	if err := os.Rename(gitRepo(t), inside); err != nil {
		t.Fatal(err)
	}
	ix := place.NewIndex([]place.Place{ws, {Path: inside, Name: "in", Kind: place.Repo, Parent: ws.Path}}, 1, nil)
	for repo, open := range map[string]bool{inside: true, outside: false} {
		m := newModel(Env{Index: ix, Usage: place.Usage{}, Scope: &ws})
		m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
		drive(m, m.restoreStart(&state.Start{Repo: repo, View: "files"}))
		if got := m.activeProjectRoot() == repo; got != open {
			t.Errorf("reopened %s: %v", repo, got)
		}
	}
}
