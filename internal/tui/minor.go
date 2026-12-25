package tui

import "strings"

// The palette opens with what you are likely to look for. The rest is one
// keystroke away: it shows as soon as something is typed. These are moves that
// have keys, settings, and commands that a menu (o, W, ^v) also has.

var minorActions = map[string]screen{
	"review.next-hunk": onAny, "review.previous-hunk": onAny,
	"review.next-section": onAny, "review.previous-section": onAny,
	"file.next": onAny, "file.previous": onAny,
	"file.history-back": onAny, "file.history-forward": onAny,
	"search.next": onAny, "search.previous": onAny,
	"agent.next": onAny, "agent.previous": onAny,
	"go.line": onAny, "go.clear-filter": onAny,

	// In the file menu.
	"file.show": onAny, "file.open": onAny, "file.reveal": onAny, "open.line-on-remote": onAny,
	"copy.file-path": onAny, "copy.relative-path": onAny, "copy.remote-url": onAny, "copy.patch": onAny,
	"file.rename": onAny, "file.duplicate": onAny, "file.delete": onAny,
	"open.folder": onRepo, "open.terminal": onRepo, "open.remote": onRepo, "search.reveal": onAny,

	// In the commit menu.
	"branch.new-from-commit": onAny, "commit.reset": onAny, "commit.revert": onAny, "commit.cherry-pick-to": onAny,
	"copy.commit-message": onAny, "history.restore": onAny, "history.compare": onAny,

	"branch.previous": onAny, "branch.rename": onAny, "branch.delete": onAny, "branch.clean-up": onAny,
	"branch.details": onAny, "copy.branch": onAny,
	"git.pull-rebase": onAny, "stash.push-staged": onAny, "stage.discard-all-untracked": onAny,
	"workspace.fetch": onAny, "workspace.pull-rebase": onAny,
	"worktree.switch": onAny, "worktree.new": onAny, "worktree.remove": onAny,

	"hop.sidebar-narrower": onAny, "hop.sidebar-wider": onAny, "hop.sidebar-reset": onAny,
	"views.configure-global": onAny, "views.pin-project": onAny, "views.pin-global": onAny,
	"preview.follow": onAny, "preview.wrap": onAny,
	"hop.reset-project": onAny, "hop.reset-all": onAny, "hop.reload": onAny, "hop.rescan": onRepo,
}

func isMinor(id string, on screen) bool {
	if strings.HasPrefix(id, "view.") {
		return on != onList // the tabs, and ^v
	}
	return minorActions[id]&on != 0
}
