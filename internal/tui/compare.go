package tui

import (
	"context"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/git"
)

// Compare two refs: the log becomes the commits that the source has and the
// destination lacks, below one row with the whole diff.

type comparison struct {
	src, dst string
	direct   bool // every difference, not only what src added since the split

	commits []git.Commit
	n       int // commits requested
	loading bool
}

func (c *comparison) title() string { return shortRef(c.src) + " → " + shortRef(c.dst) }

func (c *comparison) kind() string {
	if c.direct {
		return "direct"
	}
	return "since they split"
}

// key identifies the comparison's own row.
func (c *comparison) key() string { return c.src + "\x00" + c.dst + "\x00" + c.kind() }

// shortRef abbreviates a full commit hash.
func shortRef(s string) string {
	if len(s) == 40 && strings.Trim(strings.ToLower(s), "0123456789abcdef") == "" {
		return s[:7]
	}
	return s
}

func comparing(c *actx) bool { return c.screen == onLog && c.m.cmp[c.repo] != nil }

// onOwnCommit is onCommit for commits of the current branch: a comparison may
// list those of another.
func onOwnCommit(c *actx) bool {
	if !onCommit(c) {
		return false
	}
	cmp := c.m.cmp[c.repo]
	return cmp == nil || cmp.src == "HEAD" || cmp.src == c.m.branchOf(c.repo)
}

func init() {
	register(
		action{id: "branch.compare-refs", cat: "Branch", on: onRepo, when: hasRepo, name: named("Compare two refs…"),
			run: func(c *actx) tea.Cmd { return c.m.comparePicker(c.repo, "") }},
		action{id: "history.compare", cat: "History", on: onLog, when: onCommit,
			name: func(c *actx) string { return "Compare  " + c.row.commit.Hash + " with…" },
			run:  func(c *actx) tea.Cmd { return c.m.comparePicker(c.repo, c.row.commit.Hash) }},
		action{id: "history.compare-swap", cat: "History", key: "s", on: onLog, when: comparing, suggest: comparing,
			name: named("Swap source and destination"),
			run: func(c *actx) tea.Cmd {
				o := c.m.cmp[c.repo]
				return c.m.showComparison(c.repo, &comparison{src: o.dst, dst: o.src, direct: o.direct})
			}},
		action{id: "history.compare-direct", cat: "History", key: "d", on: onLog, when: comparing, suggest: comparing,
			name: func(c *actx) string {
				if c.m.cmp[c.repo].direct {
					return "Show only what the source added since they split"
				}
				return "Show every difference between the two"
			},
			run: func(c *actx) tea.Cmd {
				o := c.m.cmp[c.repo]
				return c.m.showComparison(c.repo, &comparison{src: o.src, dst: o.dst, direct: !o.direct, commits: o.commits, n: o.n})
			}},
	)
}

// refChoices is what the source and destination pickers list.
type refChoices struct {
	refs    []git.Ref
	commits []git.Commit
	base    string
}

// comparePicker asks for a source, unless src is given, then a destination.
func (m *model) comparePicker(repo, src string) tea.Cmd {
	m.flash = "loading refs…"
	return func() tea.Msg {
		ctx := context.Background()
		refs, err := git.Refs(ctx, repo)
		var ch refChoices
		if err == nil {
			ch.refs, ch.base = refs, git.BaseRef(ctx, repo)
			ch.commits, err = git.Log(ctx, repo, historyPage, "")
		}
		return asyncMsg(func(m *model) tea.Cmd {
			switch {
			case m.pal.open || m.prompt.active || m.comp.active:
				return nil // something else has started
			case err != nil:
				m.flash = err.Error()
				return nil
			case len(ch.commits) == 0:
				m.flash = "no commits to compare yet"
				return nil
			}
			m.flash = ""
			if src != "" {
				m.pickDestination(repo, src, ch)
				return nil
			}
			m.pickRef(repo, "Compare: source", "", ch, func(m *model, ref string) tea.Cmd {
				m.pickDestination(repo, ref, ch)
				return nil
			})
			return nil
		})
	}
}

func (m *model) pickDestination(repo, src string, ch refChoices) {
	m.pickRef(repo, "Compare "+shortRef(src)+" with: destination", src, ch, func(m *model, dst string) tea.Cmd {
		return m.showComparison(repo, &comparison{src: src, dst: dst})
	})
}

// pickRef lists the refs, first the one most likely wanted: the current
// branch as a source (src is ""), the branch base as a destination. Anything
// else that git can resolve may be typed.
func (m *model) pickRef(repo, title, src string, ch refChoices, pick func(m *model, ref string) tea.Cmd) {
	row := func(cat, ref, name, hint string) command {
		return command{cat: cat, name: name, key: hint, run: func(m *model) (tea.Model, tea.Cmd) { return m, pick(m, ref) }}
	}
	first, firstCat := ch.base, "Base"
	if src == "" {
		first, firstCat = "HEAD", "Current"
		if st := m.states[repo]; st != nil && st.loaded && !st.st.Detached && st.st.Branch != "" {
			first = st.st.Branch
		}
	}
	var cs []command
	if first != "" && first != src {
		cs = append(cs, row(firstCat, first, first, ""))
	}
	for _, r := range ch.refs {
		if r.Name == src {
			continue
		}
		hint := ""
		if !r.When.IsZero() {
			hint = git.Ago(r.When)
		}
		if r.Name == first {
			cs[0].key = hint
			continue
		}
		cs = append(cs, row([]string{"Local", "Remote", "Tag"}[r.Kind], r.Name, r.Name, hint))
	}
	for _, c := range ch.commits {
		if c.Hash != src {
			cs = append(cs, row("Commit", c.Hash, c.Hash+"  "+c.Subject, shortWhen(c.When)))
		}
	}
	m.openPicker(title, cs)
	m.pal.input.Placeholder = "filter, or type any ref…"
	m.pal.typed = func(ref string) command {
		return command{cat: "Ref", name: ref, run: func(m *model) (tea.Model, tea.Cmd) {
			if _, err := git.ResolveCommit(context.Background(), repo, ref); err != nil {
				m.pal.open, m.pal.note = true, err.Error()
				return m, nil
			}
			return m, pick(m, ref)
		}}
	}
}

// showComparison puts c in the log, on the row with the whole diff.
func (m *model) showComparison(repo string, c *comparison) tea.Cmd {
	if c.n == 0 {
		c.n = historyPage
	}
	m.cmp[repo] = c
	gi := m.gitInfo(repo)
	gi.path, gi.n = "", historyPage
	var cmd tea.Cmd
	if m.mode != modeLog || m.repo != repo {
		cmd = m.openView(repo, true, "log")
	}
	m.logFilter.SetValue("")
	m.logFiltering = false
	m.logFilter.Blur()
	m.buildRows()
	if i := slices.IndexFunc(m.rows, func(r fileRow) bool { return r.base }); i >= 0 {
		m.ccur, m.coff = i, 0
		m.fixFileCursor(1)
	}
	return tea.Batch(cmd, m.selectionChanged(), m.loadComparison(repo))
}

// loadComparison reads the commits of the repo's comparison, if it has one.
func (m *model) loadComparison(repo string) tea.Cmd {
	c := m.cmp[repo]
	if c == nil || c.loading {
		return nil
	}
	c.loading = true
	src, dst, n := c.src, c.dst, c.n
	return func() tea.Msg {
		commits, err := git.CompareLog(context.Background(), repo, src, dst, n)
		return asyncMsg(func(m *model) tea.Cmd {
			c.loading = false
			if m.cmp[repo] != c {
				return nil // closed or replaced meanwhile
			}
			c.commits = commits
			if err != nil {
				m.flash = err.Error()
			}
			if m.mode != modeLog || !m.inChanges(repo) {
				return nil
			}
			m.buildRows()
			return m.requestDiff()
		})
	}
}

// closeComparison returns to the full log.
func (m *model) closeComparison(repo string) tea.Cmd {
	delete(m.cmp, repo)
	m.ccur, m.coff, m.selKey = 0, 0, ""
	m.rows = nil
	m.buildRows()
	return tea.Batch(m.requestGitInfo(repo), m.selectionChanged())
}
