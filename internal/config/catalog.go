package config

import (
	"path"
	"strings"
)

// ActionDoc names a built-in action for [keys] and [actions].
type ActionDoc struct{ ID, Title string }

// BuiltinActions are hop's own actions. The part before the dot is a group
// that custom commands cannot use.
var BuiltinActions = []ActionDoc{
	{"go.cd", "Go to the place or repo (cd)"},
	{"go.open", "Open the selected folder or repo"},
	{"go.back", "Back out of the opened folder"},
	{"go.places", "Back to where hop started"},
	{"go.all-places", "Show all places"},
	{"go.clear-filter", "Clear the filter"},
	{"go.line", "Go to line"},
	{"place.pin", "Pin or unpin the place"},
	{"place.clone", "Clone a repo"},
	{"place.hide", "Hide the place from Places"},
	{"place.trash", "Move the folder to the Trash"},
	{"place.changed-only", "Show only repos with changes"},
	{"open.editor", "Open in the editor"},
	{"open.folder", "Open in the file manager"},
	{"open.git-tool", "Open the git tool"},
	{"open.remote", "Open on the remote"},
	{"open.line-on-remote", "Open this line on the remote"},
	{"open.terminal", "Open a terminal here"},
	{"copy.path", "Copy the place's path"},
	{"copy.repo-list", "Copy the folder's repo list"},
	{"copy.branch", "Copy the branch name"},
	{"copy.commit-hash", "Copy the commit hash"},
	{"copy.commit-message", "Copy the commit message"},
	{"copy.text", "Copy the line or selection"},
	{"copy.reference", "Copy path:line"},
	{"copy.snippet", "Copy a code snippet for AI"},
	{"copy.file-path", "Copy the file path"},
	{"copy.relative-path", "Copy the relative path"},
	{"copy.remote-url", "Copy the remote URL to this line"},
	{"copy.patch", "Copy the diff as a patch"},
	{"hop.help", "Keys for this screen"},
	{"hop.rescan", "Scan for repos"},
	{"hop.refresh", "Refresh"},
	{"hop.reload", "Reload JavaScript commands"},
	{"hop.settings", "Edit hop settings"},
	{"hop.reset-project", "Reset this project's saved view state"},
	{"hop.reset-all", "Reset all saved view state"},
	{"hop.sidebar", "Show or hide the sidebar"},
	{"hop.sidebar-narrower", "Narrow the sidebar"},
	{"hop.sidebar-wider", "Widen the sidebar"},
	{"hop.sidebar-reset", "Reset the sidebar width"},
	{"hop.quit", "Quit"},
	{"workspace.changes", "Changes across all repos in the folder"},
	{"workspace.sync", "Sync all repos in the folder"},
	{"workspace.fetch", "Fetch all repos in the folder"},
	{"workspace.search", "Search text across the folder's repos"},
	{"workspace.pull", "Pull all repos in the folder"},
	{"workspace.pull-rebase", "Pull all with rebase"},
	{"workspace.switch-branch", "Switch all repos to a branch"},
	{"workspace.editor", "Open the folder in the editor"},
	{"worktree.show", "Show this repo's worktrees"},
	{"worktree.show-all", "Show all worktrees"},
	{"worktree.switch", "Switch worktree"},
	{"worktree.new", "New worktree"},
	{"worktree.remove", "Remove a worktree"},
	{"commit.create", "Commit the staged files"},
	{"commit.staged-all", "Commit the staged files in several repos"},
	{"commit.all", "Commit all changes"},
	{"commit.amend", "Amend the last commit"},
	{"commit.undo", "Undo the last commit"},
	{"commit.revert", "Revert the selected commit"},
	{"commit.reset", "Reset the branch to the selected commit"},
	{"commit.cherry-pick", "Cherry-pick a commit from another branch"},
	{"commit.cherry-pick-to", "Cherry-pick the selected commit onto another branch"},
	{"commit.fixup", "Add the staged files to the selected commit"},
	{"commit.fold-fixups", "Fold fixup commits into the commits they fix"},
	{"branch.switch", "Switch branch"},
	{"branch.previous", "Switch to the previous branch"},
	{"branch.new", "New branch"},
	{"branch.new-from-commit", "New branch from the selected commit"},
	{"branch.rename", "Rename the branch"},
	{"branch.merge", "Merge a branch into this one"},
	{"branch.rebase", "Rebase onto a branch"},
	{"branch.delete", "Delete a branch"},
	{"branch.clean-up", "Clean up merged and gone branches"},
	{"branch.compare", "Compare with the branch base"},
	{"branch.compare-refs", "Compare two refs"},
	{"branch.details", "Branch and sync details"},
	{"git.fetch", "Fetch"},
	{"git.pull", "Pull (fast-forward)"},
	{"git.pull-rebase", "Pull with rebase"},
	{"git.push", "Push"},
	{"git.force-push", "Force push with lease"},
	{"resolve.take", "Keep ours, theirs, or both in a conflict"},
	{"resolve.abort", "Abort the merge, rebase, or revert"},
	{"resolve.continue", "Continue the merge, rebase, or revert"},
	{"stage.select", "Select several files"},
	{"stage.ignore", "Add the file to .gitignore"},
	{"stage.toggle", "Stage or unstage the file"},
	{"stage.stage", "Stage the hunk, lines, or file"},
	{"stage.unstage", "Unstage the hunk, lines, or file"},
	{"stage.discard", "Discard the hunk, lines, or file"},
	{"stage.undo-discard", "Undo a discard"},
	{"stage.all", "Stage all changes"},
	{"stage.unstage-all", "Unstage all"},
	{"stage.discard-all", "Discard all unstaged changes"},
	{"stage.discard-all-untracked", "Discard all unstaged changes and untracked files"},
	{"stash.push", "Stash changes"},
	{"stash.push-staged", "Stash the staged changes"},
	{"stash.pop", "Pop a stash"},
	{"stash.apply", "Apply the selected stash"},
	{"stash.drop", "Drop the selected stash"},
	{"history.file", "File history"},
	{"history.restore", "Restore the file from the selected commit"},
	{"history.blame", "Blame the line"},
	{"history.full", "Show the full branch history"},
	{"history.compare", "Compare the selected commit with another ref"},
	{"history.compare-swap", "Swap the source and destination of a comparison"},
	{"history.compare-direct", "Compare directly, or since the two split"},
	{"review.next-hunk", "Next hunk, conflict, or match"},
	{"review.previous-hunk", "Previous hunk, conflict, or match"},
	{"review.next-section", "Next section or file in the diff"},
	{"review.previous-section", "Previous section or file in the diff"},
	{"review.jump-to-file", "Jump to a file in the diff"},
	{"review.layout", "Next diff layout"},
	{"review.layout-auto", "Diff layout: auto"},
	{"review.layout-inline", "Diff layout: inline"},
	{"review.layout-split", "Diff layout: side by side"},
	{"review.mark", "Mark as reviewed"},
	{"review.mark-all", "Mark everything as seen"},
	{"review.since", "Show changes since your last look"},
	{"review.whole-file", "Show the whole file or only changes"},
	{"file.menu", "Open, copy, or change the file or commit"},
	{"file.show", "Open the file in Files at this line"},
	{"file.open", "Open the file in the default app"},
	{"file.reveal", "Show the file in the file manager"},
	{"file.edit", "Edit the file at this line"},
	{"file.next", "Next file or commit"},
	{"file.previous", "Previous file or commit"},
	{"file.quick-open", "Quick Open"},
	{"file.history-back", "Previous file in the jump history"},
	{"file.history-forward", "Next file in the jump history"},
	{"file.new", "New file"},
	{"file.rename", "Rename or move the file"},
	{"file.duplicate", "Duplicate the file"},
	{"file.delete", "Move the file to the Trash"},
	{"files.ignored", "Show or hide ignored files"},
	{"files.view", "Next file view (tree, recent, docs)"},
	{"files.docs", "Show only docs"},
	{"preview.toggle", "Switch between diff and preview"},
	{"preview.raw", "Switch between raw and rendered"},
	{"preview.wrap", "Soft wrap"},
	{"preview.follow", "Follow file updates"},
	{"preview.outline", "Jump to a heading or symbol"},
	{"search.text", "Search text across files"},
	{"search.in-file", "Search in the file"},
	{"search.next", "Next search match"},
	{"search.previous", "Previous search match"},
	{"search.reveal", "Show the matched file in Files"},
	{"agent.add", "Comment for an agent"},
	{"agent.copy", "Copy the feedback for AI"},
	{"agent.delete", "Delete the comment"},
	{"agent.next", "Next comment"},
	{"agent.previous", "Previous comment"},
	{"agent.edit", "Edit the feedback for AI"},
	{"agent.send", "Send the feedback to an agent"},
	{"view.changes", "Show Changes"},
	{"view.files", "Show Files"},
	{"view.log", "Show Log"},
	{"view.search", "Show Search"},
	{"views.switch", "Switch view"},
	{"views.configure-project", "Configure this project's top bar"},
	{"views.configure-global", "Configure the top bar everywhere"},
	{"views.pin-project", "Pin the view in this project"},
	{"views.pin-global", "Pin the view everywhere"},
}

var (
	builtinIDs    = map[string]bool{}
	builtinGroups = map[string]bool{"project": true}
)

func init() {
	for _, a := range BuiltinActions {
		builtinIDs[a.ID] = true
		builtinGroups[group(a.ID)] = true
	}
}

func group(id string) string {
	g, _, _ := strings.Cut(id, ".")
	return g
}

// IsBuiltin reports whether id is one of hop's own actions.
func IsBuiltin(id string) bool { return builtinIDs[id] }

// MatchID reports whether id matches any pattern; "*" works as in file names.
func MatchID(patterns []string, id string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, id); ok {
			return true
		}
	}
	return false
}

// UnknownIDs lists the IDs and patterns in [keys] and [actions] that name no
// action. commands are the IDs of every custom and JavaScript command; more
// says that scripts make others later, so only hop's own groups are certain.
func (c Config) UnknownIDs(commands []string, more bool) []string {
	var out []string
	check := func(where, id string) {
		g := group(id)
		if g == "project" || g == "view" { // these depend on the project
			return
		}
		pat := []string{id}
		for known := range builtinIDs {
			if MatchID(pat, known) {
				return
			}
		}
		for _, known := range commands {
			if MatchID(pat, known) {
				return
			}
		}
		if more && !builtinGroups[g] {
			return
		}
		out = append(out, where+": no action "+quote(id)+` ("hop actions" lists them)`)
	}
	for _, id := range sortedKeys(c.Keys) {
		check("keys", id)
	}
	for _, id := range c.Actions.Hide {
		check("actions.hide", id)
	}
	for _, id := range c.Actions.Suggest {
		check("actions.suggest", id)
	}
	return out
}
