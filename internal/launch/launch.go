// Package launch turns the editor and opener settings into commands.
//
// A setting is a preset name ("code", "idea", "nvim", "finder", "yazi", ...),
// a template with {file}, {line}, and {dir} placeholders, or a plain command
// that gets the path appended. Templates are split into arguments before the
// placeholders are filled, so paths with spaces stay one argument.
package launch

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Command is a program to run and whether it needs the terminal.
type Command struct {
	Args     []string
	Terminal bool // takes over the terminal (nvim, yazi) instead of opening a window
}

type preset struct {
	file, dir string
	terminal  bool
}

var editors = map[string]preset{
	"code":     {"code -g {file}:{line}", "code {dir}", false},
	"cursor":   {"cursor -g {file}:{line}", "cursor {dir}", false},
	"windsurf": {"windsurf -g {file}:{line}", "windsurf {dir}", false},
	"zed":      {"zed {file}:{line}", "zed {dir}", false},
	"subl":     {"subl {file}:{line}", "subl {dir}", false},
	"idea":     {"idea --line {line} {file}", "idea {dir}", false},
	"goland":   {"goland --line {line} {file}", "goland {dir}", false},
	"pycharm":  {"pycharm --line {line} {file}", "pycharm {dir}", false},
	"webstorm": {"webstorm --line {line} {file}", "webstorm {dir}", false},
	"studio":   {"studio --line {line} {file}", "studio {dir}", false},
	"xed":      {"xed --line {line} {file}", "xed {dir}", false},
	"nvim":     {"nvim +{line} {file}", "nvim {dir}", true},
	"vim":      {"vim +{line} {file}", "vim {dir}", true},
	"vi":       {"vi +{line} {file}", "vi {dir}", true},
	"hx":       {"hx {file}:{line}", "hx {dir}", true},
	"helix":    {"helix {file}:{line}", "helix {dir}", true},
	"micro":    {"micro {file}:{line}", "micro {dir}", true},
	"nano":     {"nano +{line} {file}", "nano {dir}", true},
	"emacs":    {"emacs +{line} {file}", "emacs {dir}", true},
}

// detectOrder is tried when no editor is configured and $VISUAL/$EDITOR are unset.
var detectOrder = []string{"code", "cursor", "zed", "subl", "idea", "nvim", "vim", "vi"}

var openers = map[string]preset{
	"finder":   {dir: "open {dir}"},
	"explorer": {dir: "explorer {dir}"},
	"files":    {dir: "xdg-open {dir}"},
	"iterm":    {dir: "open -a iTerm {dir}"},
	"terminal": {dir: "open -a Terminal {dir}"},
	"ghostty":  {dir: "open -a Ghostty {dir}"},
	"warp":     {dir: "open -a Warp {dir}"},
	"yazi":     {dir: "yazi {dir}", terminal: true},
	"ranger":   {dir: "ranger {dir}", terminal: true},
	"lf":       {dir: "lf {dir}", terminal: true},
	"nnn":      {dir: "nnn {dir}", terminal: true},
	"broot":    {dir: "broot {dir}", terminal: true},
}

// terminalPrograms are recognised as terminal UIs in custom commands.
var terminalPrograms = map[string]bool{
	"nvim": true, "vim": true, "vi": true, "hx": true, "helix": true, "micro": true,
	"nano": true, "emacs": true, "kak": true, "yazi": true, "ranger": true, "lf": true,
	"nnn": true, "broot": true, "mc": true, "lazygit": true, "tig": true, "gitui": true,
}

var lookPath = exec.LookPath

// Editor builds the command that opens file at line; with file empty, it opens
// dir. setting "" falls back to $VISUAL, $EDITOR, then the first installed
// editor from a short list.
func Editor(setting, file string, line int, dir string) (Command, error) {
	setting = strings.TrimSpace(setting)
	if setting == "" {
		setting = firstNonEmpty(os.Getenv("VISUAL"), os.Getenv("EDITOR"))
	}
	if setting == "" {
		for _, n := range detectOrder {
			if _, err := lookPath(n); err == nil {
				setting = n
				break
			}
		}
	}
	if setting == "" {
		return Command{}, errors.New("no editor found: set editor in ~/.config/hop/config.toml")
	}
	if line < 1 {
		line = 1
	}
	vars := map[string]string{"{file}": file, "{line}": strconv.Itoa(line), "{dir}": dir}

	if p, ok := editors[setting]; ok {
		if file == "" {
			return Command{expand(p.dir, vars), p.terminal}, nil
		}
		return Command{expand(p.file, vars), p.terminal}, nil
	}
	term := terminalPrograms[program(setting)]
	if strings.Contains(setting, "{") {
		if file == "" {
			// Open the folder with a file template: drop the line parts.
			return Command{dropLine(expand(setting, map[string]string{"{file}": dir, "{dir}": dir})), term}, nil
		}
		return Command{expand(setting, vars), term}, nil
	}
	target := file
	if target == "" {
		target = dir
	}
	return Command{append(strings.Fields(setting), target), term}, nil
}

// Opener builds the command that opens a folder. setting "" opens it in the
// system file manager.
func Opener(setting, dir string) (Command, error) {
	setting = strings.TrimSpace(setting)
	if setting == "" {
		switch runtime.GOOS {
		case "darwin":
			setting = "finder"
		case "windows":
			setting = "explorer"
		default:
			setting = "files"
		}
	}
	vars := map[string]string{"{dir}": dir}
	if p, ok := openers[setting]; ok {
		return Command{expand(p.dir, vars), p.terminal}, nil
	}
	if p, ok := editors[setting]; ok {
		return Command{expand(p.dir, vars), p.terminal}, nil
	}
	term := terminalPrograms[program(setting)]
	if strings.Contains(setting, "{dir}") {
		return Command{expand(setting, vars), term}, nil
	}
	return Command{append(strings.Fields(setting), dir), term}, nil
}

func program(setting string) string {
	f := strings.Fields(setting)
	if len(f) == 0 {
		return ""
	}
	return filepath.Base(f[0])
}

func expand(tpl string, vars map[string]string) []string {
	f := strings.Fields(tpl)
	for i, a := range f {
		for k, v := range vars {
			a = strings.ReplaceAll(a, k, v)
		}
		f[i] = a
	}
	return f
}

// dropLine removes {line} placeholders from an expanded template: a bare
// "{line}" argument with its preceding flag, and ":{line}" or "+{line}" parts.
func dropLine(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "{line}" {
			if len(out) > 0 && strings.HasPrefix(out[len(out)-1], "-") {
				out = out[:len(out)-1]
			}
			continue
		}
		a = strings.NewReplacer(":{line}", "", "+{line}", "", "{line}", "").Replace(a)
		if a == "" || a == "+" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var handoffs = map[string]preset{
	"lazygit":   {dir: "lazygit -p {dir}", terminal: true},
	"gitui":     {dir: "gitui -d {dir}", terminal: true},
	"tig":       {dir: "tig", terminal: true},
	"fork":      {dir: "open -a Fork {dir}"},
	"tower":     {dir: "gittower {dir}"},
	"github":    {dir: "github {dir}"},
	"gitkraken": {dir: "open -a GitKraken --args -p {dir}"},
	"smerge":    {dir: "smerge {dir}"},
}

// handoffOrder is tried when no handoff tool is configured.
var handoffOrder = []string{"lazygit", "gitui", "tig"}

// Handoff builds the command for a full git tool on the repo dir (run with dir
// as its working directory). setting "" picks the first installed of lazygit,
// gitui, and tig.
func Handoff(setting, dir string) (Command, error) {
	setting = strings.TrimSpace(setting)
	if setting == "" {
		for _, n := range handoffOrder {
			if _, err := lookPath(n); err == nil {
				setting = n
				break
			}
		}
	}
	if setting == "" {
		return Command{}, errors.New("no git tool found: install lazygit (brew install lazygit) or set handoff in config.toml")
	}
	vars := map[string]string{"{dir}": dir}
	if p, ok := handoffs[setting]; ok {
		return Command{expand(p.dir, vars), p.terminal}, nil
	}
	term := terminalPrograms[program(setting)]
	if strings.Contains(setting, "{dir}") {
		return Command{expand(setting, vars), term}, nil
	}
	return Command{strings.Fields(setting), term}, nil
}

// OpenFile opens a file in the program the system uses for its type.
func OpenFile(path string) Command { return openFile(runtime.GOOS, path) }

func openFile(goos, path string) Command {
	switch goos {
	case "darwin":
		return Command{Args: []string{"open", path}}
	case "windows":
		return Command{Args: []string{"explorer", path}}
	}
	return Command{Args: []string{"xdg-open", path}}
}

// Reveal shows a file in the system's file manager: selected where that is
// possible, else its folder.
func Reveal(path string) Command { return reveal(runtime.GOOS, path) }

func reveal(goos, path string) Command {
	switch goos {
	case "darwin":
		return Command{Args: []string{"open", "-R", path}}
	case "windows":
		return Command{Args: []string{"explorer", "/select," + path}}
	}
	return Command{Args: []string{"xdg-open", filepath.Dir(path)}}
}
