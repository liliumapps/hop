# hop

Jump between git repos and workspace folders, browse files with rich terminal
previews, and review, stage, and commit git changes — from one full-screen TUI
built for terminal-first, agentic workflows.

```sh
make install                                  # builds hop into ~/.local/bin
echo 'eval "$(hop init zsh)"' >> ~/.zshrc     # or: hop init bash / hop init fish
```

```text
hop              the places list: nearby repos first, then history, then the rest
hop <file>       open a file directly in the rich previewer (Glamour MD, code, JSON, CSV…)
hop <words>      jump to the best match (Tab completes ranked matches)
hop .            smart view for here: repo/files view, or workspace dashboard for folders
hop -f [path]    browse & preview files in a folder or file (respects .gitignore)
hop -c [repo]    open git changes & diff review for a repo
hop --view <id>  open any built-in or custom view (log, search, docs, todos…)
hop -s <dir>     places list scoped to <dir>
hop -w           scoped to the nearest workspace root (root_markers), else global
hop -  /  hop +  back / forward in this shell
```

`hop init zsh --key '^G'` also binds a key to `hop -w`.

## Places & workspaces

Places are ordered by folder distance from where you are (siblings, parent,
the folders a few levels up), then by history, then everything else. Each repo
shows its branch, changes, ahead/behind, and stashes; the preview shows recent
commits and a Glamour-rendered README excerpt.

- `→` on a folder opens it as a workspace dashboard with repo, branch, and state columns.
- `→` on a repo opens **Changes** when dirty, or **Files** when clean (`1` / `2` switches instantly).
- `^p` opens **Files** directly for any selected repo or folder; `^f` greps across it. In a
  folder of repos the search runs repo by repo, each with its own `.gitignore`.
- `^s` **syncs a folder**: fetches every repo and fast-forwards the clean ones that are only
  behind, then reports what moved and what was left alone (diverged, local changes, no upstream).
- After any fetch (manual, `auto_fetch`, or sync), repos whose upstream got new commits show
  **`↓N new`** until you open them, so you see upstream changes without visiting each repo.
- Pinned places (`^k` → Pin) stay at the top with a ★, and hop reopens where you left off.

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
- **Customizable Top Bar & On-Demand Views (`1`–`9`, `^v`, clickable)** — Default bar is `1 Changes`, `2 Files`, `3 Log`, `4 Search` (with `0` / clicking the breadcrumb back to Places). Focused built-in views (`docs`, `recent`, `configs`, `data`, `tests`, `assets`) and custom `[[view]]`s stay on demand (`^v` / `^k`) unless pinned (`bar = true`, `views = [...]`, or live via `^k` → *"Configure top bar views"*). Custom views support project scoping via `repos`, `exclude_repos`, `detect`, or repo-local `.hop.toml`.
- **Persisted state** — global viewing preferences (diff layout `v`, whole-file context `c`, soft wrap `w`, sidebar toggle `b`, global top bar) and per-project state (active view, project top bar, expanded folders, last file & scroll/raw position, MRU files, `.` ignored toggle, `p` preview toggle) persist across restarts in `~/.local/state/hop/state.json`. Reset anytime via `^k` → "Reset saved view state".

## Changes (`1`) & Log (`3`)

**Changes (`1`)** focuses on the working tree (conflicts, unstaged/untracked changes,
staged files, stashes); **Log (`3`)** holds branch commit history and **"Compare with base"**
with an `↑N` badge for unpushed commits.

- `p` toggles between **Diff** and **Rendered Preview** right inside Changes (great for reviewing Markdown plans/specs or structured data).
- `s`/`u` stage or unstage the hunk under the cursor; `space` stages/unstages the whole file.
- `/` searches inside the diff (`n`/`N` next/prev match or hunk); `V` + `y`/`Y`/`C` copies lines, `path:line` refs, or AI snippets; `e` opens your editor at the line.

## Commands (`:` / `^k`)

`^k` opens the command palette everywhere (`:` in Changes/Files, `/` on an empty
Places list). Every action is listed as `Category  Command`, searchable by either.
`?` shows the keys for the current screen; `esc` steps back.

| Category | Commands | Keys (repo screens) |
| --- | --- | --- |
| **Sync** | fetch, pull (fast-forward), pull with rebase, push / push and set upstream, force push with lease (when diverged) | `f` `U` `P` |
| **Branch** | switch (local and remote branches; remote ones get a tracking branch), previous branch, new, rename, merge into current, rebase onto, delete, clean up merged and gone branches, compare with base, branch & sync details | `B` `-` |
| **Commit** | commit staged / all (full message via `^e`), amend, undo last commit; in Log: revert a commit, reset the branch to a commit (keeps changes), new branch from a commit | |
| **Resolve** | abort or continue a merge, rebase, cherry-pick, or revert in progress | |
| **Stage / Stash** | stage or discard files and hunks; stash, stash staged, pop, apply, drop | `space` `s` `u` `S` |
| **Workspace** | sync all, fetch all, pull all, switch all to a branch, search across all repos, changes across all repos | `^s` |

Switching branches with local changes in the way offers to carry them over (stash, switch,
reapply). Rebase, revert, and pull-with-rebase abort on conflicts so nothing is left half
done; a conflicted merge stays for you to resolve, with **Resolve → Abort merge** one key away.

## Settings

All optional, in `~/.config/hop/config.toml`. `^k` → "Edit hop settings" creates a
documented config covering: extra scan roots, `learn_levels`, `root_markers`,
`editor`, `opener`, `handoff`, `wide_at`, external `diff` renderer, `file_ignore`,
`show_ignored`, `preview_wrap`, custom `[[preview]]` renderers, `auto_fetch` (fetch repos on
screen, and every repo of an opened folder, in the background every interval; off by default),
`keep_open`, and `workers`.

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

## Custom & JavaScript commands

Add shell commands via `[[command]]` blocks in `config.toml` (receiving `HOP_REPO`,
`HOP_PATH`, `HOP_FILE`, `HOP_LINE`, `HOP_BRANCH`, `HOP_COMMIT`, `HOP_FOLDER`, and
`HOP_SCREEN`), or `.mjs` scripts in `~/.config/hop/commands/` (`hop init js` writes
`hop.d.ts` and an example).
