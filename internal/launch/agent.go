package launch

import (
	"errors"
	"strings"
)

type agentPreset struct {
	label     string
	start, on []string // new session; continue the last one here (nil: not offered)
}

var agents = map[string]agentPreset{
	"claude": {"Claude Code", []string{"claude", "{prompt}"}, []string{"claude", "--continue", "{prompt}"}},
	"codex":  {"Codex", []string{"codex", "{prompt}"}, nil},
	"gemini": {"Gemini CLI", []string{"gemini", "--prompt-interactive", "{prompt}"}, nil},
}

var agentOrder = []string{"claude", "codex", "gemini"}

// AgentChoice is one way to hand a prompt to a coding agent.
type AgentChoice struct {
	Name string // "Claude Code: continue the last session"
	args []string
}

// Command fills the prompt in. It stays one argument, never seen by a shell.
func (a AgentChoice) Command(prompt, dir string) Command {
	out := make([]string, len(a.args))
	for i, s := range a.args {
		out[i] = strings.NewReplacer("{prompt}", prompt, "{dir}", dir).Replace(s)
	}
	return Command{Args: out, Terminal: true}
}

// Agents lists the ways to send a prompt. setting is a preset, a command with
// {prompt} (appended when missing), or "" for every installed preset.
func Agents(setting string) ([]AgentChoice, error) {
	setting = strings.TrimSpace(setting)
	names := agentOrder
	if setting != "" {
		if _, ok := agents[setting]; !ok {
			args := strings.Fields(setting)
			if !strings.Contains(setting, "{prompt}") {
				args = append(args, "{prompt}")
			}
			return []AgentChoice{{Name: args[0], args: args}}, nil
		}
		names = []string{setting}
	}
	var out []AgentChoice
	for _, n := range names {
		p := agents[n]
		if _, err := lookPath(p.start[0]); err != nil {
			continue
		}
		if p.on != nil {
			out = append(out, AgentChoice{p.label + ": continue the last session here", p.on})
		}
		out = append(out, AgentChoice{p.label + ": new session", p.start})
	}
	if len(out) == 0 {
		return nil, errors.New("no agent found: install claude, codex, or gemini, or set agent in config.toml")
	}
	return out, nil
}
