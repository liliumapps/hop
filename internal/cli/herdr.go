package cli

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"

	"github.com/liliumapps/hop/internal/herdr"
)

// herdrApp is set when hop was opened by its mod in the Herdr desktop app.
var herdrApp struct {
	home, from string
}

// around is the Herdr that hop runs in, and the pane or terminal it was
// opened over.
func around() (h herdr.Session, opened string) {
	if herdrApp.home != "" {
		return herdr.NewApp(herdrApp.home), herdrApp.from
	}
	return herdr.Around(), herdr.PluginContext().PaneID
}

// inHerdr runs what Herdr's keys start. In terminal Herdr
// (herdr/herdr-plugin.toml), "open" opens a popup that runs the command
// itself. In the desktop app (internal/herdr/mod.js), "start" starts it in a
// terminal and prints its address, and --home and --from say where it is.
//
//	hop herdr go       pick a place and open its workspace
//	hop herdr here     open the repo or folder of the focused pane
//	hop herdr review   review the changes in its repo
//
// --place tab opens a tab instead of a popup.
func inHerdr(args []string) error {
	usage := errors.New("usage: hop herdr [open|start] go|here|review")
	how := ""
	if len(args) > 0 && (args[0] == "open" || args[0] == "start") {
		how, args = args[0], args[1:]
	}
	if len(args) == 0 || !slices.Contains([]string{"go", "here", "review"}, args[0]) {
		return usage
	}
	what := args[0]
	fs := flag.NewFlagSet("herdr", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&herdrApp.home, "home", "", "")
	fs.StringVar(&herdrApp.from, "from", "", "")
	place := fs.String("place", "dialog", "")
	if err := fs.Parse(args[1:]); err != nil {
		return usage
	}
	switch how {
	case "open":
		c, ok := herdr.Current()
		if !ok {
			return errors.New("not inside Herdr")
		}
		return c.OpenPane(what, *place)
	case "start":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		app := herdr.NewApp(herdrApp.home)
		address, err := app.Start(*place, app.Dir(herdrApp.from), exe, "herdr", what, "--home", herdrApp.home, "--from", herdrApp.from)
		if err == nil {
			fmt.Println(address)
		}
		return err
	}
	err := herdrCommand(what)
	if err != nil {
		// The popup closes with its command: wait until this was read.
		fmt.Printf("\n  %s\n\n  Press enter to close.", err)
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	return err
}

func herdrCommand(what string) error {
	h, _ := around()
	if h == nil {
		return errors.New("not inside Herdr")
	}
	// Terminal Herdr starts plugin commands in the plugin's folder; hop looks
	// around the focused pane's. The app starts them there.
	dir := herdr.PluginContext().Dir()
	if herdrApp.home != "" {
		dir = cwd()
	}
	if dir != "" {
		if err := os.Chdir(dir); err != nil {
			return err
		}
	}
	open := func() error { return interactive("") }
	repo := ""
	if what != "go" {
		if dir == "" {
			return errors.New("the focused pane has no folder on this computer")
		}
		dir = cwd()
		repo = findGitRoot(dir)
		open = func() error { return openHere(dir) }
	}
	if what == "review" {
		if repo == "" {
			return errors.New("the focused pane is not in a git repository")
		}
		open = func() error { return openTarget(repo, "changes") }
	}
	to, err := chosen(open)
	if err != nil || to == "" {
		return err
	}
	if what != "go" && (to == dir || to == repo) {
		return nil // already there
	}
	_ = record([]string{"--", to})
	return h.Go(to)
}

// chosen runs f and returns the folder it hands to the shell, "" for none.
func chosen(f func() error) (string, error) {
	tmp, err := os.MkdirTemp("", "hop-herdr-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	out := filepath.Join(tmp, "dir")
	if err := os.Setenv("HOP_OUT", out); err != nil {
		return "", err
	}
	if err := f(); err != nil {
		return "", err
	}
	b, err := os.ReadFile(out)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	return string(b), err
}

// initHerdrApp adds hop to the Herdr desktop app.
func initHerdrApp() error {
	home, err := herdr.AppHome()
	if err != nil {
		return err
	}
	if fi, err := os.Stat(home); err != nil || !fi.IsDir() {
		return fmt.Errorf("the Herdr app has no folder at %s: open the app once first", home)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	wrote, err := herdr.WriteMods(home, exe)
	for _, p := range wrote {
		fmt.Println("wrote", p)
	}
	if err != nil {
		return err
	}
	fmt.Printf(`
Add keys to "global" in %s (the app reloads it by itself):

    "cmd-shift-o": "mod.open:hop-go",
    "cmd-shift-e": "mod.open:hop-here",
    "cmd-alt-e": "mod.open:hop-here-tab",
    "cmd-shift-r": "mod.open:hop-review",
    "cmd-alt-r": "mod.open:hop-review-tab"

They are in the app's command palette too: search for hop.
`, filepath.Join(home, "keys.json"))
	return nil
}
