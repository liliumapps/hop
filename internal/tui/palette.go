package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/place"
)

// The command palette (/) lists every action of the current screen as
// "Category  Command". Typing matches categories and commands together, so
// "stash" lists the Stash commands and "stash pop" finds one.

type command struct {
	cat     string
	name    string
	key     string // shown as a hint; "" for palette-only actions
	warn    bool   // asks before running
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
}

// press runs the command bound to key, as if it were typed.
func press(key string) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) { return m.Update(keyFor(key)) }
}

func keyFor(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "→":
		return tea.KeyMsg{Type: tea.KeyRight}
	case "←":
		return tea.KeyMsg{Type: tea.KeyLeft}
	case "space":
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	case "^e":
		return tea.KeyMsg{Type: tea.KeyCtrlE}
	case "^o":
		return tea.KeyMsg{Type: tea.KeyCtrlO}
	case "^g":
		return tea.KeyMsg{Type: tea.KeyCtrlG}
	case "^f":
		return tea.KeyMsg{Type: tea.KeyCtrlF}
	case "^r":
		return tea.KeyMsg{Type: tea.KeyCtrlR}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// do wraps an operation on a repo as a command run.
func do(dir, done string, fn func(ctx context.Context) error) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) { return m, m.op(dir, done, fn) }
}

// guarded asks question before running run.
func guarded(question string, run func(m *model) (tea.Model, tea.Cmd)) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) {
		m.confirm(question, run)
		return m, nil
	}
}

func (m *model) commands() []command {
	if m.repo != "" {
		return m.changesCommands()
	}
	return m.listCommands()
}

func (m *model) listCommands() []command {
	var cs []command
	p, ok := m.selected()
	repo := ""
	if ok {
		repo = place.RepoOf(p)
		cs = append(cs, command{cat: "Go", name: "Go to " + p.Name, key: "enter", run: press("enter"), suggest: true})
		if p.Kind == place.Group {
			cs = append(cs, command{cat: "Go", name: "Open folder " + p.Name, key: "→", run: press("→"), suggest: true})
		}
		if repo != "" {
			cs = append(cs, command{cat: "Review", name: "Show changes", key: "→", run: press("→"), suggest: true})
		}
	}
	if m.canLeaveScope() {
		cs = append(cs, command{cat: "Go", name: "Back out of " + m.scopes[len(m.scopes)-1].place.Name, key: "←", run: func(m *model) (tea.Model, tea.Cmd) {
			m.leaveScope()
			return m, tea.Batch(m.badgeCmds(), m.previewCmd())
		}})
	}
	if m.dirtyOnly {
		cs = append(cs, command{cat: "Go", name: "Show all places", key: "tab", run: press("tab")})
	} else {
		cs = append(cs, command{cat: "Go", name: "Show only repos with changes", key: "tab", run: press("tab")})
	}
	if m.input.Value() != "" {
		cs = append(cs, command{cat: "Go", name: "Clear filter", key: "esc", run: press("esc")})
	}
	if ok {
		cs = append(cs,
			command{cat: "Open", name: "Open in editor", key: "^e", run: press("^e")},
			command{cat: "Open", name: "Open folder in file manager", key: "^o", run: press("^o")},
			command{cat: "Open", name: "Open terminal here", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.terminal(p.Path) }},
			command{cat: "Copy", name: "Copy path", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.copy(p.Path) }},
		)
		if repo != "" {
			cs = append(cs,
				command{cat: "Open", name: "Open git tool", key: "^g", run: press("^g")},
				command{cat: "Open", name: "Open on remote", run: m.openRemote(repo, "", 0)},
				command{cat: "Branch", name: "Fetch", key: "^f", run: press("^f")},
				command{cat: "Branch", name: "Pull (fast-forward only)", run: do(repo, "pulled", func(ctx context.Context) error { return git.Pull(ctx, repo) })},
				command{cat: "Branch", name: "Pull with rebase", run: do(repo, "rebased", func(ctx context.Context) error { return git.PullRebase(ctx, repo) })},
			)
		}
	}
	cs = append(cs, m.workspaceCommands()...)
	return append(cs,
		command{cat: "hop", name: "Rescan for repos", key: "^r", run: press("^r")},
		command{cat: "hop", name: "Edit hop settings", run: (*model).editConfig},
		command{cat: "hop", name: "Quit", key: "esc", run: (*model).quit},
	)
}

func (m *model) changesCommands() []command {
	var cs []command
	r, hasRow := m.currentRow()
	repo := m.rowRepo()
	rs := m.states[repo]
	staged, ahead, behind, stashes := 0, 0, 0, 0
	upstream := ""
	if rs != nil && rs.loaded {
		staged, _, _, _ = rs.st.Counts()
		ahead, behind, upstream = rs.st.Ahead, rs.st.Behind, rs.st.Upstream
	}
	if g := m.gits[repo]; g != nil {
		stashes = len(g.stashes)
	}
	isFile := hasRow && r.isFile()
	name := ""
	if isFile {
		name = filepath.Base(r.file.Path)
	}
	hunkPatch := func() (string, error) {
		if m.dv == nil || m.dd == nil {
			return "", fmt.Errorf("select a file's hunk first")
		}
		return git.HunkPatch(m.raw, m.dv.HunkAt(m.dcur))
	}
	hunkOp := func(done string, cached, reverse bool) func(m *model) (tea.Model, tea.Cmd) {
		return func(m *model) (tea.Model, tea.Cmd) {
			patch, err := hunkPatch()
			if err != nil {
				m.flash = err.Error()
				return m, nil
			}
			return m, m.op(repo, done, func(ctx context.Context) error { return git.ApplyHunk(ctx, repo, patch, cached, reverse) })
		}
	}

	// Commit
	if len(m.repos) > 1 {
		var withStaged []string
		for _, r := range m.repos {
			if rs := m.states[r]; rs != nil && rs.loaded {
				if s, _, _, _ := rs.st.Counts(); s > 0 {
					withStaged = append(withStaged, r)
				}
			}
		}
		if len(withStaged) > 1 {
			cs = append(cs, command{cat: "Commit", name: fmt.Sprintf("Commit staged files in %d repos…", len(withStaged)), suggest: true,
				run: func(m *model) (tea.Model, tea.Cmd) {
					m.ask(fmt.Sprintf("Commit to %d repos with one message", len(withStaged)), "enter commit · esc cancel", "", func(m *model, msg string) (tea.Model, tea.Cmd) {
						var cmds []tea.Cmd
						for _, r := range withStaged {
							cmds = append(cmds, m.commit(r, msg, false, false))
						}
						return m, tea.Batch(cmds...)
					})
					return m, nil
				}})
		}
	}
	if staged > 0 {
		cs = append(cs, command{cat: "Commit", name: fmt.Sprintf("Commit %d staged file%s…", staged, plural(staged)), suggest: true, run: m.commitPrompt(repo, false)})
	}
	cs = append(cs, command{cat: "Commit", name: "Commit all changes…", run: m.commitAllPrompt(repo)})
	if ahead > 0 || upstream == "" {
		cs = append(cs,
			command{cat: "Commit", name: "Amend last commit…", run: m.commitPrompt(repo, true)},
			command{cat: "Commit", name: "Undo last commit (keep its changes)", warn: true,
				run: guarded("Undo the last commit and keep its changes staged?", do(repo, "undid last commit", func(ctx context.Context) error { return git.UndoCommit(ctx, repo) }))},
		)
	}

	// Branch
	if ahead > 0 {
		cs = append(cs, command{cat: "Branch", name: fmt.Sprintf("Push %d commit%s…", ahead, plural(ahead)), warn: true, suggest: true, run: m.pushCmd(repo, ahead, upstream == "")})
	} else if upstream == "" {
		cs = append(cs, command{cat: "Branch", name: "Push and set upstream…", warn: true, run: m.pushCmd(repo, 0, true)})
	}
	if behind > 0 {
		// Diverged branches cannot fast-forward: suggest the rebase then.
		cs = append(cs,
			command{cat: "Branch", name: fmt.Sprintf("Pull %d commit%s (fast-forward)", behind, plural(behind)), suggest: ahead == 0,
				run: do(repo, "pulled", func(ctx context.Context) error { return git.Pull(ctx, repo) })},
			command{cat: "Branch", name: fmt.Sprintf("Pull %d commit%s with rebase", behind, plural(behind)), suggest: ahead > 0,
				run: do(repo, "rebased", func(ctx context.Context) error { return git.PullRebase(ctx, repo) })},
		)
	} else {
		cs = append(cs, command{cat: "Branch", name: "Pull with rebase", run: do(repo, "rebased", func(ctx context.Context) error { return git.PullRebase(ctx, repo) })})
	}
	cs = append(cs,
		command{cat: "Branch", name: "Fetch", key: "f", run: press("f")},
		command{cat: "Branch", name: "Switch branch…", run: m.branchPicker(repo)},
		command{cat: "Branch", name: "New branch…", run: func(m *model) (tea.Model, tea.Cmd) {
			m.ask("New branch from HEAD", "enter create · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
				return m, m.op(repo, "switched to new branch "+v, func(ctx context.Context) error { return git.Switch(ctx, repo, v, true) })
			})
			return m, nil
		}},
	)

	// Stage
	if isFile {
		if r.sec == secStaged {
			cs = append(cs, command{cat: "Stage", name: "Unstage file  " + name, key: "space", run: press("space")})
			if m.dd != nil {
				cs = append(cs, command{cat: "Stage", name: "Unstage hunk under cursor", run: hunkOp("unstaged hunk", true, true)})
			}
		} else {
			cs = append(cs, command{cat: "Stage", name: "Stage file  " + name, key: "space", run: press("space"), suggest: staged == 0})
			if m.dd != nil && !r.file.Untrack {
				cs = append(cs,
					command{cat: "Stage", name: "Stage hunk under cursor", run: hunkOp("staged hunk", true, false)},
					command{cat: "Stage", name: "Discard hunk under cursor…", warn: true, run: func(m *model) (tea.Model, tea.Cmd) {
						patch, err := hunkPatch()
						if err != nil {
							m.flash = err.Error()
							return m, nil
						}
						return guarded("Discard this hunk of "+name+"? It cannot be undone.",
							do(repo, "discarded hunk", func(ctx context.Context) error { return git.ApplyHunk(ctx, repo, patch, false, true) }))(m)
					}},
				)
			}
			f := r.file
			what := "Discard changes in " + name + "? It cannot be undone."
			if f.Untrack {
				what = "Delete untracked " + name + "? It cannot be undone."
			}
			cs = append(cs, command{cat: "Stage", name: "Discard changes in file…", warn: true,
				run: guarded(what, do(repo, "discarded "+name, func(ctx context.Context) error { return git.Discard(ctx, repo, f) }))})
		}
	}
	cs = append(cs,
		command{cat: "Stage", name: "Stage all changes", run: do(repo, "staged all", func(ctx context.Context) error { return git.StageAll(ctx, repo) })},
		command{cat: "Stage", name: "Unstage all", run: do(repo, "unstaged all", func(ctx context.Context) error { return git.UnstageAll(ctx, repo) })},
	)

	// Stash
	cs = append(cs,
		command{cat: "Stash", name: "Stash changes…", run: m.stashPrompt(repo, false)},
		command{cat: "Stash", name: "Stash staged only…", run: m.stashPrompt(repo, true)},
	)
	if hasRow && r.sec == secStash {
		i := r.stash.Index
		cs = append(cs,
			command{cat: "Stash", name: fmt.Sprintf("Pop stash@{%d}", i), suggest: true, run: do(repo, "popped stash", func(ctx context.Context) error { return git.StashDo(ctx, repo, "pop", i) })},
			command{cat: "Stash", name: fmt.Sprintf("Apply stash@{%d}", i), run: do(repo, "applied stash", func(ctx context.Context) error { return git.StashDo(ctx, repo, "apply", i) })},
			command{cat: "Stash", name: fmt.Sprintf("Drop stash@{%d}…", i), warn: true,
				run: guarded(fmt.Sprintf("Drop stash@{%d}? It cannot be undone.", i), do(repo, "dropped stash", func(ctx context.Context) error { return git.StashDo(ctx, repo, "drop", i) }))},
		)
	} else if stashes > 0 {
		cs = append(cs, command{cat: "Stash", name: "Pop latest stash", run: do(repo, "popped stash", func(ctx context.Context) error { return git.StashDo(ctx, repo, "pop", 0) })})
	}

	// Review
	layoutCmd := func(l layout) command {
		mark := ""
		if m.layout == l {
			mark = "  •"
		}
		return command{cat: "Review", name: "Layout: " + layoutNames[l] + mark, run: func(m *model) (tea.Model, tea.Cmd) {
			m.layout = l
			m.relayout()
			return m, nil
		}}
	}
	cs = append(cs,
		command{cat: "Review", name: "Next hunk", key: "n", run: press("n")},
		command{cat: "Review", name: "Previous hunk", key: "N", run: press("N")},
		command{cat: "Review", name: "Next file", key: "]", run: press("]")},
		command{cat: "Review", name: "Previous file", key: "[", run: press("[")},
		command{cat: "Review", name: "Next section", key: "}", run: press("}")},
		command{cat: "Review", name: "Previous section", key: "{", run: press("{")},
		layoutCmd(layoutAuto), layoutCmd(layoutInline), layoutCmd(layoutSplit),
		command{cat: "Review", name: "Go to line…", run: func(m *model) (tea.Model, tea.Cmd) {
			m.ask("Go to line", "enter go · esc cancel", "", func(m *model, v string) (tea.Model, tea.Cmd) {
				n, err := strconv.Atoi(v)
				if err != nil || m.dv == nil {
					m.flash = "not a line number"
					return m, nil
				}
				for i := 0; i < m.dv.Len(); i++ {
					if _, ln := m.dv.TextAt(i); ln >= n {
						m.focusDiff = true
						m.moveCursor(i)
						return m, m.blameLater()
					}
				}
				m.flash = fmt.Sprintf("line %d is not in this diff (try Show whole file)", n)
				return m, nil
			})
			return m, nil
		}},
	)
	if m.fullCtx {
		cs = append(cs, command{cat: "Review", name: "Show changes only", key: "c", run: press("c")})
	} else {
		cs = append(cs, command{cat: "Review", name: "Show whole file", key: "c", run: press("c")})
	}
	if m.hideSide {
		cs = append(cs, command{cat: "Review", name: "Show sidebar", key: "b", run: press("b")})
	} else {
		cs = append(cs, command{cat: "Review", name: "Hide sidebar", key: "b", run: press("b")})
	}

	// History
	g := m.gits[repo]
	if isFile {
		path := r.file.Path
		cs = append(cs, command{cat: "History", name: "File history  " + name, run: func(m *model) (tea.Model, tea.Cmd) {
			gi := m.gitInfo(repo)
			gi.path, gi.n = path, historyPage
			m.selKey = ""
			return m, m.requestGitInfo(repo)
		}})
		if _, n := m.cursorText(); n > 0 {
			cs = append(cs, command{cat: "History", name: "Blame line", run: func(m *model) (tea.Model, tea.Cmd) {
				m.focusDiff = true
				m.blameFor = ""
				return m, m.blameNow()
			}})
		}
	}
	if g != nil && g.path != "" {
		cs = append(cs, command{cat: "History", name: "Show full branch history", suggest: true, run: func(m *model) (tea.Model, tea.Cmd) {
			gi := m.gitInfo(repo)
			gi.path, gi.n = "", historyPage
			return m, m.requestGitInfo(repo)
		}})
	}
	cs = append(cs, command{cat: "History", name: "Compare with branch base", run: func(m *model) (tea.Model, tea.Cmd) {
		for i, row := range m.rows {
			if row.base {
				m.ccur = i
				m.fixFileCursor(1)
				return m, m.selectionChanged()
			}
		}
		m.flash = "show the full history first"
		return m, nil
	}})
	if hasRow && r.sec == secHistory && !r.base && !r.more {
		hash := r.commit.Hash
		cs = append(cs, command{cat: "Copy", name: "Copy commit hash  " + hash, suggest: true, run: func(m *model) (tea.Model, tea.Cmd) { return m, m.copy(hash) }})
	}

	// Copy
	if p := m.cursorPath(); p != "" {
		_, n := m.cursorText()
		abs := filepath.Join(repo, p)
		cs = append(cs,
			command{cat: "Copy", name: "Copy line", key: "y", run: press("y")},
			command{cat: "Copy", name: "Copy line reference (path:line)", key: "Y", run: press("Y")},
			command{cat: "Copy", name: "Copy file path", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.copy(abs) }},
			command{cat: "Copy", name: "Copy relative path", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.copy(p) }},
			command{cat: "Copy", name: "Copy remote URL to this line", run: func(m *model) (tea.Model, tea.Cmd) {
				u, err := git.RemoteURL(context.Background(), repo, p, n)
				if err != nil {
					m.flash = err.Error()
					return m, nil
				}
				return m, m.copy(u)
			}},
			command{cat: "Open", name: "Open this line on remote", run: m.openRemote(repo, p, n)},
		)
	}
	if m.raw != "" {
		raw := m.raw
		cs = append(cs, command{cat: "Copy", name: "Copy diff as a patch", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.copy(raw) }})
	}

	// Open
	if p := m.cursorPath(); p != "" {
		cs = append(cs, command{cat: "Open", name: "Edit file at this line", key: "e", run: press("e")})
	}
	cs = append(cs,
		command{cat: "Open", name: "Open repo folder", key: "o", run: press("o")},
		command{cat: "Open", name: "Open git tool", key: "g", run: press("g")},
		command{cat: "Open", name: "Open repo on remote", run: m.openRemote(repo, "", 0)},
		command{cat: "Open", name: "Open terminal here", run: func(m *model) (tea.Model, tea.Cmd) { return m, m.terminal(repo) }},
		command{cat: "Go", name: "Go to repo", key: "enter", run: press("enter")},
		command{cat: "Go", name: "Back to list", key: "esc", run: func(m *model) (tea.Model, tea.Cmd) { return m.leaveChanges() }},
		command{cat: "hop", name: "Refresh", key: "r", run: press("r")},
		command{cat: "hop", name: "Edit hop settings", run: (*model).editConfig},
		command{cat: "hop", name: "Quit", key: "q", run: (*model).quit},
	)
	return cs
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
		m.ask(title, "enter commit · esc cancel", initial, func(m *model, msg string) (tea.Model, tea.Cmd) {
			return m, m.commit(repo, msg, amend, false)
		})
		return m, nil
	}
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

func (m *model) pushCmd(repo string, n int, setUpstream bool) func(m *model) (tea.Model, tea.Cmd) {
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
	return guarded(q, do(repo, "pushed", func(ctx context.Context) error { return git.Push(ctx, repo, setUpstream) }))
}

func (m *model) branchPicker(repo string) func(m *model) (tea.Model, tea.Cmd) {
	return func(m *model) (tea.Model, tea.Cmd) {
		cur := m.branchOf(repo)
		var cs []command
		for _, b := range git.Branches(context.Background(), repo) {
			b := b
			if b == cur {
				continue
			}
			cs = append(cs, command{cat: "Branch", name: b, run: do(repo, "switched to "+b, func(ctx context.Context) error { return git.Switch(ctx, repo, b, false) })})
		}
		if len(cs) == 0 {
			m.flash = "no other local branches"
			return m, nil
		}
		m.openPicker("Switch branch", cs)
		return m, nil
	}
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

// paletteAllowed: always in the changes view; in the list only full screen
// with an empty filter, so "/" can still be typed into a query.
func (m *model) paletteAllowed() bool {
	return m.repo != "" || (m.env.Full && m.input.Value() == "")
}

func (m *model) openPalette() { m.openPicker("Commands", m.commands()) }

// openPicker shows the palette with a given list (also used for branches).
func (m *model) openPicker(title string, cs []command) {
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.PromptStyle = sAccent
	ti.Placeholder = "type a command or category"
	ti.Focus()
	m.pal = palette{open: true, title: title, input: ti, all: cs}
	m.filterPalette()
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
	for _, c := range m.pal.all {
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
	m.pal.cur = max(0, min(m.pal.cur, len(m.pal.shown)-1))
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
	switch k.String() {
	case "esc", "ctrl+c":
		m.pal.open = false
		return m, nil
	case "up", "ctrl+p", "ctrl+k", "shift+tab":
		m.pal.cur = max(0, m.pal.cur-1)
		return m, nil
	case "down", "ctrl+n", "ctrl+j", "tab":
		m.pal.cur = min(len(m.pal.shown)-1, m.pal.cur+1)
		return m, nil
	case "pgup":
		m.pal.cur = max(0, m.pal.cur-10)
		return m, nil
	case "pgdown":
		m.pal.cur = max(0, min(len(m.pal.shown)-1, m.pal.cur+10))
		return m, nil
	case "enter":
		m.pal.open = false
		if m.pal.cur < len(m.pal.shown) {
			return m.pal.shown[m.pal.cur].run(m)
		}
		return m, nil
	}
	before := m.pal.input.Value()
	var cmd tea.Cmd
	m.pal.input, cmd = m.pal.input.Update(k)
	if m.pal.input.Value() != before {
		m.pal.cur = 0
		m.filterPalette()
	}
	return m, cmd
}

const catW = 9

// paletteBox draws the palette as a bordered box w columns wide.
func (m *model) paletteBox(w, maxH int) []string {
	border := lipgloss.NewStyle().Foreground(cAccent2)
	inner := w - 2
	var out []string
	title := " " + m.pal.title + " "
	out = append(out, border.Render("╭─"+title+strings.Repeat("─", max(0, inner-1-lipgloss.Width(title)))+"╮"))
	side := border.Render("│")
	out = append(out, side+fit(" "+m.pal.input.View(), inner)+side)
	out = append(out, side+sDivider.Render(strings.Repeat("─", inner))+side)
	rows := max(1, min(len(m.pal.shown), maxH-4))
	off := max(0, m.pal.cur-rows+1)
	if len(m.pal.shown) == 0 {
		out = append(out, side+fit(sDim.Render("  no matching command"), inner)+side)
	}
	for i := off; i < min(len(m.pal.shown), off+rows); i++ {
		c := m.pal.shown[i]
		hint := c.key
		hintStyle := sDimmer
		if c.warn {
			hint, hintStyle = "⚠ confirm", sYellow
		}
		nameW := inner - 3 - catW - lipgloss.Width(hint) - 2
		sel := i == m.pal.cur
		segs := []seg{{"  ", plain}, {fit(c.cat, catW), sDim}, {fit(c.name, max(4, nameW)), plain}, {" " + hint + " ", hintStyle}}
		if sel {
			segs[0] = seg{"▌ ", sAccent}
		}
		out = append(out, side+line(inner, sel, segs...)+side)
	}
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
	box := m.paletteBox(w, m.height-4)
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
			_ = os.WriteFile(p, []byte("# hop settings: editor, opener, handoff, screen, wide_at, diff\n"), 0o644)
		}
	}
	return m, m.edit(filepath.Dir(p), filepath.Base(p), 1)
}
