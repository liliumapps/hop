# hop

Jump between git repos, monorepo packages, and the folders that group them,
and review, stage, and commit their changes, from one full-screen terminal UI.

```sh
make install                                  # builds hop into ~/.local/bin
echo 'eval "$(hop init zsh)"' >> ~/.zshrc     # or: hop init bash / hop init fish
```

```text
hop              the list: nearby places first, then history, then the rest
hop <words>      jump to the best match (Tab completes ranked matches)
hop .            the list scoped to this folder (hop -s <dir> for another)
hop -w           scoped to the nearest workspace root (root_markers), else global
hop -  /  hop +  back / forward in this shell
```

`hop init zsh --key '^G'` also binds a key to `hop -w`.

## The list

Places are ordered by folder distance from where you are (siblings, parent,
the folders a few levels up), then by history, then everything else. Each repo
shows its branch, changes, ahead/behind, and stashes; the preview shows recent
commits and the README. `→` on a folder opens it as a workspace dashboard with
repo, branch, and state columns; `→` on a repo opens its changes.
Pinned places (`/` → Pin) stay at the top with a ★, and hop reopens in the
folders and selection you left, per starting folder. `?` shows the keys for
the current screen.

## The changes view

The sidebar lists changed and staged files, stashes, and the branch history;
selecting any of them shows its diff with syntax colours, inline or side by
side. In the diff, `s`/`u` stage or unstage the hunk under the cursor, `space`
stages the whole file, and `e` opens your editor at the line.

## Commands

`/` opens the palette: every action for the current screen as
`Category  Command`, searchable by either. Commit (with a full message in your
editor via `ctrl+e`), amend, stash, pull, pull with rebase, push, switch
branch, compare with the branch base, copy a remote URL to a line, and the
workspace commands (pull all, fetch all, changes across all repos), and
"Clone repo…", which clones into the folder you are in and takes you there. Commands
that cannot be undone ask first; background work shows progress in the status
line. `esc` steps back one level.

## Settings

All optional, in `~/.config/hop/config.toml`. `/` then "Edit hop settings"
creates a file that documents every one: extra scan roots, `learn_levels`,
`root_markers`, `editor`, `opener`, `handoff`, `wide_at`, an external `diff`
renderer, `auto_fetch`, `keep_open`, and `workers`. Unknown keys are reported
when hop starts.

hop scans common code folders (`~/code`, `~/src`, `~/projects`,
`~/workspace`, ...), and when you `cd` into a repo it learns the folder around
it. Monorepo packages come from `go.work`, npm/pnpm workspaces, Cargo
workspaces, and Gradle settings.

## Custom commands

Add your own palette commands in `config.toml`. `run` is a shell command, or a
script in any language; it gets the context in environment variables:
`HOP_REPO`, `HOP_PATH`, `HOP_FILE`, `HOP_LINE`, `HOP_BRANCH`, `HOP_COMMIT`,
`HOP_FOLDER`, and `HOP_SCREEN`.

```toml
[[command]]
name     = "Open pull request"
category = "Branch"                 # default "Custom"
key      = "^p"                     # optional
run      = "gh pr view --web || gh pr create --web"

[[command]]
name   = "Run tests"
run    = "make test"
output = "terminal"                 # status (default) | terminal | silent

[[command]]
name    = "Clean build output"
where   = "each"                    # repo (default) | folder | each | any
run     = "rm -rf build"
confirm = "Delete build/ in every repo?"
```

## JavaScript commands

For commands that need logic, add `.mjs` files to `~/.config/hop/commands/`.
They run with your installed Node (full Node: `import`, npm packages, `fs`,
`fetch`), and hop's UI is a call away. `hop init js` writes `hop.d.ts` (types
for your editor) and an example.

```js
export default (hop) => {
  hop.command({
    name: "Open pull request",
    category: "Branch",
    key: "^p",
    when: (ctx) => ctx.branch !== "main",
    async run(ctx) {
      const title = await hop.ask("PR title", { initial: ctx.commit?.subject });
      if (!title) return;
      await hop.sh(["gh", "pr", "create", "--fill", "--title", title]);
      await hop.notify("PR created");
    },
  });
  hop.commands({ category: "Copy" }, [
    { name: "Copy branch name", run: (ctx) => hop.copy(ctx.branch) },
  ]);
  hop.provide({ category: "npm", commands: (ctx) => [/* made fresh each time */] });
};
```

`hop.ask`, `hop.confirm`, `hop.pick`, `hop.notify`, `hop.progress`, `hop.open`,
`hop.edit`, `hop.copy`, `hop.cd`, `hop.refresh`, and `hop.terminal` use hop's
UI; `hop.sh`, `hop.git`, `hop.each`, and `hop.status` are helpers in Node.
`ctrl+c` stops a running command; "Reload commands" picks up edits; output
from `console.log` goes to `~/.local/state/hop/commands.log`.

## Adding a built-in command

Built-in, `config.toml`, and JavaScript commands are all actions, and run
through one pipeline: a key press and a palette choice both look the action
up, check `when`, ask `confirm`, and run it (long work as a status-line job).
A built-in is one `action` in the `internal/tui/actions_*.go` file of its
category (screen, name, key, optional `when` and `confirm`, and `run`),
registered in that file's `init`.
