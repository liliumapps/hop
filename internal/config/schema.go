package config

import (
	"encoding/json"
	"reflect"
)

// SchemaFile is written next to config.toml for editors.
const SchemaFile = "config.schema.json"

var schemaDocs = map[string]string{
	"roots":               "Folders to scan for repos, instead of the usual ones (~/code, ~/src, ...).",
	"scan_depth":          "How many levels below a root to look. Default 4.",
	"hide":                "Folders or patterns left out of Places.",
	"workspace":           "Your own workspaces: repos from any folders in one list.",
	"workspace.name":      "Shown in Places.",
	"workspace.folders":   "Folders or patterns; every repo in them is included.",
	"ignore":              "Folder names never scanned.",
	"handoff":             "Git tool: a preset (lazygit, gitui, tig, fork) or a command with {dir}.",
	"editor":              "Editor: a preset (code, cursor, nvim) or a command with {file} {line} {dir}.",
	"opener":              "Folder opener: a preset (finder, iterm, yazi) or a command with {dir}.",
	"diff":                "External diff renderer reading a plain diff on stdin.",
	"diff_wide":           "Renderer for diff panes at least wide_at columns wide.",
	"wide_at":             "Columns at which diffs go side by side. Default 120.",
	"keep_open":           "Esc on the first screen does not quit.",
	"start":               "What hop alone opens. Default everywhere.",
	"workers":             "Parallel git processes. Default: the number of CPUs.",
	"learn_levels":        "Folders above a newly visited repo that hop may learn. Default 2.",
	"root_markers":        "Files or folders that mark a workspace.",
	"auto_fetch":          "Fetch in the background when older than this, such as 30m or 2h.",
	"theme":               "Colours. Default auto.",
	"compact":             "Leave out the space around and between the panes.",
	"agent":               "Coding agent for feedback: claude, codex, gemini, or a command with {prompt}.",
	"node":                "Node for JavaScript commands. Default: node on PATH.",
	"file_ignore":         "Extra patterns hidden in Files.",
	"show_ignored":        "Start Files with ignored files shown.",
	"preview_wrap":        "Wrap long lines in previews.",
	"preview":             "Custom previewers.",
	"preview.match":       "Glob for the file name or path.",
	"preview.run":         "Shell command; {file} {width} {height} are filled in.",
	"views":               "Top-bar tabs, by view id.",
	"view":                "Custom views.",
	"view.id":             "Name used in views and as the action view.<id>.",
	"view.name":           "Shown in the top bar.",
	"view.kind":           "Default files.",
	"view.bar":            "Pin to the top bar when it matches.",
	"view.hide_empty":     "Leave out of the top bar when no file matches.",
	"view.repos":          "Repo name or path globs.",
	"view.exclude_repos":  "Repos to leave out.",
	"view.detect":         "Only when one of these files or folders exists.",
	"view.include":        "File globs to show.",
	"view.exclude":        "File globs to leave out.",
	"view.layout":         "How files are listed.",
	"view.sort":           "Order of the files.",
	"view.show_ignored":   "Show ignored files in this view.",
	"view.preview":        "Rendered or raw previews.",
	"view.follow":         "Follow the end of the file.",
	"view.query":          "Text to search for (kind = grep).",
	"view.regex":          "The query is a regular expression.",
	"keys":                "Keys by action id: one key, a list, or \"\" for none.",
	"actions":             "How the palette lists actions.",
	"actions.hide":        "Action ids or patterns left out of the palette. Their keys still work.",
	"actions.suggest":     "Action ids or patterns listed first.",
	"command":             "Custom palette commands.",
	"command.id":          "Name for keys and actions. Default custom.<name>.",
	"command.name":        "Shown in the palette. {repo} {branch} {folder} {path} {file} {line} {commit} are filled in.",
	"command.category":    "Palette category. Default Custom.",
	"command.run":         "Shell command. It gets HOP_REPO, HOP_BRANCH, and more as variables.",
	"command.key":         "Key that runs it. In the list only ^, alt+, and function keys work.",
	"command.on":          "Screens that offer it. Default: all.",
	"command.target":      "repo: in the repo (default). folder: once in the folder. each: in every repo of the folder. any: always.",
	"command.when":        "Offer it only when all of these match.",
	"command.output":      "status: the last line (default). terminal: hands over the terminal. silent: nothing.",
	"command.confirm":     "A question asked first. Same placeholders as name.",
	"command.suggest":     "List it first in the palette.",
	"command.when.repos":  "Repo name or path globs.",
	"command.when.files":  "File globs; one existing match is enough.",
	"command.when.branch": "Branch globs.",
	"command.when.dirty":  "Has (or has no) local changes.",
	"hook":                "Shell commands run in the background when something happens.",
	"hook.on":             "The event.",
	"hook.run":            "Shell command. It also gets HOP_EVENT, HOP_NEW, HOP_COMMAND, and HOP_OK.",
	"hook.when":           "Run it only when all of these match.",
	"hook.when.repos":     "Repo name or path globs.",
	"hook.when.files":     "File globs; one existing match is enough.",
	"hook.when.branch":    "Branch globs.",
	"hook.when.dirty":     "Has (or has no) local changes.",
}

var schemaEnums = map[string][]string{
	"theme":          {"auto", "dark", "light"},
	"start":          {"everywhere", "here"},
	"view.kind":      {"files", "grep"},
	"view.layout":    {"tree", "flat"},
	"view.sort":      {"tree", "name", "recent"},
	"view.preview":   {"rendered", "raw"},
	"command.on":     Screens,
	"command.target": Targets,
	"command.output": Outputs,
	"hook.on":        Events,
}

var schemaRequired = map[string][]string{
	"workspace": {"name", "folders"}, "preview": {"match", "run"}, "view": {"id"}, "command": {"name", "run"}, "hook": {"on", "run"},
}

type object = map[string]any

// Schema is the JSON Schema of config.toml.
func Schema() []byte {
	s := schemaOf(reflect.TypeFor[Config](), "")
	s["$schema"] = "http://json-schema.org/draft-07/schema#"
	s["title"] = "hop config.toml"
	b, _ := json.MarshalIndent(s, "", "  ")
	return append(b, '\n')
}

func schemaOf(t reflect.Type, at string) object {
	s := object{}
	text := object{"type": "string"}
	if e := schemaEnums[at]; e != nil {
		text["enum"] = e
	}
	oneOrMore := object{"anyOf": []any{text, object{"type": "array", "items": text}}}
	switch {
	case t == reflect.TypeFor[StringList]():
		s = oneOrMore
	case t == reflect.TypeFor[map[string]StringList]():
		props := object{}
		for _, a := range BuiltinActions {
			props[a.ID] = object{"description": a.Title, "anyOf": oneOrMore["anyOf"]}
		}
		s = object{"type": "object", "properties": props, "additionalProperties": oneOrMore}
	case t.Kind() == reflect.Pointer:
		return schemaOf(t.Elem(), at)
	case t.Kind() == reflect.String:
		s = text
	case t.Kind() == reflect.Bool:
		s["type"] = "boolean"
	case t.Kind() == reflect.Int:
		s["type"] = "integer"
	case t.Kind() == reflect.Slice:
		item := schemaOf(t.Elem(), at)
		delete(item, "description")
		s["type"], s["items"] = "array", item
	case t.Kind() == reflect.Struct:
		props := object{}
		for i := range t.NumField() {
			name := t.Field(i).Tag.Get("toml")
			if name == "" || name == "-" {
				continue
			}
			sub := name
			if at != "" {
				sub = at + "." + name
			}
			props[name] = schemaOf(t.Field(i).Type, sub)
		}
		s["type"], s["properties"], s["additionalProperties"] = "object", props, false
		if r := schemaRequired[at]; r != nil {
			s["required"] = r
		}
	}
	if d := schemaDocs[at]; d != "" {
		s["description"] = d
	}
	return s
}
