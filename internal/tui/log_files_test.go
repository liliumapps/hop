package tui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/diffview"
)

func treeText(m *model) (out []string) {
	for _, r := range m.ft.rows {
		out = append(out, strings.Repeat(" ", r.depth)+r.name)
	}
	return out
}

func TestFileNodesJoinFolders(t *testing.T) {
	var fs []diffview.FileDiff
	for _, p := range []string{"README.md", "a/b/c/one.go", "a/b/c/two.go", "a/z.go", "src/only/x.go"} {
		fs = append(fs, diffview.FileDiff{Path: p, Diff: &diffview.Diff{Added: 1}})
	}
	ft := fileTree{root: newFileNodes(fs), folded: map[string]bool{}}
	ft.layout()
	m := &model{ft: ft}
	want := []string{"README.md", "a", " b/c", "  one.go", "  two.go", " z.go", "src/only", " x.go"}
	if got := treeText(m); !slices.Equal(got, want) {
		t.Errorf("tree: %q", got)
	}
	if s := ft.root[1].stat; s.Added != 3 {
		t.Errorf("a has +%d", s.Added)
	}
}

func treeModel(t *testing.T) (m *model, repo string) {
	t.Helper()
	m, repo = compareModel(t)
	lines := strings.Join(numbered(40), "\n") + "\n"
	write(t, repo, "lib/deep/a.go", lines)
	write(t, repo, "lib/deep/b.go", lines)
	write(t, repo, "zed.txt", lines)
	gitIn(t, repo, "rm", "-q", "one.txt")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "many")
	reload(m)
	openLog(t, m, "many")
	return m, repo
}

func cur(m *model) string { return m.ft.rows[m.ft.cur].path }

func TestLogFileTree(t *testing.T) {
	m, _ := treeModel(t)
	if got := treeText(m); !slices.Equal(got, []string{"lib/deep", " a.go", " b.go", "one.txt", "zed.txt"}) {
		t.Fatalf("tree: %q", got)
	}
	has(t, m, "FILES  4", "▾ lib/deep", "A a.go", "D one.txt", "tab files")

	press(m, "tab")
	if !m.treeFocused() || cur(m) != "lib/deep/a.go" {
		t.Fatalf("tab: focused %v on %q", m.treeFocused(), cur(m))
	}
	press(m, "down")
	if cur(m) != "lib/deep/b.go" || m.cursorPath() != "lib/deep/b.go" || m.dscroll == 0 {
		t.Errorf("down: %q, diff on %q", cur(m), m.cursorPath())
	}
	press(m, "o")
	if ns := strings.Join(names(m.pal.shown), "\n"); !strings.Contains(ns, "Restore b.go from") || strings.Contains(ns, "Cherry-pick") {
		t.Errorf("file menu: %s", ns)
	}
	press(m, "esc", "enter")
	if !m.focusDiff {
		t.Error("enter on a file goes to the diff")
	}
	press(m, "}", "}") // the tree follows the diff
	has(t, m, "FILES")
	if cur(m) != "zed.txt" {
		t.Errorf("after two files down: %q", cur(m))
	}
	press(m, "esc")
	if !m.treeFocused() {
		t.Error("esc goes back to the tree")
	}
	press(m, "home", "enter")
	if got := treeText(m); !slices.Equal(got, []string{"lib/deep", "one.txt", "zed.txt"}) || m.cursorPath() != "" {
		t.Errorf("folded: %q, file %q", got, m.cursorPath())
	}
	press(m, "right", "down", "left")
	if cur(m) != "lib/deep" {
		t.Errorf("left goes to the folder: %q", cur(m))
	}
	press(m, "esc")
	if !m.listFocused() || m.mode != modeLog {
		t.Error("esc goes back to the commits")
	}
	press(m, "down")
	if got := treeText(m); !slices.Equal(got, []string{"two.txt"}) {
		t.Errorf("next commit: %q", got)
	}
}

func TestLogFileTreeMouseAndSize(t *testing.T) {
	m, _ := treeModel(t)
	at := func(text string) int {
		for y, l := range strings.Split(screenText(m), "\n") {
			if strings.Contains(l, text) && strings.Index(l, text) < 40 {
				return y
			}
		}
		t.Fatalf("%q is not on screen:\n%s", text, screenText(m))
		return 0
	}
	click := func(y int, b tea.MouseButton) {
		_, cmd := m.Update(tea.MouseMsg{X: 8, Y: y, Button: b, Action: tea.MouseActionPress})
		drive(m, cmd)
	}
	click(at("D one.txt"), tea.MouseButtonLeft)
	if !m.treeFocused() || m.cursorPath() != "one.txt" {
		t.Errorf("click: focused %v, %q", m.treeFocused(), m.cursorPath())
	}
	click(at("▾ lib/deep"), tea.MouseButtonLeft)
	has(t, m, "▸ lib/deep")
	click(at("▸ lib/deep"), tea.MouseButtonLeft)
	click(at("add two"), tea.MouseButtonLeft)
	if r, _ := m.currentRow(); !m.listFocused() || r.commit.Subject != "add two" {
		t.Errorf("click on a commit: %+v", r)
	}
	openLog(t, m, "many")
	for range 3 {
		click(at("FILES"), tea.MouseButtonWheelDown)
	}
	if !m.listFocused() || m.cursorPath() != "zed.txt" {
		t.Errorf("wheel: %q", m.cursorPath())
	}

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 12})
	if strings.Contains(screenText(m), "FILES") {
		t.Error("a short terminal has no room for the tree")
	}
	press(m, "tab")
	if !m.focusDiff {
		t.Error("tab goes to the diff without a tree")
	}
}

func TestFileTreeLeavesTheSelectedCommitOnScreen(t *testing.T) {
	m, repo := treeModel(t)
	for range 30 {
		gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "empty")
	}
	reload(m)
	openLog(t, m, "many")
	has(t, m, "many", "FILES  4", "zed.txt")
	if n := len(strings.Split(screenText(m), "\n")); n != 30 {
		t.Errorf("the screen has %d rows", n)
	}
}

func TestCompareHasTheFileTree(t *testing.T) {
	m, repo := treeModel(t)
	drive(m, m.showComparison(repo, &comparison{src: "feature", dst: "main"}))
	has(t, m, "all changes", "FILES  4", "▾ lib/deep", "two.txt")
	press(m, "s")
	if got := treeText(m); !slices.Equal(got, []string{"main.txt"}) {
		t.Errorf("swapped: %q", got)
	}
	press(m, "1", "3")
	has(t, m, "main.txt")
}

func TestFileTreeKeepsItsPlace(t *testing.T) {
	m, repo := treeModel(t)
	gitIn(t, repo, "commit", "-q", "--allow-empty", "-m", "empty")
	reload(m)
	top := -1
	for _, subject := range []string{"empty", "many", "add two"} {
		openLog(t, m, subject)
		y := slices.IndexFunc(strings.Split(screenText(m), "\n"), func(l string) bool { return strings.Contains(l, "FILES") })
		if top < 0 {
			top = y
		}
		if y < 0 || y != top {
			t.Errorf("%s: the files start on row %d, not %d", subject, y, top)
		}
	}
	openLog(t, m, "empty")
	has(t, m, "FILES  0")
	press(m, "tab")
	if !m.focusDiff {
		t.Error("tab skips an empty tree")
	}
}
