# hop

Jump between git repos, monorepo packages, and the folders that group them,
and see what changed in each, from one list in the terminal.

```sh
make install                                  # builds hop into ~/.local/bin
echo 'eval "$(hop init zsh)"' >> ~/.zshrc     # or: hop init bash / hop init fish
```

```text
hop              recent places and projects, with git status and diffs
hop <words>      jump to the best match (opens the list when nothing matches)
hop -  /  hop +  back / forward in this shell
```

In the list: type to filter, `enter` to go, `→` for changed files and diffs
(`space` stages or unstages, `e` edits, `g` opens lazygit or tig), `tab` shows
only repos with changes, `^r` rescans.

hop needs no setup. It scans common code folders (`~/code`, `~/src`,
`~/projects`, `~/workspace`, ...), and when you `cd` into a repo it learns the
folder around it and finds the sibling repos. Monorepo packages come from
`go.work`, npm/pnpm workspaces, Cargo workspaces, and Gradle settings.
Optional settings go in `~/.config/hop/config.toml`:

```toml
[[root]]
path  = "~/somewhere/else"
depth = 4

ignore  = ["generated"]   # extra folder names to skip
handoff = "lazygit"       # git tool for `g`
```

See [PROPOSAL.md](./PROPOSAL.md) for the design.
