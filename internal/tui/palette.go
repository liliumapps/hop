package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/git"
)

// The command palette (/) lists every action of the current screen as
// "Category  Command". Typing matches categories and commands together, so
// "stash" lists the Stash commands and "stash pop" finds one.

type command struct {
	cat     string
	name    string
	key     string // shown as a hint; "" for palette-only actions
	warn    bool   // asks before running
	minor   bool   // listed only once something is typed
	suggest bool   // fits the current state; listed first
	run     func(m *model) (tea.Model, tea.Cmd)
}

type palette struct {
	open  bool
	title string
	input textinput.Model
	all   []command
	shown []command
	cur   int
	off   int

	more    int  // commands left out until something is typed
	grouped bool // ordered by category while nothing is typed

	typed func(text string) command // a row for the typed text itself (pickers)
	note  string                    // why the typed text was refused

	onCancel func(m *model) (tea.Model, tea.Cmd) // esc, when set (pickers)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// ---- prompts behind commands ----

func (m *model) commitPrompt(repo string, amend bool) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) {
		title, initial := "Commit to "+m.branchOf(repo), ""
		if amend {
			title = "Amend the last commit"
			initial = strings.SplitN(git.LastMessage(context.Background(), repo), "\n", 2)[0]
		} else if rs := m.states[repo]; rs != nil {
			s, _, _, _ := rs.st.Counts()
			title = fmt.Sprintf("Commit %d staged file%s to %s", s, plural(s), m.branchOf(repo))
		}
		m.ask(title, "enter commit · ctrl+e full message in your editor · esc cancel", initial, func(m *model, msg string) (tea.Model, tea.Cmd) {
			return m, m.commit(repo, msg, amend, false)
		})
		m.prompt.editor = func(m *model, summary string) (tea.Model, tea.Cmd) {
			if amend && summary == initial {
				summary = git.LastMessage(context.Background(), repo)
			}
			return m, m.commitInEditor(repo, summary, amend)
		}
		return m, nil
	}
}

type editedMsg struct {
	repo  string
	file  string
	amend bool
	err   error
}

// commitInEditor opens git's editor on the message, then commits what was saved.
func (m *model) commitInEditor(repo, start string, amend bool) tea.Cmd {
	f, err := os.CreateTemp("", "hop-COMMIT_EDITMSG-*")
	if err != nil {
		m.flash = err.Error()
		return nil
	}
	fmt.Fprintf(f, "%s\n\n# Write the commit message. Lines starting with # are ignored.\n# An empty message cancels the commit.\n", start)
	f.Close()
	editor := git.Editor(context.Background(), repo)
	cmd := exec.Command("sh", "-c", editor+` "$1"`, "hop-editor", f.Name())
	cmd.Dir = repo
	name := f.Name()
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return editedMsg{repo, name, amend, err} })
}

// finishEdited commits the message saved in the editor.
func (m *model) finishEdited(e editedMsg) tea.Cmd {
	b, rerr := os.ReadFile(e.file)
	os.Remove(e.file)
	if e.err != nil || rerr != nil {
		m.flash = "commit cancelled: the editor failed"
		return nil
	}
	msg := git.CleanMessage(string(b))
	if msg == "" {
		m.flash = "commit cancelled: empty message"
		return nil
	}
	return m.commit(e.repo, msg, e.amend, false)
}

func (m *model) commitAllPrompt(repo string) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) {
		m.ask("Stage everything and commit to "+m.branchOf(repo), "enter commit · esc cancel", "", func(m *model, msg string) (tea.Model, tea.Cmd) {
			return m, m.commit(repo, msg, false, true)
		})
		return m, nil
	}
}

func (m *model) commit(repo, msg string, amend, all bool) tea.Cmd {
	m.state(repo).busy = "commit"
	j, spin := m.startJob("Committing  "+filepath.Base(repo), 1)
	id := j.id
	return tea.Batch(spin, func() tea.Msg {
		ctx := context.Background()
		if all {
			if err := git.StageAll(ctx, repo); err != nil {
				return opMsg{dir: repo, what: "committed", err: err, job: id}
			}
		}
		hash, err := git.MakeCommit(ctx, repo, msg, amend)
		what := "committed " + hash
		if amend {
			what = "amended " + hash
		}
		return opMsg{dir: repo, what: what, err: err, job: id}
	})
}

func (m *model) stashPrompt(repo string, stagedOnly bool) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) {
		title := "Stash all changes (with untracked files)"
		if stagedOnly {
			title = "Stash the staged changes"
		}
		m.ask(title, "a short name · enter stash · esc cancel", "", func(m *model, name string) (tea.Model, tea.Cmd) {
			return m, m.op(repo, "stashed", func(ctx context.Context) error { return git.StashPush(ctx, repo, name, stagedOnly) })
		})
		return m, nil
	}
}

// pushQuestion asks before pushing, naming the first commits that will go.
func (m *model) pushQuestion(repo string, n int, setUpstream bool) string {
	q := fmt.Sprintf("Push %d commit%s from %s?", n, plural(n), m.branchOf(repo))
	if setUpstream {
		q = fmt.Sprintf("Push %s to origin and track it?", m.branchOf(repo))
	}
	if g := m.gits[repo]; g != nil && n > 0 {
		var subj []string
		for _, c := range g.commits {
			if g.unpushed[c.Hash] && len(subj) < 3 {
				subj = append(subj, c.Subject)
			}
		}
		if len(subj) > 0 {
			q += "  " + strings.Join(subj, " · ")
		}
	}
	return q
}

func (m *model) branchOf(repo string) string {
	if rs := m.states[repo]; rs != nil && rs.st.Branch != "" {
		return rs.st.Branch
	}
	return "HEAD"
}

func (m *model) openRemote(repo, path string, line int) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) {
		u, err := git.RemoteURL(context.Background(), repo, path, line)
		if err == nil {
			err = git.OpenURL(u)
		}
		if err != nil {
			m.flash = err.Error()
		} else {
			m.flash = "opened " + u
		}
		return m, nil
	}
}

// terminal opens a terminal window in dir.
func (m *model) terminal(dir string) tea.Cmd {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		app := "Terminal"
		for _, a := range []string{"iTerm", "Ghostty", "WezTerm", "Warp"} {
			if _, err := os.Stat("/Applications/" + a + ".app"); err == nil {
				app = a
				break
			}
		}
		c = exec.Command("open", "-a", app, dir)
	default:
		for _, t := range []string{os.Getenv("TERMINAL"), "x-terminal-emulator", "gnome-terminal", "konsole", "xterm"} {
			if t != "" {
				if _, err := exec.LookPath(t); err == nil {
					c = exec.Command(t)
					c.Dir = dir
					break
				}
			}
		}
	}
	if c == nil {
		m.flash = "no terminal found"
		return nil
	}
	if err := c.Start(); err != nil {
		m.flash = err.Error()
		return nil
	}
	go func() { _ = c.Wait() }()
	m.flash = "opened a terminal in " + filepath.Base(dir)
	return nil
}

// ---- palette mechanics ----

// isPaletteKey reports whether key opens the command palette on the current screen.
// ctrl+k works everywhere; ":" works in repo views; "/" works in the list when empty.
func (m *model) isPaletteKey(key string) bool {
	switch key {
	case "ctrl+k":
		return true
	case ":":
		return m.mode != modeList
	case "/":
		return m.mode == modeList && m.input.Value() == ""
	}
	return false
}

func (m *model) openPalette() {
	m.openPicker("Commands", m.commands())
	m.pal.grouped = true
	m.filterPalette()
}

// openPicker shows the palette with a given list (also used for branches).
func (m *model) openPicker(title string, cs []command) {
	m.openPickerAt(title, cs, 0)
}

func (m *model) openPickerAt(title string, cs []command, cur int) {
	ti := newInput()
	ti.Prompt = "/ "
	ti.PromptStyle = sAccent
	ti.Placeholder = "filter…"
	if title == "Commands" {
		ti.Placeholder = "type a command or category"
	}
	ti.Focus()
	m.pal = palette{open: true, title: title, input: ti, all: cs, cur: max(0, cur)}
	m.filterPalette()
	m.keepPaletteInView()
}

// paletteScore ranks a command for the query words; lower is better, -1 is no match.
func paletteScore(c command, words []string) int {
	if len(words) == 0 {
		if c.suggest {
			return 0
		}
		return 1
	}
	cat, name := strings.ToLower(c.cat), strings.ToLower(c.name)
	hay := cat + " " + name
	all := func(in string, ws []string) bool {
		for _, w := range ws {
			if !strings.Contains(in, w) {
				return false
			}
		}
		return true
	}
	switch {
	case strings.HasPrefix(cat, words[0]) && all(name, words[1:]):
		return 0
	case all(name, words):
		return 1
	case all(hay, words):
		return 2
	case subseq(hay, strings.Join(words, "")):
		return 3
	}
	return -1
}

func (m *model) filterPalette() {
	words := strings.Fields(strings.ToLower(m.pal.input.Value()))
	type scored struct {
		c command
		s int
	}
	var list []scored
	m.pal.more = 0
	for _, c := range m.pal.all {
		if len(words) == 0 && m.pal.grouped && c.minor && !c.suggest {
			m.pal.more++
			continue
		}
		if s := paletteScore(c, words); s >= 0 {
			list = append(list, scored{c, s})
		}
	}
	// Stable by score, keeping the authored order within a score.
	m.pal.shown = m.pal.shown[:0]
	for s := 0; s <= 3; s++ {
		for _, x := range list {
			if x.s == s {
				m.pal.shown = append(m.pal.shown, x.c)
			}
		}
	}
	if len(words) == 0 && m.pal.grouped {
		sort.SliceStable(m.pal.shown, func(i, j int) bool {
			a, b := m.pal.shown[i], m.pal.shown[j]
			if a.suggest != b.suggest {
				return a.suggest
			}
			return catRank(a.cat) < catRank(b.cat)
		})
	}
	if text := strings.TrimSpace(m.pal.input.Value()); text != "" && m.pal.typed != nil {
		if i := slices.IndexFunc(m.pal.shown, func(c command) bool { return c.name == text }); i >= 0 {
			c := m.pal.shown[i]
			m.pal.shown = slices.Insert(slices.Delete(m.pal.shown, i, i+1), 0, c)
		} else {
			m.pal.shown = append(m.pal.shown, m.pal.typed(text))
		}
	}
	m.pal.cur = max(0, min(m.pal.cur, len(m.pal.shown)-1))
	m.keepPaletteInView()
}

// catOrder is the palette's order: what you do most first, hop itself last.
var catOrder = []string{"Go", "Review", "Stage", "Commit", "Agent", "Resolve", "Sync", "Branch", "History", "Stash", "Worktree", "Workspace", "Files", "Search", "Preview", "Copy", "Open", "View", "Top bar"}

func catRank(cat string) int {
	for i, c := range catOrder {
		if c == cat {
			return i
		}
	}
	if cat == "hop" {
		return len(catOrder) + 1
	}
	return len(catOrder) // custom commands
}

func (m *model) paletteMaxRows() int {
	maxH := max(7, m.height-6)
	n := len(m.pal.shown)
	return max(1, min(max(1, n), maxH-6))
}

func (m *model) keepPaletteInView() {
	rows := m.paletteMaxRows()
	n := len(m.pal.shown)
	if n == 0 {
		m.pal.cur, m.pal.off = 0, 0
		return
	}
	m.pal.cur = max(0, min(m.pal.cur, n-1))
	if m.pal.cur < m.pal.off {
		m.pal.off = m.pal.cur
	}
	if m.pal.cur >= m.pal.off+rows {
		m.pal.off = m.pal.cur - rows + 1
	}
	m.pal.off = max(0, min(m.pal.off, max(0, n-rows)))
}

func subseq(hay, needle string) bool {
	if strings.Contains(hay, needle) {
		return true
	}
	i := 0
	for j := 0; j < len(hay) && i < len(needle); j++ {
		if hay[j] == needle[i] {
			i++
		}
	}
	return i == len(needle)
}

func (m *model) updatePalette(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	n := len(m.pal.shown)
	switch k.String() {
	case "esc", "ctrl+c":
		m.pal.open = false
		if c := m.pal.onCancel; c != nil {
			return c(m)
		}
		return m, nil
	case "up", "ctrl+p", "ctrl+k", "shift+tab":
		m.pal.cur = max(0, m.pal.cur-1)
		m.keepPaletteInView()
		return m, nil
	case "down", "ctrl+n", "ctrl+j", "tab":
		m.pal.cur = max(0, min(n-1, m.pal.cur+1))
		m.keepPaletteInView()
		return m, nil
	case "pgup":
		m.pal.cur = max(0, m.pal.cur-10)
		m.keepPaletteInView()
		return m, nil
	case "pgdown":
		m.pal.cur = max(0, min(n-1, m.pal.cur+10))
		m.keepPaletteInView()
		return m, nil
	case "enter":
		if m.pal.cur >= 0 && m.pal.cur < n {
			m.pal.open = false
			return m.pal.shown[m.pal.cur].run(m)
		}
		return m, nil
	}
	before := m.pal.input.Value()
	var cmd tea.Cmd
	m.pal.input, cmd = m.pal.input.Update(k)
	if m.pal.input.Value() != before {
		m.pal.cur, m.pal.off, m.pal.note = 0, 0, ""
		m.filterPalette()
	}
	return m, cmd
}

func (m *model) paletteMouse(e tea.MouseMsg) (tea.Model, tea.Cmd) {
	n := len(m.pal.shown)
	switch e.Button {
	case tea.MouseButtonWheelUp:
		m.pal.cur = max(0, m.pal.cur-1)
		m.keepPaletteInView()
	case tea.MouseButtonWheelDown:
		m.pal.cur = max(0, min(n-1, m.pal.cur+1))
		m.keepPaletteInView()
	case tea.MouseButtonLeft:
		if e.Action != tea.MouseActionPress {
			return m, nil
		}
		w := min(80, m.width-4)
		x0 := (m.width - w) / 2
		rows := m.paletteMaxRows()
		if e.X < x0 || e.X >= x0+w || e.Y < 2 || e.Y >= 2+rows+6 {
			m.pal.open = false
			if c := m.pal.onCancel; c != nil {
				return c(m)
			}
			return m, nil
		}
		idx := m.pal.off + (e.Y - 5)
		if e.Y >= 5 && e.Y < 5+rows && idx >= 0 && idx < n {
			m.pal.open = false
			return m.pal.shown[idx].run(m)
		}
	}
	return m, nil
}

const catW = 10

// paletteBox draws the palette as a bordered box w columns wide.
func (m *model) paletteBox(w, maxH int) []string {
	border := sBox
	inner := w - 2
	side := border.Render("│")
	sepLine := border.Render("├") + sDivider.Render(strings.Repeat("─", inner)) + border.Render("┤")
	var out []string
	title := " " + m.pal.title + " "
	out = append(out, border.Render("╭─")+sTitle.Render(title)+border.Render(strings.Repeat("─", max(0, inner-1-lipgloss.Width(title)))+"╮"))
	out = append(out, side+fit("  "+m.pal.input.View(), inner)+side)
	out = append(out, sepLine)
	n := len(m.pal.shown)
	rows := max(1, min(max(1, n), maxH-6))
	m.keepPaletteInView()
	off := m.pal.off
	if n == 0 {
		out = append(out, side+fit("  "+sDim.Render("no matching command"), inner)+side)
	}
	for i := off; i < min(n, off+rows); i++ {
		c := m.pal.shown[i]
		hint := c.key
		hintStyle := sDimmer
		if c.warn {
			hint, hintStyle = "⚠", sYellow
		}
		nameW := inner - 2 - catW - lipgloss.Width(hint) - 3
		sel := i == m.pal.cur
		cat := c.cat
		if i > off && m.pal.shown[i-1].cat == cat && m.pal.grouped {
			cat = "" // named on the row above
		}
		segs := []seg{rowCursor(sel, true), {fit(cat, catW), sDim}, {fit(c.name, max(4, nameW)), plain}, {" " + hint + "  ", hintStyle}}
		out = append(out, side+line(inner, sel, segs...)+side)
	}
	out = append(out, sepLine)
	hint := fmt.Sprintf("  %d item%s  ·  ↑↓ move  ·  enter select  ·  esc close", n, plural(n))
	if m.pal.more > 0 {
		hint = fmt.Sprintf("  %d items, type to search %d more  ·  ↑↓ move  ·  enter select  ·  esc close", n, m.pal.more)
	}
	foot := sDim.Render(hint)
	if m.pal.note != "" {
		foot = sRed.Render("  " + m.pal.note)
	}
	out = append(out, side+fit(foot, inner)+side)
	out = append(out, border.Render("╰"+strings.Repeat("─", inner)+"╯"))
	return out
}

// overlay draws box over base (a full frame) at column x, row y.
func overlay(base string, box []string, x, y, width int) string {
	lines := strings.Split(base, "\n")
	bw := 0
	if len(box) > 0 {
		bw = lipgloss.Width(box[0])
	}
	for i, b := range box {
		r := y + i
		if r < 0 || r >= len(lines) {
			continue
		}
		l := fit(lines[r], width)
		lines[r] = ansi.Cut(l, 0, x) + "\x1b[0m" + b + ansi.Cut(l, x+bw, width)
	}
	return strings.Join(lines, "\n")
}

func (m *model) withPalette(frame string) string {
	if !m.pal.open {
		return frame
	}
	w := min(80, m.width-4)
	if w < 30 {
		return frame
	}
	box := m.paletteBox(w, max(7, m.height-6))
	return overlay(frame, box, (m.width-w)/2, 2, m.width)
}

// copy puts text on the clipboard.
func (m *model) copy(text string) tea.Cmd {
	for _, c := range [][]string{{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"clip.exe"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if err := cmd.Run(); err != nil {
			m.flash = "copy failed: " + err.Error()
			return nil
		}
		shown := strings.SplitN(text, "\n", 2)[0]
		if len(shown) > 60 {
			shown = shown[:60] + "…"
		}
		m.flash = "copied " + shown
		return nil
	}
	m.flash = "no clipboard tool found"
	return nil
}

// editConfig opens config.toml in the editor, creating it if needed.
func (m *model) editConfig() (tea.Model, tea.Cmd) {
	p := config.File()
	if _, err := os.Stat(p); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
			_ = os.WriteFile(p, []byte(config.Template), 0o644)
		}
	}
	// For completion and checks in editors that read "#:schema".
	_ = os.WriteFile(filepath.Join(filepath.Dir(p), config.SchemaFile), config.Schema(), 0o644)
	return m, m.edit(filepath.Dir(p), filepath.Base(p), 1)
}
