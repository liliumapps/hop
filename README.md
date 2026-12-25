# hop

Jump between git repos and workspace folders, browse files with rich terminal
previews, and review, stage, and commit git changes — from one full-screen TUI
built for terminal-first, agentic workflows. Runs on macOS and Linux.

<a href="https://hop.liliumapps.com"><img src="docs/badges/website.svg" alt="Website and guide: hop.liliumapps.com" height="44" align="middle"></a>
<a href="https://buymeacoffee.com/liliumapps"><img src="https://cdn.buymeacoffee.com/buttons/v2/default-yellow.png" alt="Buy us a coffee" height="44" align="middle"></a>

![Reviewing changes in hop](docs/screenshots/changes.png)

## Install

With Homebrew on macOS:

```sh
brew install --cask liliumapps/tap/hop
```

Or with the installer on macOS or Linux, which checks the download and puts hop in
`~/.local/bin`:

```sh
curl -fsSL https://raw.githubusercontent.com/liliumapps/hop/main/install.sh | sh
```

Then add hop to your shell. It needs `git`.

```sh
echo 'eval "$(hop init zsh)"' >> ~/.zshrc     # or: hop init bash / hop init fish
```

To build it instead, install [Go](https://go.dev/dl/) 1.25 or later, clone this repository,
and run `make install`.

## Use

```text
hop              the places list: workspaces and repos, last used first
hop <file>       open a file directly in the rich previewer (Glamour MD, code, JSON, CSV…)
hop <words>      jump to the best match (Tab completes ranked matches)
hop . [folder]   stay here: this repo, or only the repos in this folder
hop -f [path]    browse & preview files in a folder or file (respects .gitignore)
hop -c [repo]    open git changes & diff review for a repo
hop --view <id>  open any built-in or custom view (log, search, docs, todos…)
hop -w           only the repos of this workspace (root_markers), else all
hop -a           every place, also with start = "here" in config.toml
hop -  /  hop +  back / forward in this shell
```

`hop init zsh --key '^G'` also binds a key to `hop -w`.

hop stays where you start it. After `hop .`, `-c`, `-f`, `--view`, or `hop <file>`, `esc` steps
back within that repo and then quits, and `0` returns to it from another repo. "All places" in
`^k`, or a click on the name at the top left, shows every repo. `ctrl+c` quits from anywhere.
Set `start = "here"` to have plain `hop` open the repo or folder you are in.

## Places & workspaces

![The places list](docs/screenshots/places.png)

Places has one row per workspace, a folder that holds several repos, and one per repo that is
in none. Pinned places lead, then what you used last. `→` on a workspace lists its repos,
however deep they are. Type to find workspaces and the repos inside them; `tab` lists only the
changed repos. The preview shows changes, commits, and the README's opening.

hop finds workspaces by itself, so new ones need no setup:

```toml
# Where to look. Each folder in a root that holds repos is a workspace.
roots        = ["~/work", "~/code"]
# A folder holding one of these is a workspace too, however deep it is.
root_markers = [".workspace"]
hide         = ["~/work/old-*"]

# Repos from any folders in one list. Patterns also take in folders made later.
[[workspace]]
name    = "Tickets"
folders = ["~/work/TICKET-*", "~/code/shared-ui"]
```

A dot and a number mark changed files, `↑` commits to push, `↓` commits to pull, and `≡`
stashes. Clean repos are dimmed, a branch shows only when it is not the usual one (`main`,
`mainline`, …), and the time is the last commit or edit.

- `→` on a folder opens it as a workspace of its repos.
- `→` on a repo opens **Changes** when dirty, or **Files** when clean (`1` / `2` switches instantly).
- `^p` opens **Files** for the selected repo or folder; `^f` searches across it. In a
  folder of repos the search runs repo by repo, each with its own `.gitignore`.
- `^s` **syncs a folder**: fetches every repo and fast-forwards the clean ones that are only
  behind, then reports what moved and what was left alone (diverged, local changes, no upstream).
- After any fetch (manual, `auto_fetch`, or sync), repos whose upstream got new commits show
  **`↓N new`** until you open them.
- `^k` → Pin keeps a place at the top, and Hide takes one out. `^r` scans for new repos; so does
  `hop --refresh`, or `hop --refresh <folder>` for one folder.
- `^k` → Delete folder moves the selected repo or folder to the system trash, after asking.
  Repos deleted outside hop leave the list on their own.

### Worktrees

![The worktree dashboard](docs/screenshots/worktrees.png)

`^t` in Places shows every repo's worktrees, `W` in a repo shows its own: branch,
commits ahead, changes, and last activity, so you can see what each agent is
doing. `enter` reviews one, `g` goes there, `n` makes one, `d` removes one.

## Files & rich preview (`2`)

The file tree respects `.gitignore` (repo, nested, `.git/info/exclude`, and global
`core.excludesFile`) and keeps build/dependency/OS junk (`node_modules`, `dist`,
`build`, `target`, `vendor`, `.DS_Store`, `*.swp`, etc.) out of the way. Press `.`
to temporarily reveal ignored files (dimmed).

Built-in type-specific renderers:

- **Markdown (`.md`, `.mdx`)** — rendered with `charmbracelet/glamour` styled to hop's Lilium palette, with `m` raw/rendered toggle, `O` heading outline jump, and `enter` to follow local links (`docs/spec.md`, `file.go#L42`).
- **Source code & configs** — Chroma syntax highlighting (filename, extension, and shebang detection), line numbers, soft wrap (`w`), symbol/section outline (`O`), and git blame in the status bar.
- **JSON & JSONL** — auto pretty-printed (including minified JSON) with key outline; `.jsonl`/`.ndjson` rendered as numbered record blocks.
- **CSV & TSV** — auto-aligned Unicode tables with styled headers and right-aligned numbers.
- **Logs (`.log`)** — semantic timestamp/level/key=value highlighting + error outline + `F` follow/tail mode.
- **Images (`.png`, `.jpg`, `.gif`)** — 24-bit truecolor Unicode half-block preview + dimensions/size.
- **Archives (`.zip`, `.tar`, `.tar.gz`, `.tgz`), PDF (`pdftotext`), SQLite (`sqlite3`)** — structured listings and previews without extracting or leaving the terminal.
- **Binaries** — clean metadata card (MIME, size, permissions, SHA-256) + hex/ASCII dump.

Agentic workflow ergonomics:

- **Live auto-reload** — files edited on disk by an agent refresh automatically while keeping your scroll position (or pinning to bottom in `F` follow mode).
- **Visual selection & AI copy** — `V` selects a line range; `y` copies text, `Y` copies `path:line` / `path:start-end`, and `C` copies a fenced Markdown code block with file path & line range ready to paste back into an AI prompt.
- **Sidebar modes** — `/` fuzzy-filters files (showing recent files while empty; `enter` reveals and focuses the file in the tree), `t` cycles **Tree → Recent (MRU + dirty + newest) → Docs**, `d` filters to docs & Markdown only.
- **Quick Open & Persistent Search** — `^p` shows recent files immediately and fuzzy-opens any file as you type; `^f` (or tab `4 Search`) opens a persistent split-pane ripgrep / `git grep` view with live file preview at the matching line.
- **Customizable Top Bar & On-Demand Views (`1`–`9`, `^v`, clickable)** — Default bar is `1 Changes`, `2 Files`, `3 Log`, `4 Search` (with `0` / clicking the breadcrumb back to Places). Focused built-in views (`docs`, `recent`, `configs`, `data`, `tests`, `assets`) and custom `[[view]]`s stay on demand (`^v` / `^k`) unless pinned (`bar = true`, `views = [...]`, or live via `^k` → *"Choose the tabs"*). Custom views support project scoping via `repos`, `exclude_repos`, `detect`, or repo-local `.hop.toml`.
- **Persisted state** — global viewing preferences (diff layout `v`, whole-file context `w`, soft wrap `w`, sidebar toggle `b`, global top bar) and per-project state (active view, project top bar, expanded folders, last file & scroll/raw position, MRU files, `.` ignored toggle, `p` preview toggle) persist across restarts in `~/.local/state/hop/state.json`. Reset anytime via `^k` → "Reset saved view state".

## Changes (`1`) & Log (`3`)

**Changes (`1`)** holds the working tree (conflicts, changes, staged files, stashes) with
lines added and removed per file; **Log (`3`)** holds the branch's commits and
**"Compare with base"**, with an `↑N` badge for unpushed commits. Diffs refresh as files
change on disk, and hop won't stage a diff that is out of date.

In the log, the files of the selected commit or comparison show as a tree below the list.
`tab` moves through commits, files, and diff; a file selected in the tree scrolls the diff to
it, and the tree follows as you scroll. `enter` on a folder folds it. The tree hides on a
short terminal, where `O` still lists the files.

**Compare two refs…** (`^k`, `C` in the branch popup, or `o` on a commit) asks for a source
and a destination, each a branch, tag, commit, or anything git can resolve, such as
`HEAD~3`. The log then holds the commits only the source has and one row with the whole
diff. `s` swaps the two, `d` switches between what the source added since they split and
every difference, and `esc` returns to the full log.

| Key | Does |
| --- | --- |
| `space` | stage or unstage the file |
| `s` / `u` | stage or unstage the hunk, or just the lines selected with `V` |
| `V` in the list | select several files; `space` `D` `x` `A` `i` then act on all of them |
| `i` | add an untracked file, its folder, or its type to `.gitignore` |
| `t` | in a conflict: keep ours, theirs, or both |
| `D`, then `z` | discard the hunk, selected lines, or file, then undo it |
| `c` | commit what is staged, or everything when nothing is |
| `x` | mark the file reviewed (✓); the mark clears if the file changes again |
| `L` | show only what changed since your last look |
| `M` | mark everything as seen |
| `w` / `v` | whole file / next layout (inline, side by side) |
| `n` `N` / `]` `[` | next and previous hunk, conflict, or match / file |
| `p` | diff or rendered preview |
| `/` | search inside the diff |
| `y` `Y` `C` | copy the lines, `path:line`, or a Markdown snippet |
| `e` | open your editor at the line |
| `enter` in the diff | open the file in Files at the line |
| `o` | open the file with its default app, in the file manager, or on the remote; its history; copy its path. On a commit in Log: restore the file, add staged files to it, cherry-pick, revert, reset, branch |

### Feedback for an agent

Press `A` on a line in a diff or any file, on a hunk's heading, or on lines selected with `V`,
and write what should change right under the code. In a list of files, `A` comments on the whole
file. Comments stay in place under their lines, even as the file changes, until you delete them:
`A` on one edits it, `X` deletes it, and `(` `)` move between them. `a` starts your coding agent in the repo with all of them
as its prompt; `^y` copies that prompt instead. Set `agent` to pick one (`claude`, `codex`,
`gemini`, or your own command); otherwise hop offers those installed.

Inside [Herdr](https://herdr.dev), an agent already running in the repo is offered first, and
gets the notes as its next message. The plugin in [`herdr/`](herdr/README.md) adds keys that
open hop in a popup or a tab: go to any repo as a workspace, or review the focused pane's repo.
`hop init herdr-app` does the same for the Herdr desktop app.

## Commands (`:` / `^k`)

`^k` opens the command palette everywhere (`:` in Changes/Files, `/` on an empty
Places list). Every action is listed as `Category  Command`, searchable by either.
It opens with the likely ones, and typing searches all of them.
`?` shows the keys for the current screen; `esc` steps back.

| Category | Commands | Keys (repo screens) |
| --- | --- | --- |
| **Sync** | fetch, pull (fast-forward, or with rebase when both sides have commits), push / push and set upstream, force push with lease (when diverged) | `f` `U` `P` |
| **Branch** | switch (local and remote branches; remote ones get a tracking branch), previous branch, new, rename, merge into current, rebase onto, delete, clean up merged and gone branches, compare with base, compare two refs, branch & sync details | `B` `-` |
| **Commit** | commit staged / all (full message via `^e`), amend, undo last commit, cherry-pick from another branch; in Log: add staged files to a commit, fold in fixups, cherry-pick onto a branch, revert a commit, reset the branch to a commit (keeps changes), new branch from a commit | `c` |
| **Resolve** | keep ours, theirs, or both; abort or continue a merge, rebase, cherry-pick, or revert in progress | `t` |
| **Stage / Stash** | stage or discard files, hunks, and lines; select several files; add to `.gitignore`; undo a discard; stash, stash staged, pop, apply, drop | `space` `s` `u` `D` `z` `V` `i` `S` |
| **Worktree** | show, new, remove | `W` |
| **Workspace** | sync all, fetch all, pull all, switch all to a branch, search across all repos, changes across all repos | `^s` |

Switching branches with local changes in the way offers to carry them over (stash, switch,
reapply). Rebase, revert, cherry-pick, and pull-with-rebase abort on conflicts so nothing is left half
done; a conflicted merge stays for you to resolve, with **Resolve → Abort merge** one key away.

## Settings

![hop with the light theme](docs/screenshots/changes-light.png)

hop follows your terminal's background; set `theme` to `dark` or `light` to choose. Large windows get
some space around and between the panes; `compact = true` uses it for content instead.

All optional, in `~/.config/hop/config.toml`. `^k` → "Edit hop settings" creates a
documented config covering: `theme`, `compact`, `agent`, `roots`, `[[workspace]]`, `hide`, `root_markers`, `learn_levels`,
`editor`, `opener`, `handoff`, `wide_at`, external `diff` renderer, `file_ignore`,
`show_ignored`, `preview_wrap`, custom `[[preview]]` renderers, `auto_fetch` (fetch repos on
screen, and every repo of an opened folder, in the background every interval; off by default),
`start`, `keep_open`, and `workers`.

```toml
views        = ["changes", "files", "log", "search"]
file_ignore  = ["*.lock", "generated/"]
preview_wrap = false

# On-demand saved grep view (not in top bar; open via ^v or ^k)
[[view]]
id    = "todos"
name  = "TODOs"
kind  = "grep"
query = "TODO|FIXME|HACK"
regex = true

# Project-scoped view auto-pinned to top bar only under ~/Projects/LiliumApps
[[view]]
id         = "specs"
name       = "Specs"
repos      = ["~/Projects/LiliumApps/**"]
bar        = true
hide_empty = true
include    = ["docs/**/*.md", "AGENTS.md", "CLAUDE.md"]

[[preview]]
match = "*.parquet"
run   = "duckdb -c \"SELECT * FROM '{file}' LIMIT 50\""
```

## Make it yours

Every action has an id. `hop actions` lists them with their keys, `hop config check` finds
mistakes (typos, clashing keys, broken scripts), and "Edit hop settings" also writes a JSON
Schema next to `config.toml`, so editors with a TOML extension complete and check it.

```toml
[keys]                          # one key, a list, or "" for none
"place.trash" = "^x"
"git.fetch"   = ["f", "f5"]

[actions]                       # ids or patterns
hide    = ["git.force-push"]    # out of the palette; keys still work
suggest = ["my.deploy"]         # listed first

[[command]]                     # only name and run are needed
id      = "my.deploy"
name    = "Deploy {repo}"
run     = "./deploy.sh"
key     = "^y"
on      = ["list", "changes"]   # screens: list changes log files search
target  = "repo"                # repo | folder | each (every repo in it) | any
when    = { files = "deploy.sh", branch = "main", dirty = false }
confirm = "Deploy {repo} from {branch}?"
output  = "terminal"            # status | terminal | silent

[[hook]]                        # repo.opened, repo.fetched, repo.removed, command.done
on  = "repo.fetched"
run = 'test "$HOP_NEW" -gt 0 && say "new commits"'
```

Your keys win over built-in ones, and the footer and `?` follow. Enter, esc, tab, arrows,
digits, and vim movement stay fixed. Commands and hooks get the context as variables:
`HOP_REPO`, `HOP_PATH`, `HOP_FOLDER`, `HOP_REPOS`, `HOP_BRANCH`, `HOP_UPSTREAM`, `HOP_AHEAD`,
`HOP_BEHIND`, `HOP_FILE`, `HOP_LINE`, `HOP_COMMIT`, and `HOP_SCREEN`; hooks also get `HOP_EVENT`,
`HOP_NEW`, `HOP_COMMAND`, and `HOP_OK`. Quote them in `run`.

### JavaScript

Put `.mjs` files in `~/.config/hop/commands/` (`hop init js` writes types and an example).
`hop.command()` takes the same fields, where `when`, `confirm`, and `suggest` can be functions,
and `run` can ask, pick, show progress, and drive hop:

```js
export default (hop) => {
  hop.command({
    id: "my.tidy",
    name: "Trash repos on gone branches",
    target: "any",
    async run() {
      for (const p of await hop.places()) {
        if (p.kind === "repo" && p.changed === 0 && p.branch?.startsWith("old/")) await hop.trash(p.path);
      }
      await hop.run("hop.rescan");
    },
  });
  hop.on("repo.removed", (e) => hop.notify("gone: " + e.repo));
};
```

### Project commands

A repo can carry `[[command]]` and `[[view]]` blocks in `.hop.toml`. Their ids start with
`project.`, and they never take a key that hop or you already use. hop asks before it runs one, and
asks again when the file changes. Trust covers `.hop.toml` itself, not the scripts it calls.

## Support hop

hop is free and open source. If it is useful to you, you can buy us a coffee, once or monthly.
It helps fund development.

<a href="https://buymeacoffee.com/liliumapps"><img src="https://cdn.buymeacoffee.com/buttons/v2/default-yellow.png" alt="Buy us a coffee" height="50"></a>

## License

[MIT](LICENSE), by [Lilium Apps](https://liliumapps.com).
