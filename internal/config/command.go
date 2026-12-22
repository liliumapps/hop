package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// Command is a custom palette command. config.toml, a project's .hop.toml,
// and JavaScript files all describe commands with these fields.
type Command struct {
	ID       string     `toml:"id" json:"id"`             // for [keys] and [actions]; default from the name
	Name     string     `toml:"name" json:"name"`         // shown in the palette; {repo} {branch} ... filled in
	Category string     `toml:"category" json:"category"` // default "Custom"
	Run      string     `toml:"run" json:"-"`             // run with sh -c (JavaScript has its own run)
	Key      string     `toml:"key" json:"key"`
	On       StringList `toml:"on" json:"on"`         // screens; empty: all
	Target   string     `toml:"target" json:"target"` // what it runs on, see Targets
	When     *When      `toml:"when" json:"when"`
	Output   string     `toml:"output" json:"output"`   // see Outputs
	Confirm  string     `toml:"confirm" json:"confirm"` // a question asked first
	Suggest  bool       `toml:"suggest" json:"suggest"` // listed first in the palette
}

// When limits a command or hook to repos that match all of its conditions.
type When struct {
	Repos  StringList `toml:"repos" json:"repos"`   // name or path globs
	Files  StringList `toml:"files" json:"files"`   // globs; one existing match is enough
	Branch StringList `toml:"branch" json:"branch"` // globs
	Dirty  *bool      `toml:"dirty" json:"dirty"`   // has local changes
}

// Hook runs a shell command in the background when something happens.
type Hook struct {
	On   string `toml:"on"` // see Events
	Run  string `toml:"run"`
	When *When  `toml:"when"`
}

// Actions changes how the palette lists actions, by ID or pattern.
type Actions struct {
	Hide    []string `toml:"hide"`    // left out of the palette; keys still work
	Suggest []string `toml:"suggest"` // listed first
}

var (
	// Screens are the places a command can be offered.
	Screens = []string{"list", "changes", "log", "files", "search"}
	// Targets: repo needs a repo and runs in it; folder runs once in the
	// opened or selected folder; each runs in every repo of that folder; any
	// always applies.
	Targets = []string{"repo", "folder", "each", "any"}
	// Outputs: status shows the last line; terminal hands over the terminal.
	Outputs = []string{"status", "terminal", "silent"}
	// Events are what hooks and hop.on can wait for.
	Events = []string{"repo.opened", "repo.fetched", "repo.removed", "command.done"}
)

// StringList is a list that can be written as one string.
type StringList []string

func (l *StringList) set(v any) error {
	switch v := v.(type) {
	case string:
		*l = StringList{v}
	case []any:
		out := StringList{}
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return errors.New("want text or a list of text")
			}
			out = append(out, s)
		}
		*l = out
	case nil:
		*l = nil
	default:
		return errors.New("want text or a list of text")
	}
	return nil
}

// UnmarshalTOML accepts a string or a list.
func (l *StringList) UnmarshalTOML(v any) error { return l.set(v) }

// UnmarshalJSON accepts a string or a list.
func (l *StringList) UnmarshalJSON(b []byte) error {
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	return l.set(v)
}

var idForm = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(\.[a-z0-9][a-z0-9_-]*)*$`)

// Slug turns a command name into the last part of an ID.
func Slug(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	return strings.TrimSuffix(b.String(), "-")
}

// Fill sets the defaults. prefix starts the ID of a command without one.
func (c *Command) Fill(prefix string) {
	if c.ID == "" {
		c.ID = prefix + "." + Slug(c.Name)
	}
	if c.Category == "" {
		c.Category = "Custom"
	}
	if c.Target == "" {
		c.Target = "repo"
	}
	if c.Output == "" {
		c.Output = "status"
	}
}

// Check reports what is wrong with a filled command, except a missing run.
func (c Command) Check() error {
	if strings.TrimSpace(c.Name) == "" {
		return errors.New("needs a name")
	}
	for _, s := range []string{c.ID, c.Name, c.Category, c.Confirm, c.Key} {
		if strings.ContainsFunc(s, unicode.IsControl) {
			return errors.New("has a control character in its text")
		}
	}
	if !idForm.MatchString(c.ID) {
		return fmt.Errorf("id = %q (use lowercase letters, digits, - and _ in parts joined by dots)", c.ID)
	}
	if g := group(c.ID); builtinGroups[g] {
		return fmt.Errorf("id = %q (%s. is for hop's own actions)", c.ID, g)
	}
	if err := oneOf("target", c.Target, Targets); err != nil {
		return err
	}
	if err := oneOf("output", c.Output, Outputs); err != nil {
		return err
	}
	for _, s := range c.On {
		if err := oneOf("on", s, Screens); err != nil {
			return err
		}
	}
	if (c.Target == "folder" || c.Target == "each") && len(c.On) > 0 && !slices.Contains(c.On, "list") {
		return fmt.Errorf("target = %q works only on the list screen", c.Target)
	}
	if c.Target == "each" && c.Output == "terminal" {
		return errors.New(`target = "each" runs in the background, so output cannot be "terminal"`)
	}
	if c.Key != "" {
		return CheckKey(c.Key)
	}
	return nil
}

func oneOf(field, v string, allowed []string) error {
	if slices.Contains(allowed, v) {
		return nil
	}
	return fmt.Errorf("%s = %q (use %s)", field, v, strings.Join(allowed, ", "))
}

// checkCommands keeps the valid commands and describes the rest.
func checkCommands(in []Command, prefix string) (out []Command, problems []string) {
	seen := map[string]bool{}
	for i, c := range in {
		label := fmt.Sprintf("command #%d", i+1)
		if c.Name != "" {
			label = "command " + quote(c.Name)
		}
		c.Fill(prefix)
		err := c.Check()
		switch {
		case err != nil:
		case strings.TrimSpace(c.Run) == "":
			err = errors.New("needs run")
		case seen[c.ID]:
			err = fmt.Errorf("another command has the id %q", c.ID)
		}
		if err != nil {
			problems = append(problems, label+": "+err.Error())
			continue
		}
		seen[c.ID] = true
		out = append(out, c)
	}
	return out, problems
}

func checkHooks(in []Hook) (out []Hook, problems []string) {
	for i, h := range in {
		err := oneOf("on", h.On, Events)
		if err == nil && strings.TrimSpace(h.Run) == "" {
			err = errors.New("needs run")
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("hook #%d: %v", i+1, err))
			continue
		}
		out = append(out, h)
	}
	return out, problems
}

// ---- keys ----

// FixedKeys move around, open, and back out; actions cannot take them.
var FixedKeys = map[string]bool{
	"enter": true, "esc": true, "tab": true, "shift+tab": true, "→": true, "←": true,
	"up": true, "down": true, "left": true, "right": true, "pgup": true, "pgdown": true,
	"home": true, "end": true, "/": true, ":": true, "^c": true, "^k": true, "backspace": true,
	// top-bar tabs
	"0": true, "1": true, "2": true, "3": true, "4": true, "5": true, "6": true, "7": true, "8": true, "9": true,
	// moving and selecting in the repo screens
	"j": true, "k": true, "h": true, "l": true, "J": true, "K": true, "G": true, "^d": true, "^u": true, "q": true, "V": true,
	// the same keys as the terminal sends them: ^i is tab, ^m is enter
	"^i": true, "^m": true,
}

// NormKey accepts the ways people write keys: "ctrl+x", "^x", "Ctrl-X".
func NormKey(k string) string {
	k = strings.TrimSpace(k)
	lower := strings.ToLower(k)
	switch {
	case strings.HasPrefix(lower, "ctrl+"), strings.HasPrefix(lower, "ctrl-"):
		return "^" + lower[5:]
	case strings.HasPrefix(k, "^") && len(k) > 1:
		return "^" + lower[1:]
	case strings.HasPrefix(lower, "alt+"), strings.HasPrefix(lower, "alt-"):
		return "alt+" + k[4:]
	case lower == "space", IsFKey(lower):
		return lower
	}
	return k
}

// IsFKey reports whether k is f1 to f12.
func IsFKey(k string) bool {
	n, err := strconv.Atoi(strings.TrimPrefix(k, "f"))
	return strings.HasPrefix(k, "f") && err == nil && n >= 1 && n <= 12
}

// CheckKey reports why an action cannot use key k.
func CheckKey(k string) error {
	n := NormKey(k)
	if FixedKeys[n] {
		return fmt.Errorf("key %q cannot be changed: hop uses it to move around", k)
	}
	rest := n
	if r, ok := strings.CutPrefix(n, "alt+"); ok {
		rest = r
		if len(rest) > 1 && FixedKeys[rest] { // alt+left
			return nil
		}
	} else if r, ok := strings.CutPrefix(n, "^"); ok && r != "" {
		rest = r
	}
	if len([]rune(rest)) == 1 && rest != " " || n == "space" || IsFKey(n) {
		return nil
	}
	return fmt.Errorf(`key %q is not a key (try "x", "^x", "alt+x", "space", or "f5")`, k)
}

func (c Config) checkKeys() []string {
	var out []string
	for _, id := range sortedKeys(c.Keys) {
		var keep StringList
		for _, k := range c.Keys[id] {
			if k == "" {
				continue // no key
			}
			if err := CheckKey(k); err != nil {
				out = append(out, "keys."+id+": "+err.Error())
				continue
			}
			keep = append(keep, NormKey(k))
		}
		if len(keep) == 0 && len(c.Keys[id]) > 0 && c.Keys[id][0] != "" {
			delete(c.Keys, id) // nothing usable: keep the default
			continue
		}
		c.Keys[id] = keep
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func quote(s string) string { return strconv.Quote(s) }
