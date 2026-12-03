# hop - Repo-Aware Navigation and Git Changes

> **Status:** v0 implemented (navigation, discovery, list with live git state,
> changes view with diffs and staging). This file is the design note; see
> [README.md](./README.md) for usage.

---

## 1. Summary

`hop` is to git repositories what `zoxide` is to directories, plus a
changed-files and diff view, in one Bubble Tea TUI. It understands:

1. **Repos** - a directory with `.git` (dir or `gitdir:` file, so worktrees too).
2. **Monorepo units** - packages declared by `go.work`, npm/pnpm workspaces,
   Cargo workspaces, and Gradle `settings.gradle(.kts)`.
3. **Groups** - non-git folders holding repos (`~/Documents/LiliumApps`, a
   workspace `src/` folder, `~/code`).

Prior art and the gap:

| Tool | Does | Missing |
|---|---|---|
| zoxide, autojump | Frecency directory jumps | No repos, packages, or git state. |
| ghq | Tidy clone tree | No TUI, frecency, or status. |
| lazygit, gitui, tig | Rich single-repo git | One repo at a time, no navigation. |
| gita, mani | Multi-repo status | CLI tables, no jumping or history. |

---

## 2. Principles

1. **Simple and stupid.** Three commands to remember: `hop`, `hop <words>`,
   `hop -`/`hop +`. Everything else happens in the one list or automatically.
2. **Zero config.** Common code folders are scanned; every repo you `cd` into
   teaches hop the folder around it. Config only adds roots and preferences.
3. **The shell owns `cd`.** hop writes the chosen path to `$HOP_OUT`; the
   shell function `cd`s there.
4. **Git is the source of truth.** Shell out to the user's `git` with
   `--no-optional-locks`; never persist git state.
5. **Fast path never runs git.** Jumping reads the cached index only; git runs
   in a bounded worker pool for visible rows and streams into the UI.
6. **Read-mostly.** Writes are explicit and local: stage, unstage, fetch.
   hop never commits, pushes, resets, checks out, or pulls.

---

## 3. Model

```go
type Place struct {
    Path     string // absolute, symlinks resolved
    Name     string // "LumenDesktop", "dev-dexter/packages/cli"
    Kind     Kind   // group | repo | unit
    Parent   string // repo of a unit; enclosing group of a repo or group
    Detector string // unit detector
    Learned  bool   // added by the shell hook rather than a scan
}
```

State (XDG paths):

| Path | Holds |
|---|---|
| `~/.config/hop/config.toml` | Optional roots, ignores, handoff tool, workers. |
| `~/.local/share/hop/index.json` | Cached places, scan time, learned roots. |
| `~/.local/share/hop/usage.json` | Per-place visit count and last visit. |
| `~/.local/state/hop/sessions/<shell pid>.json` | Back/forward stack, pruned after 7 days. |

---

## 4. Discovery and caching

- **Roots** = configured roots + common folders that exist (`~/code`, `~/src`,
  `~/dev`, `~/projects`, `~/repos`, `~/git`, `~/workspace`,
  `~/Developer`, `~/go/src`, `~/Documents/GitHub`, ...) + learned roots.
- **Scan:** walk each root to its depth (default 4; learned roots 3). A repo
  stops descent; a folder with repos below it is a group. Hidden folders and
  `node_modules`, `build`, `target`, `dist`, `vendor`, ... are skipped.
- **Learning:** the shell hook (`hop __record`) maps `$PWD` to the deepest unit
  or repo containing it. A repo not in the index is added with its units, and
  its parent (or grandparent, when still below `$HOME`) becomes a learned root;
  a detached background rescan then finds its siblings.
- **Cache:** the index is reused across runs. It is rescanned when missing,
  in the background when older than 6 hours, on open of the list when stale,
  and on `^r`. Learned places that still exist survive rescans.

---

## 5. Navigation

- `hop <words>`: words must appear in the path in order. Tiers: last word
  equals the folder name, prefixes it, is contained in it, or only matches the
  path. Within a tier: frecency (count × 4/2/0.5/0.25 by last visit within an
  hour/day/week/older), boosted for places in the current group; then repo
  before unit before group, then shorter path. The current directory is
  skipped. No match opens the list with the words as the filter.
- A path argument (`hop ../x`, `hop ~/y`) just goes there.
- `hop -` / `hop +` (optionally with a count) walk this shell's stack. The
  hook pushes a place only when it differs from the place at the cursor, so
  landing after back/forward does not truncate the forward history.

---

## 6. The list

Drawn inline under the prompt, never more than 10 rows, best match on top,
with the input at the bottom. Typing narrows the
rows; the count shows `shown/matches`.

Order with no filter: the current place, then by history (frecency) plus
context: repos and groups in the current group +2, packages of the current
repo +1 (so a big monorepo does not crowd out its siblings), then everything
else by path. With a filter, match quality comes first (exact name, then name
prefix/contains, then path, then fuzzy), and history plus context order the
matches inside each band.

Each repo or package row shows branch, change count, ahead/behind, and
stashes, loaded asynchronously for the shown rows.

| Key | Action |
|---|---|
| typing | filter |
| `enter` | go there |
| `↑`/`↓` | move |
| `→` | changes view for the repo (full screen) |
| `tab` | only repos with changes or unpushed/unpulled commits |
| `^f` / `^g` / `^e` | fetch / open git tool / open editor |
| `^r` | rescan |
| `esc` | clear filter, then quit |

### Changes view

Files grouped as Conflicts, Staged, Unstaged, Untracked on the left; coloured
`git diff` of the selected file on the right (index vs HEAD for staged, work
tree vs index otherwise, `/dev/null` for untracked).

| Key | Action |
|---|---|
| `↑`/`↓` | select file |
| `J`/`K` | scroll diff |
| `space` (`s`/`u`) | stage / unstage |
| `e` | edit file |
| `f` / `g` | fetch / open git tool (lazygit, gitui, tig, or `handoff`) |
| `enter` | go to the repo |
| `←`/`esc` | back to the list |

---

## 7. Shell integration

`hop init zsh|bash|fish [--cmd name] [--key seq]` prints a function that runs
hop with `HOP_OUT` and `HOP_SESSION` set and `cd`s to the result, plus the
record hook (zsh `chpwd`, bash `PROMPT_COMMAND`, fish `--on-variable PWD`)
and an optional key binding for the list.

---

## 8. Package layout

```text
internal/cli/       commands, state loading, rescans, record hook
internal/config/    config.toml, XDG paths, automatic and learned roots
internal/place/     Place, index, usage, atomic JSON stores
internal/discover/  root scan, Locate, monorepo unit detectors
internal/rank/      matching, frecency, recent ordering
internal/session/   per-shell back/forward stacks
internal/git/       git runner, porcelain v2 parser, diff, stage, fetch
internal/shell/     zsh, bash, fish scripts
internal/tui/       list and changes views
```

Go, Bubble Tea, bubbles, lipgloss, BurntSushi/toml. Standalone: no code shared
with other Lilium tools.

---

## 9. Next

- Hunk staging; branch-vs-merge-base diff ("what does this branch change?").
- Changed units: which monorepo packages a branch touches.
- Nx/Turbo/Bazel detectors; submodules.
- PowerShell; Windows path and `git.exe` performance.
- Release: Homebrew cask, install script.
