package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/plugins"
	"github.com/liliumapps/hop/internal/tui"
)

func trustPath() string { return filepath.Join(config.StateDir(), "trust.json") }

// settings is "hop config check|schema|path".
func settings(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: hop config <check|schema|path>  (hop -- config jumps to a place called config)")
	}
	switch args[0] {
	case "path":
		fmt.Println(config.File())
		return nil
	case "schema":
		_, err := os.Stdout.Write(config.Schema())
		return err
	case "check":
		return checkSettings()
	}
	return fmt.Errorf("config: unknown command %q (use check, schema, or path)", args[0])
}

func checkSettings() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	bad := 0
	report := func(where string, problems, notes []string) {
		if len(problems) == 0 {
			fmt.Println("ok     ", where)
		}
		for _, p := range problems {
			bad++
			fmt.Printf("problem %s: %s\n", where, p)
		}
		for _, n := range notes {
			fmt.Printf("note    %s: %s\n", where, n)
		}
	}

	js, provides, jsProblems := scriptCommands(cfg)
	commands := append(append([]config.Command{}, cfg.Commands...), js...)
	problems, notes := tui.KeyProblems(cfg, commands)
	problems = append(append([]string{}, cfg.Problems...), problems...)
	problems = append(problems, cfg.UnknownIDs(commandIDs(commands), provides)...)
	report(config.File(), problems, notes)
	if plugins.HasScripts(config.CommandsDir()) {
		report(config.CommandsDir(), jsProblems, nil)
	}
	if root := projectDir(); root != "" {
		if rc := config.LoadRepoConfig(root); rc.Hash != "" || len(rc.Problems) > 0 {
			var notes []string
			if len(rc.Commands) > 0 && !config.LoadTrust(trustPath()).Has(root, rc) {
				notes = append(notes, "not trusted yet: hop asks before it runs a command from here")
			}
			report(filepath.Join(root, config.RepoFile), rc.Problems, notes)
		}
	}
	if bad > 0 {
		return exitErr(1)
	}
	return nil
}

// listActions is "hop actions [--json]".
func listActions(args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 0 && !asJSON {
		return errors.New("usage: hop actions [--json]  (hop -- actions jumps to a place called actions)")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	js, _, problems := scriptCommands(cfg)
	for _, p := range problems {
		fmt.Fprintln(os.Stderr, "hop:", p)
	}
	commands := append(append([]config.Command{}, cfg.Commands...), js...)
	if root := projectDir(); root != "" {
		commands = append(commands, config.LoadRepoConfig(root).Commands...)
	}
	list := tui.ListActions(cfg, commands)
	if asJSON {
		b, err := json.MarshalIndent(list, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}
	for _, a := range list {
		fmt.Printf("%-30s %-10s %s\n", a.ID, strings.Join(a.Keys, " "), a.Title)
	}
	return nil
}

func projectDir() string {
	if root := findGitRoot(cwd()); root != "" {
		return root
	}
	return cwd()
}

func commandIDs(cs []config.Command) []string {
	ids := make([]string, 0, len(cs))
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	return ids
}

// scriptCommands loads the JavaScript commands to see what they register.
func scriptCommands(cfg config.Config) (cmds []config.Command, provides bool, problems []string) {
	if !plugins.HasScripts(config.CommandsDir()) {
		return nil, false, nil
	}
	fail := func(err error) ([]config.Command, bool, []string) { return nil, true, []string{err.Error()} }
	h, err := startScripts(cfg.Node)
	if err != nil {
		return fail(err)
	}
	defer h.Close()
	_, errs, err := h.Ready(15 * time.Second)
	if err != nil {
		return fail(err)
	}
	for _, e := range errs {
		problems = append(problems, e.String())
	}
	for _, c := range h.Commands() {
		cmds = append(cmds, c.Command)
	}
	return cmds, h.Provides() || len(errs) > 0, problems
}

func startScripts(nodeSetting string) (*plugins.Host, error) {
	node, err := plugins.FindNode(nodeSetting)
	if err != nil {
		return nil, err
	}
	return plugins.Start(node, config.CommandsDir(), config.StateDir(), filepath.Join(config.StateDir(), "commands.log"))
}
