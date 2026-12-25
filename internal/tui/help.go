package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// The ? screen: the current screen's keys, grouped by task in two columns.

type keyHelp struct{ key, what string }

type keyGroup struct {
	name string
	keys []keyHelp
}

func (m *model) helpKeys() (string, []keyGroup) {
	views := keyGroup{"Views", []keyHelp{
		{"1–9", "switch tab"}, {"^v", "every view"},
		{"^p", "open a file"}, {"^f", "search text"}, {":  ^k", "all commands"},
		{"b  < >", "hide / resize sidebar"},
	}}
	if !m.atHome() {
		views.keys = append(views.keys, keyHelp{"0", "back to " + m.backName()})
	}
	if !m.env.KeepOpen {
		views.keys = append(views.keys, keyHelp{"q", "quit"})
	}
	git := keyGroup{"Git", []keyHelp{
		{"c", "commit"}, {"f  U  P", "fetch / pull / push"},
		{"B  -", "switch branch / previous one"}, {"S", "stash changes"},
		{"W", "worktrees"}, {"g", "git tool"},
	}}
	copyKeys := keyGroup{"Copy and AI", []keyHelp{
		{"V", "select lines"}, {"y", "copy text"}, {"Y", "copy path:line"}, {"C", "copy for AI"},
		{"A", "comment, or edit one"}, {"X", "delete the comment"}, {"( )", "previous / next comment"}, {"a", "send to agent"}, {"^y", "copy all comments"},
	}}
	switch {
	case m.trees.open:
		return "Worktrees", []keyGroup{
			{"Move", []keyHelp{{"↑↓  j k", "select"}, {"enter", "review its changes"}, {"g", "go there (cd)"}, {"esc", "back"}}},
			{"Manage", []keyHelp{{"n", "new worktree"}, {"d", "remove a clean one"}, {"e", "open in editor"}, {"r", "refresh"}}},
		}
	case m.mode == modeFiles && m.fs.focusPreview:
		return "File", []keyGroup{
			{"Move", []keyHelp{{"↑↓  j k", "move"}, {"J K", "half a page"}, {"home  G", "top / bottom"}, {"[ ]", "previous / next file"},
				{"O", "headings and symbols"}, {"/  n N", "find in file"}, {"alt+← →", "file history"}, {"esc", "back to the tree"}}},
			{"Show", []keyHelp{{"p", "diff / preview"}, {"m", "raw / rendered"}, {"w", "wrap lines"}, {"F", "follow the end"}, {"enter", "follow a link"}, {"e", "edit here"}, {"o", "open with…"}}},
			copyKeys, git, views,
		}
	case m.mode == modeFiles:
		return "Files", []keyGroup{
			{"Move", []keyHelp{{"↑↓  j k", "select"}, {"enter →", "open"}, {"←", "close folder / back"}, {"/", "filter files"}, {"tab", "to the preview"}, {"alt+← →", "file history"}}},
			{"Show", []keyHelp{{"t", "tree / recent / docs"}, {"d", "docs only"}, {".", "ignored files"}, {"p", "diff / preview"}, {"e", "edit"}, {"o", "open with…"}, {"r", "refresh"}}},
			git, views,
		}
	case m.mode == modeSearch:
		return "Search", []keyGroup{
			{"Search", []keyHelp{{"/  i", "edit the query"}, {"text -- *.go", "only these files"}, {"R", "regular expression"}, {"I", "match case"}}},
			{"Move", []keyHelp{{"↑↓  j k", "select a match"}, {"enter", "to the preview"}, {"[ ]", "previous / next match"}, {"e", "edit here"}, {"o", "open with…"}, {"esc", "back"}}},
			copyKeys, git, views,
		}
	case m.mode == modeLog:
		return "Log", []keyGroup{
			{"Move", []keyHelp{{"↑↓  j k", "select a commit"}, {"enter", "to the diff"}, {"o", "what to do with a commit"}, {"/", "filter commits, find in diff"}, {"n N", "next / previous hunk"},
				{"{ }", "previous / next file"}, {"tab", "commits, files, diff"}, {"enter", "on a folder: fold it"}, {"O", "files in the diff"}, {"esc", "back"}}},
			{"Compare two refs", []keyHelp{{"^k", "Compare two refs…"}, {"s", "swap the two"}, {"d", "since they split / direct"}, {"esc", "full log"}}},
			{"Show", []keyHelp{{"v", "layout"}, {"w", "whole file"}, {"e", "edit here"}, {"o", "open with…"}, {"r", "refresh"}}},
			copyKeys, git, views,
		}
	case m.mode == modeChanges:
		return "Changes", []keyGroup{
			{"Move", []keyHelp{{"↑↓  j k", "move"}, {"J K", "half a page"}, {"enter", "to the diff, then to the file"}, {"tab", "files / diff"}, {"[ ]", "previous / next file"},
				{"n N", "next / previous hunk, conflict"}, {"{ }", "previous / next section"}, {"/", "find in diff"}, {"esc", "back"}}},
			{"Review", []keyHelp{{"x", "mark reviewed, next"}, {"L", "since your last look"}, {"M", "mark all as seen"},
				{"p", "diff / preview"}, {"v", "layout"}, {"w", "whole file"}, {"e", "edit here"}, {"o", "open with…"}}},
			{"Stage", []keyHelp{{"space", "stage / unstage file"}, {"s  u", "stage / unstage hunk"}, {"V then s u", "only those lines"},
				{"D", "discard file, hunk, lines"}, {"z", "undo a discard"},
				{"V", "select several files"}, {"i", "add to .gitignore"}, {"t", "take a side of a conflict"}}},
			git, copyKeys, views,
		}
	}
	return "Places", []keyGroup{
		{"Find", []keyHelp{{"type", "filter"}, {"tab", "only repos with changes"}, {"^f", "search text"}, {"^p", "open a file"}, {"^r", "scan for new repos"}}},
		{"Go", []keyHelp{{"↑↓", "move"}, {"enter", "go there (cd)"}, {"→", "open"}, {"←", "back out of a folder"}, {"esc", "step back"}, {"^c", "quit"}}},
		{"Work", []keyHelp{{"^t", "worktrees"}, {"^s", "sync all repos in a folder"}, {"^g", "git tool"}}},
		{"Open", []keyHelp{{"^e", "editor"}, {"^o", "file manager"}, {"^k  /", "all commands"}}},
	}
}

// helpColumns splits groups into two columns of about the same height.
func helpColumns(groups []keyGroup) [2][]keyGroup {
	total := 0
	for _, g := range groups {
		total += len(g.keys) + 2
	}
	var out [2][]keyGroup
	h := 0
	for _, g := range groups {
		col := 0
		if h > 0 && h+(len(g.keys)+2)/2 > total/2 {
			col = 1
		}
		h += len(g.keys) + 2
		out[col] = append(out[col], g)
	}
	return out
}

func helpLines(groups []keyGroup, w int) []string {
	kw := 0
	for _, g := range groups {
		for _, k := range g.keys {
			kw = max(kw, lipgloss.Width(k.key))
		}
	}
	var out []string
	for i, g := range groups {
		if i > 0 {
			out = append(out, "")
		}
		out = append(out, sSection.Render(g.name))
		for _, k := range g.keys {
			out = append(out, fit(sKey.Render(fit(k.key, kw))+"  "+sDim.Render(k.what), w))
		}
	}
	return out
}

func (m *model) helpBox(w int) []string {
	title, groups := m.helpKeys()
	for i, g := range groups {
		var keys []keyHelp
		for _, k := range g.keys {
			if k.key = m.shownKeys(k.key); k.key != "" {
				keys = append(keys, k)
			}
		}
		groups[i].keys = keys
	}
	if yours := m.yourKeys(); len(yours.keys) > 0 {
		groups = append(groups, yours)
	}
	inner := w - 2
	var body []string
	if inner >= 68 {
		cols := helpColumns(groups)
		cw := (inner - 6) / 2
		l, r := helpLines(cols[0], cw), helpLines(cols[1], cw)
		for i := 0; i < max(len(l), len(r)); i++ {
			a, b := "", ""
			if i < len(l) {
				a = l[i]
			}
			if i < len(r) {
				b = r[i]
			}
			body = append(body, "  "+fit(a, cw)+"  "+b)
		}
	} else {
		for _, l := range helpLines(groups, inner-4) {
			body = append(body, "  "+l)
		}
	}
	if room := max(4, m.height-8); len(body) > room {
		body = append(body[:room-1], sDimmer.Render("  … ^k lists every command"))
	}
	side := sBox.Render("│")
	t := " " + title + " "
	out := []string{sBox.Render("╭─") + sTitle.Render(t) + sBox.Render(strings.Repeat("─", max(0, inner-1-lipgloss.Width(t)))+"╮"), side + fit("", inner) + side}
	for _, l := range body {
		out = append(out, side+fit(l, inner)+side)
	}
	return append(out, side+fit("", inner)+side,
		sBox.Render("╰"+strings.Repeat("─", inner)+"╯"))
}

func (m *model) withHelp(frame string) string {
	if !m.helpOpen {
		return frame
	}
	w := min(84, m.width-4)
	if w < 30 {
		return frame
	}
	return overlay(frame, m.helpBox(w), (m.width-w)/2, 2, m.width)
}
