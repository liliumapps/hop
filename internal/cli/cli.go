// Package cli dispatches hop's few commands.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-isatty"
	"github.com/muesli/termenv"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
	"github.com/liliumapps/hop/internal/rank"
	"github.com/liliumapps/hop/internal/review"
	"github.com/liliumapps/hop/internal/session"
	"github.com/liliumapps/hop/internal/shell"
	uistate "github.com/liliumapps/hop/internal/state"
	"github.com/liliumapps/hop/internal/tui"
)

var version = "dev"

// The cached index is refreshed in the background once it is this old.
const staleAfter = 6 * time.Hour

const usageText = `hop - jump between repos, browse files with rich previews, and review git changes

  hop              the list: workspaces and repos, last used first
  hop <file>       preview a file directly (Glamour Markdown, code, JSON, CSV, images…)
  hop <words>      jump to the best matching place (opens the list when nothing matches)
  hop . [folder]   stay here: this repo, or only the repos in this folder
  hop -f [path]    browse & preview files in a folder or file (respects .gitignore)
  hop -c [repo]    open git changes & diff review for a repo (default: current repo)
  hop --view <id>  open any built-in or custom view (log, search, docs, todos…)
  hop -r [folder]  look for new and deleted repos now, everywhere or in one folder
                   (also --refresh)
  hop -w           only the repos of this workspace (root_markers), else all
  hop -a           every place, also with start = "here" in config.toml
  hop -  /  hop +  back / forward in this shell
  hop actions      every action's id and keys, for [keys] in config.toml (--json)
  hop config check find mistakes in config.toml, commands, and .hop.toml
  hop config schema  JSON Schema of config.toml

hop stays where you start it: esc closes it there, and "All places" in ^k leaves.

Inside a repo: 1–9 Top-bar tabs · ^v Switch view · 0 Back · ^p Quick Open · ^f Search · : or ^k Palette · ? Help.

Setup (once): add to ~/.zshrc    eval "$(hop init zsh)"
              or ~/.bashrc        eval "$(hop init bash)"
              or config.fish      hop init fish | source
Add --key '^G' to bind a key to hop -w. "hop init js" sets up JavaScript commands,
and "hop init herdr-app" adds hop to the Herdr desktop app.

Settings: ~/.config/hop/config.toml (^k then "Edit hop settings" creates a
documented one).
`

// Main runs hop and returns its exit code.
func Main(args []string) int {
	if err := run(args); err != nil {
		var ee exitErr
		if errors.As(err, &ee) {
			return int(ee)
		}
		fmt.Fprintln(os.Stderr, "hop:", err)
		return 1
	}
	return 0
}

type exitErr int

func (e exitErr) Error() string { return "exit " + strconv.Itoa(int(e)) }

func run(args []string) error {
	if len(args) == 0 {
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		if cfg.Start == "here" {
			return openHere(".")
		}
		return interactive("")
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(usageText)
		return nil
	case ".":
		if len(args) > 2 {
			return errors.New("usage: hop . [folder]")
		}
		if len(args) == 2 {
			return openHere(args[1])
		}
		return openHere(".")
	case "-a", "--all":
		return interactive(strings.Join(args[1:], " "))
	case "-f", "--files":
		target := "."
		if len(args) > 1 {
			target = args[1]
		}
		return openTarget(target, "files")
	case "-c", "--changes":
		target := "."
		if len(args) > 1 {
			target = args[1]
		}
		return openTarget(target, "changes")
	case "--view":
		if len(args) < 2 {
			return errors.New("--view needs a view id (e.g. log, search, docs)")
		}
		viewID := args[1]
		target := "."
		if len(args) > 2 {
			target = args[2]
		}
		return openTarget(target, viewID)
	case "-w", "--workspace":
		// The nearest folder with a root marker, else every place.
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		if root := config.FindRoot(cwd(), cfg.RootMarkers); root != "" {
			return runTUI(strings.Join(args[1:], " "), root, openOpts{})
		}
		note := "not in a workspace, so this is every place"
		if len(cfg.RootMarkers) == 0 {
			note = "root_markers is not set, so this is every place"
		}
		return runTUI(strings.Join(args[1:], " "), "", openOpts{note: note})
	case "-r", "--refresh":
		if len(args) > 2 {
			return errors.New("usage: hop --refresh [folder]")
		}
		return refresh(args[1:])
	case "-v", "--version", "version":
		fmt.Println("hop", version)
		return nil
	case "init":
		return initShell(args[1:])
	case "config":
		return settings(args[1:])
	case "actions":
		return listActions(args[1:])
	case "herdr": // only inside Herdr, so a repo with that name still matches
		if os.Getenv("HERDR_PLUGIN_ID") != "" || slices.Contains(args, "--home") {
			return inHerdr(args[1:])
		}
	case "-", "+":
		n := 1
		if len(args) > 1 {
			v, err := strconv.Atoi(args[1])
			if err != nil || v < 1 {
				return fmt.Errorf("%s takes a positive count", args[0])
			}
			n = v
		}
		if args[0] == "-" {
			n = -n
		}
		return move(n)
	// Internal: used by the shell hook and background refresh.
	case "__record":
		return record(args[1:])
	case "__index":
		return reindex()
	case "__complete":
		return complete(args[1:])
	case "--":
		args = args[1:]
	default:
		if strings.HasPrefix(args[0], "-") {
			return fmt.Errorf("unknown flag %s (see hop --help)", args[0])
		}
	}
	return jump(args)
}

// ---- state ----

type state struct {
	cfg   config.Config
	ix    *place.Index
	usage place.Usage
	cwd   string
}

func indexPath() string { return filepath.Join(config.DataDir(), "index.json") }
func usagePath() string { return filepath.Join(config.DataDir(), "usage.json") }
func pinsPath() string  { return filepath.Join(config.DataDir(), "pins.json") }
func statePath() string { return filepath.Join(config.StateDir(), "state.json") }

func load() (*state, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	ix, _ := place.LoadIndex(indexPath()) // unreadable cache: start empty and rescan
	usage, _ := place.LoadUsage(usagePath())
	s := &state{cfg: cfg, ix: ix, usage: usage, cwd: cwd()}
	if ix.Config != cfg.ScanKey() {
		ix.Scanned = 0 // the settings changed: scan again
	}
	s.arrange()
	return s, nil
}

// arrange puts the repos in workspaces as the settings say.
func (s *state) arrange() {
	s.ix.SetLayout(s.cfg.Layout(s.ix.LearnedRoots))
	s.ix.Arrange()
}

func cwd() string {
	d, err := os.Getwd()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(d); err == nil {
		return r
	}
	return d
}

func (s *state) workers() int {
	if s.cfg.Workers > 0 {
		return s.cfg.Workers
	}
	return max(2, runtime.NumCPU())
}

func (s *state) current() (place.Place, bool) {
	p, _, ok := discover.Locate(s.cwd, s.ix)
	return p, ok
}

func (s *state) stale() bool {
	return time.Since(time.Unix(s.ix.Scanned, 0)) > staleAfter
}

// rescan scans every root, keeps learned places that still exist, and saves.
func (s *state) rescan() (*place.Index, error) {
	scanned := discover.Scan(s.cfg.ScanRoots(s.ix.LearnedRoots), s.cfg.IgnoreSet())
	return s.replace(scanned, func(p place.Place) bool { return p.Learned && exists(p) }, time.Now().Unix())
}

// replace makes found the index, with the places from the old one that keep
// picks.
func (s *state) replace(found []place.Place, keep func(place.Place) bool, scanned int64) (*place.Index, error) {
	have := make(map[string]bool, len(found))
	for _, p := range found {
		have[p.Path] = true
	}
	for _, p := range s.ix.Places {
		if p.Kind != place.Group && !have[p.Path] && keep(p) {
			found = append(found, p)
		}
	}
	var roots []string
	for _, r := range s.ix.LearnedRoots {
		if isDir(r) {
			roots = append(roots, r)
		}
	}
	s.ix = place.NewIndex(found, scanned, roots)
	s.ix.Config = s.cfg.ScanKey()
	s.arrange()
	return s.ix, s.ix.Save(indexPath())
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func exists(p place.Place) bool {
	return isDir(p.Path) && (p.Kind != place.Repo || discover.IsRepo(p.Path))
}

// refresh is "hop --refresh [folder]": it looks for repos everywhere, or in one
// folder, and says what changed.
func refresh(args []string) error {
	s, err := load()
	if err != nil {
		return err
	}
	before := repoSet(s.ix, "")
	where, under := "", ""
	if len(args) == 0 || s.ix.Scanned == 0 {
		if _, err := s.rescan(); err != nil {
			return err
		}
	}
	if len(args) > 0 {
		abs, err := filepath.Abs(config.ExpandHome(args[0]))
		if err != nil {
			return err
		}
		dir := config.Real(abs) // it may be gone, which is worth finding out
		if err := s.rescanIn(dir); err != nil {
			return err
		}
		where, under = " in "+args[0], dir
		for r := range before {
			if !place.Within(r, dir) {
				delete(before, r)
			}
		}
	}
	after := repoSet(s.ix, under)
	added, removed := 0, 0
	for r := range after {
		if !before[r] {
			added++
		}
	}
	for r := range before {
		if !after[r] {
			removed++
		}
	}
	fmt.Printf("%d added, %d removed, %d repos%s\n", added, removed, len(after), where)
	return nil
}

// repoSet is the repos at or below dir, or all of them for "".
func repoSet(ix *place.Index, dir string) map[string]bool {
	set := map[string]bool{}
	for _, p := range ix.Places {
		if p.Kind == place.Repo && (dir == "" || place.Within(p.Path, dir)) {
			set[p.Path] = true
		}
	}
	return set
}

// rescanIn looks for repos in dir only. A folder outside the scanned ones is
// remembered and scanned from now on.
func (s *state) rescanIn(dir string) error {
	if home, err := resolvePath("~"); err == nil && place.Within(home, dir) {
		return errors.New("that folder is too big to look through; name one inside it, or use hop --refresh alone")
	}
	if root := findGitRoot(dir); root != "" {
		dir = root
	}
	depth := s.cfg.ScanDepth
	if depth <= 0 {
		depth = config.DefaultDepth
	}
	found := discover.Scan([]config.Root{{Path: dir, Depth: depth}}, s.cfg.IgnoreSet())
	for i := range found {
		p, known := s.ix.Get(found[i].Path)
		found[i].Learned = !known || p.Learned // a full scan may not reach this deep
	}
	covered := slices.ContainsFunc(s.cfg.ScanRoots(s.ix.LearnedRoots), func(r config.Root) bool { return place.Within(dir, r.Path) })
	if len(found) > 0 && !covered && !discover.IsRepo(dir) {
		s.ix.LearnedRoots = append(s.ix.LearnedRoots, dir)
	}
	_, err := s.replace(found, func(p place.Place) bool {
		return !place.Within(p.Path, dir) || (p.Learned && exists(p))
	}, s.ix.Scanned)
	return err
}

// refreshInBackground starts a detached rescan.
func refreshInBackground() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := exec.Command(exe, "__index")
	if cmd.Start() == nil {
		_ = cmd.Process.Release()
	}
}

// emit hands the chosen directory to the shell function (via $HOP_OUT) or
// prints it.
func emit(dir string) error {
	if out := os.Getenv("HOP_OUT"); out != "" {
		return os.WriteFile(out, []byte(dir), 0o600)
	}
	fmt.Println(dir)
	return nil
}

// ---- commands ----

func jump(words []string) error {
	// A completed path (from Tab) is the last word: go there.
	if n := len(words); n > 1 && filepath.IsAbs(words[n-1]) {
		if fi, err := os.Stat(words[n-1]); err == nil && fi.IsDir() {
			return emit(words[n-1])
		}
	}
	if len(words) == 1 {
		// An existing file opens directly in hop's rich previewer;
		// an existing directory path jumps like cd.
		w := config.ExpandHome(words[0])
		if fi, err := os.Stat(w); err == nil {
			if !fi.IsDir() {
				return openTarget(w, "files")
			}
			if strings.ContainsRune(words[0], filepath.Separator) || words[0] == "~" || words[0] == ".." {
				abs, _ := filepath.Abs(w)
				return emit(abs)
			}
		}
	}
	s, err := load()
	if err != nil {
		return err
	}
	if s.ix.Scanned == 0 {
		if _, err := s.rescan(); err != nil {
			return err
		}
	} else if s.stale() {
		refreshInBackground()
	}
	if best, ok := s.best(words); ok {
		return emit(best.Folder())
	}
	if tty, err := os.Open("/dev/tty"); err == nil {
		tty.Close()
		return interactive(strings.Join(words, " "))
	}
	fmt.Fprintf(os.Stderr, "hop: no match for %q\n", strings.Join(words, " "))
	return exitErr(1)
}

// best ranks places for words, skipping the place the shell is already at.
func (s *state) best(words []string) (place.Place, bool) {
	opt := rank.Options{Usage: s.usage, Now: time.Now().Unix(), Cwd: s.cwd}
	if cur, ok := s.current(); ok {
		opt.Here = &cur
	}
	cands := rank.Rank(s.ix.Places, words, opt)
	for _, c := range cands {
		if c.Place.Folder() == s.cwd {
			continue
		}
		return c.Place, true
	}
	return place.Place{}, false
}

type openOpts struct {
	dir        string
	view       string
	file       string
	directFile bool
	note       string // shown until the first key
}

func interactive(query string) error { return runTUI(query, "", openOpts{}) }

// openHere opens target and stays there: its repo, the list of the repos in it,
// or else its files.
func openHere(target string) error {
	dir, err := resolvePath(target)
	if err != nil {
		return err
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", target)
	}
	if discover.IsRepo(dir) {
		return runTUI("", "", openOpts{dir: dir})
	}
	s, err := load()
	if err != nil {
		return err
	}
	if len(s.ix.ReposUnder(dir)) > 0 {
		return runTUI("", dir, openOpts{})
	}
	if root := findGitRoot(dir); root != "" {
		return runTUI("", "", openOpts{dir: root})
	}
	found, err := s.learn(dir)
	if err != nil {
		return err
	}
	if found {
		return runTUI("", dir, openOpts{})
	}
	return runTUI("", "", openOpts{dir: dir, view: "files"})
}

// learn adds the repos in dir to the index, for a folder outside the scanned
// ones, and reports whether there were any.
func (s *state) learn(dir string) (bool, error) {
	if home, err := resolvePath("~"); err == nil && place.Within(home, dir) {
		return false, nil // too much to look through while someone waits
	}
	found := discover.Scan([]config.Root{{Path: dir, Depth: 3}}, s.cfg.IgnoreSet())
	for _, p := range found {
		p.Learned = true
		s.ix.Upsert(p)
	}
	if len(found) == 0 {
		return false, nil
	}
	s.arrange()
	return true, s.ix.Save(indexPath())
}

// openTarget opens a file or directory directly in the requested view.
func openTarget(target, viewID string) error {
	abs, err := resolvePath(target)
	if err != nil {
		return err
	}
	fi, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		dir := filepath.Dir(abs)
		root := findGitRoot(dir)
		if root == "" {
			root = dir
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil {
			root = dir
			rel = filepath.Base(abs)
		}
		return runTUI("", "", openOpts{
			dir:        root,
			view:       "files",
			file:       filepath.ToSlash(rel),
			directFile: true,
		})
	}
	if viewID == "changes" || viewID == "log" {
		root := findGitRoot(abs)
		if root == "" {
			return fmt.Errorf("%s is not inside a git repository", target)
		}
		return runTUI("", "", openOpts{dir: root, view: viewID})
	}
	return runTUI("", "", openOpts{dir: abs, view: viewID})
}

func resolvePath(p string) (string, error) {
	abs, err := filepath.Abs(config.ExpandHome(p))
	if err != nil {
		return "", err
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r, nil
	}
	return abs, nil
}

func findGitRoot(dir string) string {
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if discover.IsRepo(d) {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

func runTUI(query, scope string, open openOpts) error {
	s, err := load()
	if err != nil {
		return err
	}
	env := tui.Env{
		Index:       s.ix,
		Usage:       s.usage,
		Workers:     s.workers(),
		Handoff:     s.cfg.Handoff,
		Editor:      s.cfg.Editor,
		Opener:      s.cfg.Opener,
		Diff:        s.cfg.Diff,
		DiffWide:    s.cfg.DiffWide,
		WideAt:      s.cfg.WideAt,
		AutoRescan:  s.ix.Scanned == 0 || s.stale(),
		Query:       query,
		KeepOpen:    s.cfg.KeepOpen,
		AutoFetch:   s.cfg.AutoFetchEvery(),
		Commands:    s.cfg.Commands,
		Hooks:       s.cfg.Hooks,
		Keys:        s.cfg.Keys,
		Actions:     s.cfg.Actions,
		Trust:       config.LoadTrust(trustPath()),
		Cwd:         s.cwd,
		Links:       s.cfg.Links(),
		FileIgnore:  s.cfg.FileIgnore,
		ShowIgnored: s.cfg.ShowIgnored,
		PreviewWrap: s.cfg.PreviewWrap,
		Previews:    s.cfg.Previews,
		Views:       s.cfg.Views,
		ViewSpecs:   s.cfg.ViewSpecs,
		OpenDir:     open.dir,
		OpenView:    open.view,
		OpenFile:    open.file,
		DirectFile:  open.directFile,
		Note:        open.note,
		Rescan: func() *place.Index {
			// Settings edited since hop started count too. This runs beside the
			// interface, so it works on its own copy.
			if n, err := load(); err == nil {
				ix, _ := n.rescan()
				return ix
			}
			return nil
		},
		Hide: func(path string) error { return config.AddHide(tilde(path, s.cfg.Links())) },
	}
	if cur, ok := s.current(); ok {
		env.Current = &cur
	}
	problems := s.cfg.Problems
	if !plugins.HasScripts(config.CommandsDir()) { // else the TUI checks once they load
		problems = append(problems, s.cfg.UnknownIDs(commandIDs(s.cfg.Commands), false)...)
	}
	if len(problems) > 0 {
		env.Warn = "config.toml: " + strings.Join(problems, "; ") + "  (hop config check)"
	}
	if scope != "" {
		p, ok := s.ix.Get(scope)
		if !ok {
			p = place.Place{Path: scope, Name: filepath.Base(scope), Kind: place.Group}
		}
		env.Scope = &p
	}
	if plugins.HasScripts(config.CommandsDir()) {
		nodeSetting := s.cfg.Node
		env.StartJS = func() (*plugins.Host, error) { return startScripts(nodeSetting) }
	}
	env.Pins, _ = place.LoadPins(pinsPath())
	env.PinsPath = pinsPath()
	env.SaveIndex = func(ix *place.Index) { _ = ix.Save(indexPath()) }
	if roots := s.cfg.ScanRoots(s.ix.LearnedRoots); len(roots) > 0 {
		env.CloneRoot = roots[0].Path
	}
	// Load persisted UI state (global preferences, per-project state, per-start navigation).
	startKey := scope
	if startKey == "" {
		startKey = s.cwd
		if env.Current != nil {
			startKey = env.Current.Path
		}
	}
	st, _ := uistate.Load(statePath())
	env.State = st
	if query == "" && open.dir == "" {
		env.StartKey = startKey
		env.SaveStart = true
	}

	rev, err := review.Open(filepath.Join(config.StateDir(), "review.json"))
	if err != nil {
		env.Warn = "could not read the saved review: " + err.Error()
	}
	env.Review = rev
	env.SnapDir = filepath.Join(config.StateDir(), "objects")
	env.Agent = s.cfg.Agent
	env.Herdr, env.HerdrPane = around()
	env.Compact = s.cfg.Compact

	var opts []tea.ProgramOption
	var tty *os.File
	if !isatty.IsTerminal(os.Stdout.Fd()) || !isatty.IsTerminal(os.Stdin.Fd()) {
		tty, err = os.OpenFile("/dev/tty", os.O_RDWR, 0)
		if err != nil {
			return fmt.Errorf("no terminal: %w", err)
		}
		defer tty.Close()
		opts = append(opts, tea.WithInput(tty), tea.WithOutput(tty))
		// Styles made at start keep the default renderer, so change that one.
		lipgloss.SetColorProfile(termenv.NewOutput(tty).EnvColorProfile())
	}
	tui.UseTheme(darkTheme(s.cfg.Theme, tty))
	dir, updated, err := tui.Run(env, opts...)
	if err != nil {
		return err
	}
	if updated != nil {
		_ = updated.Save(statePath())
	}
	if dir == "" {
		return nil
	}
	return emit(dir)
}

// darkTheme decides between the dark and light colours: the theme setting, or
// the terminal's own background. tty is set when stdout is not the terminal
// (the shell function captures it).
func darkTheme(setting string, tty *os.File) bool {
	switch setting {
	case "dark":
		return true
	case "light":
		return false
	}
	if tty != nil {
		return termenv.NewOutput(tty).HasDarkBackground()
	}
	return lipgloss.HasDarkBackground()
}

func move(delta int) error {
	id := os.Getenv("HOP_SESSION")
	if !session.ValidID(id) {
		return errors.New(`back/forward needs the shell setup: eval "$(hop init zsh)"`)
	}
	sess, err := session.Load(config.StateDir(), id)
	if err != nil {
		return err
	}
	exists := func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && fi.IsDir()
	}
	p, ok := sess.Move(delta, exists)
	if !ok {
		if delta < 0 {
			fmt.Fprintln(os.Stderr, "hop: nothing further back")
		} else {
			fmt.Fprintln(os.Stderr, "hop: nothing further forward")
		}
		return exitErr(1)
	}
	if err := sess.Save(); err != nil {
		return err
	}
	return emit(p)
}

// record is the shell hook: it maps the directory to a place, learns new repos
// and their surrounding folder, and pushes the place on the shell's history.
func record(args []string) error {
	id := ""
	var paths []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--session":
			if i+1 < len(args) {
				id = args[i+1]
				i++
			}
		case "--":
			paths = append(paths, args[i+1:]...)
			i = len(args)
		default:
			paths = append(paths, args[i])
		}
	}
	if len(paths) != 1 {
		return errors.New("usage: hop __record [--session id] <dir>")
	}
	dir := paths[0]
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	ix, _ := place.LoadIndex(indexPath())
	p, added, ok := discover.Locate(dir, ix)
	if !ok {
		return nil
	}
	if len(added) > 0 {
		for _, a := range added {
			ix.Upsert(a)
		}
		learnedNew := false
		levels := config.DefaultLearnLevels
		cfg, cfgErr := config.Load()
		if cfgErr == nil {
			levels = cfg.LearnLevels
		}
		if lr := config.LearnedRoot(added[0].Path, levels); lr != "" && !containsRoot(ix.LearnedRoots, lr) {
			ix.LearnedRoots = append(ix.LearnedRoots, lr)
			learnedNew = true
		}
		if cfgErr == nil {
			ix.SetLayout(cfg.Layout(ix.LearnedRoots))
			ix.Arrange()
		}
		if err := ix.Save(indexPath()); err != nil {
			return err
		}
		if learnedNew {
			refreshInBackground() // find the new repo's siblings
		}
	}
	visit := true
	if session.ValidID(id) {
		if sess, err := session.Load(config.StateDir(), id); err == nil {
			if len(sess.Stack) == 0 {
				session.Prune(config.StateDir())
			}
			if visit = sess.Push(p.Folder()); visit {
				if err := sess.Save(); err != nil {
					return err
				}
			}
		}
	}
	if !visit {
		return nil
	}
	usage, _ := place.LoadUsage(usagePath())
	usage.Bump(p.Folder(), time.Now().Unix())
	return usage.Save(usagePath())
}

// containsRoot reports whether dir is already covered by one of roots.
func containsRoot(roots []string, dir string) bool {
	for _, r := range roots {
		if place.Within(dir, r) {
			return true
		}
	}
	return false
}

// complete prints ranked places for shell Tab completion: "path\tlabel" per
// line (paths only with --bash). Words are what was typed after hop.
func complete(args []string) error {
	bash := false
	var words []string
	for i, a := range args {
		if a == "--bash" {
			bash = true
			continue
		}
		if a == "--" {
			words = append(words, args[i+1:]...)
			break
		}
		words = append(words, a)
	}
	var clean []string
	for _, w := range words {
		if w = strings.TrimSpace(w); w != "" && !strings.HasPrefix(w, "-") {
			clean = append(clean, w)
		}
	}
	s, err := load()
	if err != nil {
		return err
	}
	opt := rank.Options{Usage: s.usage, Now: time.Now().Unix(), Cwd: s.cwd, Fuzzy: true}
	if cur, ok := s.current(); ok {
		opt.Here = &cur
	}
	cands := rank.Rank(s.ix.Places, clean, opt)
	links := s.cfg.Links()
	n := 0
	for _, c := range cands {
		if c.Place.Folder() == s.cwd {
			continue
		}
		if n == 20 {
			break
		}
		n++
		if bash {
			fmt.Println(c.Place.Folder())
			continue
		}
		where := tilde(filepath.Dir(c.Place.Folder()), links)
		fmt.Printf("%s\t%-28s %s\n", c.Place.Folder(), c.Place.Name, where)
	}
	return nil
}

// tilde writes path as the user would: through a symlinked root, and with ~.
func tilde(path string, links map[string]string) string {
	for resolved, link := range links {
		if place.Within(path, resolved) {
			path = link + strings.TrimPrefix(path, resolved)
			break
		}
	}
	if home, _ := os.UserHomeDir(); home != "" && place.Within(path, home) {
		path = "~" + strings.TrimPrefix(path, home)
	}
	return path
}

func reindex() error {
	s, err := load()
	if err != nil {
		return err
	}
	_, err = s.rescan()
	return err
}

func initShell(args []string) error {
	if len(args) > 0 && args[0] == "herdr-app" {
		return initHerdrApp()
	}
	if len(args) > 0 && args[0] == "js" {
		wrote, err := plugins.WriteTypes(config.CommandsDir())
		for _, p := range wrote {
			fmt.Println("wrote", p)
		}
		if err == nil && len(wrote) == 0 {
			fmt.Println("up to date:", config.CommandsDir())
		}
		if err == nil {
			fmt.Println("Add .mjs files there (see _example.mjs), then use \"Reload commands\" in hop's ^k.")
		}
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("usage: hop init <%s> [--cmd name] [--key seq]", strings.Join(shell.Shells, "|"))
	}
	name, cmd, key := args[0], "hop", ""
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--cmd":
			if i+1 < len(args) {
				cmd = args[i+1]
				i++
			}
		case "--key":
			if i+1 < len(args) {
				key = args[i+1]
				i++
			}
		default:
			return fmt.Errorf("init: unknown flag %q", args[i])
		}
	}
	for _, r := range cmd {
		if !(r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return fmt.Errorf("invalid --cmd %q", cmd)
		}
	}
	script, err := shell.Script(name, cmd, key)
	if err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, script)
	return err
}
