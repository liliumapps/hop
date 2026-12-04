// Package shell prints the shell integration: a function that runs hop and
// changes directory to the place it chose, plus a hook that records visits.
package shell

import (
	"fmt"
	"strings"
)

// Shells lists the supported shells.
var Shells = []string{"zsh", "bash", "fish"}

// Script returns the integration for shell, defining the function cmd. key, if
// set, is a key sequence (e.g. ^G) that opens hop scoped to the nearest
// workspace root (hop -w), or the global list outside one.
func Script(shell, cmd, key string) (string, error) {
	var tpl string
	switch shell {
	case "zsh":
		tpl = zsh
		if key != "" {
			tpl += zshKey
		}
	case "bash":
		tpl = bash
		if key != "" {
			tpl += bashKey
		}
	case "fish":
		tpl = fish
		if key != "" {
			tpl += fishKey
		}
	default:
		return "", fmt.Errorf("unsupported shell %q (supported: %s)", shell, strings.Join(Shells, ", "))
	}
	r := strings.NewReplacer("__CMD__", cmd, "__KEY__", key)
	return r.Replace(tpl), nil
}

const zsh = `# hop shell integration (zsh). Add to ~/.zshrc: eval "$(hop init zsh)"
__hop_record() { command hop __record --session "$$" -- "$PWD" 2>/dev/null }
autoload -Uz add-zsh-hook
add-zsh-hook chpwd __hop_record
__hop_record

__CMD__() {
  emulate -L zsh
  local __hop_tmp __hop_dir __hop_rc
  __hop_tmp="$(command mktemp "${TMPDIR:-/tmp}/hop.XXXXXX")" || return 1
  HOP_OUT="$__hop_tmp" HOP_SESSION="$$" command hop "$@"
  __hop_rc=$?
  __hop_dir="$(<"$__hop_tmp")"
  command rm -f -- "$__hop_tmp"
  if [[ -n "$__hop_dir" && "$__hop_dir" != "$PWD" ]]; then
    builtin cd -- "$__hop_dir" || return 1
  fi
  return $__hop_rc
}

# Tab completion: ranked places for what you typed (hop vend<Tab>).
_hop_complete() {
  local -a __hop_paths __hop_descs
  local __hop_p __hop_d
  while IFS=$'\t' read -r __hop_p __hop_d; do
    __hop_paths+=("$__hop_p")
    __hop_descs+=("$__hop_d")
  done < <(command hop __complete -- "${(@)words[2,CURRENT]}" 2>/dev/null)
  (( ${#__hop_paths} )) || return 1
  compadd -U -V hop -l -d __hop_descs -a __hop_paths
}
(( $+functions[compdef] )) && compdef _hop_complete __CMD__
`

const zshKey = `
__hop_widget() {
  __CMD__ -w </dev/tty
  zle reset-prompt
}
zle -N __hop_widget
bindkey '__KEY__' __hop_widget
`

const bash = `# hop shell integration (bash). Add to ~/.bashrc: eval "$(hop init bash)"
__hop_record() {
  if [[ "${__hop_last_pwd-}" != "$PWD" ]]; then
    __hop_last_pwd="$PWD"
    command hop __record --session "$$" -- "$PWD" 2>/dev/null
  fi
}
if [[ ";${PROMPT_COMMAND:-};" != *";__hop_record;"* ]]; then
  PROMPT_COMMAND="__hop_record${PROMPT_COMMAND:+;$PROMPT_COMMAND}"
fi

__CMD__() {
  local __hop_tmp __hop_dir __hop_rc
  __hop_tmp="$(command mktemp "${TMPDIR:-/tmp}/hop.XXXXXX")" || return 1
  HOP_OUT="$__hop_tmp" HOP_SESSION="$$" command hop "$@"
  __hop_rc=$?
  __hop_dir="$(command cat -- "$__hop_tmp")"
  command rm -f -- "$__hop_tmp"
  if [[ -n "$__hop_dir" && "$__hop_dir" != "$PWD" ]]; then
    builtin cd -- "$__hop_dir" || return 1
  fi
  return $__hop_rc
}

# Tab completion: ranked places for what you typed (hop vend<Tab>).
_hop_complete() {
  local IFS=$'\n'
  COMPREPLY=($(command hop __complete --bash -- "${COMP_WORDS[@]:1:COMP_CWORD}" 2>/dev/null))
}
complete -F _hop_complete __CMD__
`

const bashKey = `bind -x '"__KEY__": __CMD__ -w </dev/tty'
`

const fish = `# hop shell integration (fish). Add to config.fish: hop init fish | source
function __hop_record --on-variable PWD
  command hop __record --session $fish_pid -- "$PWD" 2>/dev/null
end
__hop_record

function __CMD__
  set -l __hop_tmpdir /tmp
  set -q TMPDIR; and set __hop_tmpdir $TMPDIR
  set -l __hop_tmp (command mktemp "$__hop_tmpdir/hop.XXXXXX"); or return 1
  HOP_OUT=$__hop_tmp HOP_SESSION=$fish_pid command hop $argv
  set -l __hop_rc $status
  set -l __hop_dir (command cat -- $__hop_tmp)
  command rm -f -- $__hop_tmp
  if test -n "$__hop_dir"; and test "$__hop_dir" != "$PWD"
    builtin cd -- $__hop_dir; or return 1
  end
  return $__hop_rc
end

# Tab completion: ranked places for what you typed (hop vend<Tab>).
function __hop_complete
  set -l tokens (commandline -opc) (commandline -ct)
  command hop __complete -- $tokens[2..-1] 2>/dev/null
end
complete -c __CMD__ -f -k -a '(__hop_complete)'
`

const fishKey = `bind __KEY__ '__CMD__ -w </dev/tty; commandline -f repaint'
`
