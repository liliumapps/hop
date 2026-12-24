# hop for Herdr

Use [hop](../README.md) inside [Herdr](https://herdr.dev), in a popup over your agents.

- **Go to a repo** (`liliumapps.hop.go`): pick any repo. Its workspace is focused, or
  opened if there is none.
- **Open this folder** (`liliumapps.hop.here`): the focused pane's repo, or the repos in its
  folder, like `hop .`. `esc` closes it.
- **Review** (`liliumapps.hop.review`): the changes in the focused pane's repo. Press `A` to
  leave a note, then `a` to send your notes to the agent already working there.
- **In a tab** (`liliumapps.hop.here-tab`, `liliumapps.hop.review-tab`): the same two, in a tab
  that stays open.

This page is about Herdr in the terminal. For the desktop app, see
[below](#the-herdr-desktop-app).

Needs Herdr 0.9 or later on macOS or Linux, and `hop` on the `PATH` Herdr was started with.

## Install

The plugin runs the `hop` program, so install that first:

```bash
brew install --cask liliumapps/tap/hop   # macOS
# or, on macOS and Linux:
curl -fsSL https://raw.githubusercontent.com/liliumapps/hop/main/install.sh | sh
```

Then add the plugin:

```bash
herdr plugin install liliumapps/hop/herdr
```

Or do both from a checkout of this repository with `make herdr`.

Then pick keys in `~/.config/herdr/config.toml`, and run `herdr server reload-config`:

```toml
[[keys.command]]
key = "prefix+f"
type = "plugin_action"
command = "liliumapps.hop.go"
description = "hop: go to a repo"

[[keys.command]]
key = "prefix+."
type = "plugin_action"
command = "liliumapps.hop.here"
description = "hop: open this folder"

[[keys.command]]
key = "prefix+>"
type = "plugin_action"
command = "liliumapps.hop.here-tab"
description = "hop: open this folder in a tab"

[[keys.command]]
key = "prefix+i"
type = "plugin_action"
command = "liliumapps.hop.review"
description = "hop: review changes"

[[keys.command]]
key = "prefix+shift+i"
type = "plugin_action"
command = "liliumapps.hop.review-tab"
description = "hop: review changes in a tab"
```

If a key does nothing, `herdr plugin log list --plugin liliumapps.hop` says why.
To remove the plugin, run `herdr plugin uninstall liliumapps.hop`, or `make herdr-remove` if
you used `make herdr` (while Herdr is running).

## Good to know

- An agent waiting for an answer gets nothing until you reply to it; your notes are kept.
- Sending works in any hop inside Herdr, not only in the popup.

## The Herdr desktop app

The app does not run these plugins, so hop adds its own mods to it:

```bash
make herdr-app   # or, with hop installed: hop init herdr-app
```

Then add keys to `"global"` in `~/.config/herdr-app/keys.json`; the app reloads it by itself:

```json
"cmd-shift-o": "mod.open:hop-go",
"cmd-shift-e": "mod.open:hop-here",
"cmd-alt-e": "mod.open:hop-here-tab",
"cmd-shift-r": "mod.open:hop-review",
"cmd-alt-r": "mod.open:hop-review-tab",
```

The same key closes hop again. They are in the command palette too. Run the command again
if you move hop. To remove it, delete the `hop-*` folders in `~/.config/herdr-app/mods`.
Work on other machines is not supported: hop looks at the repos on this one.
