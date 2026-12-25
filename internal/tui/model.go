// Package tui is hop's interface: one list of recent places and projects with
// live git state, and a changes view with diffs for the selected repo.
package tui

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/config"
	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/discover"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/herdr"
	"github.com/liliumapps/hop/internal/launch"
	"github.com/liliumapps/hop/internal/place"
	"github.com/liliumapps/hop/internal/plugins"
	"github.com/liliumapps/hop/internal/review"
	"github.com/liliumapps/hop/internal/state"
	"github.com/liliumapps/hop/internal/views"
)

type viewMode uint8

const (
	modeList viewMode = iota
	modeChanges
	modeLog
	modeFiles
	modeSearch
)

// Env is what the TUI starts from.
type Env struct {
	Index      *place.Index
	Usage      place.Usage
	Current    *place.Place // place of the working directory, if any
	Workers    int          // parallel git processes
	Handoff    string       // git tool for g (launch.Handoff setting)
	Editor     string       // editor for e (launch.Editor setting)
	Opener     string       // folder opener for o (launch.Opener setting)
	Diff       string       // diff filter command, {width} filled in
	DiffWide   string       // diff filter used when the pane is at least WideAt columns
	WideAt     int
	Rescan     func() *place.Index           // rescans and saves the index
	AutoRescan bool                          // run Rescan at start (cache missing or stale)
	Query      string                        // initial filter
	Scope      *place.Place                  // start inside this folder instead of the global list
	KeepOpen   bool                          // esc never quits; only ctrl+c does
	AutoFetch  time.Duration                 // fetch repos in view whose last fetch is older; 0 = off
	Note       string                        // shown at start until the first key
	Warn       string                        // shown in the status line at start (e.g. unknown settings)
	Pins       place.Pins                    // pinned places, listed first
	PinsPath   string                        // where pins are saved
	SaveIndex  func(*place.Index)            // persists the index after a clone
	Hide       func(path string) error       // adds a place to the hidden ones in the settings
	Trash      func(dir string) error        // deletes a folder; nil uses the system trash
	CloneRoot  string                        // fallback folder for clones
	State      *state.Store                  // persisted global, project, and navigation state
	StartKey   string                        // starting folder key for Places navigation state
	SaveStart  bool                          // whether to update Starts[StartKey] on exit
	Commands   []config.Command              // custom palette commands
	Hooks      []config.Hook                 // shell commands run on events
	Keys       map[string]config.StringList  // keys by action ID
	Actions    config.Actions                // hidden and suggested actions
	Trust      *config.Trust                 // projects whose commands may run; nil keeps it in memory
	StartJS    func() (*plugins.Host, error) // starts Node for JS commands; nil when there are none
	Cwd        string                        // working directory (symlinks resolved)
	Links      map[string]string             // resolved root -> path as the user knows it, for display

	FileIgnore  []string             // extra junk patterns for Files view
	ShowIgnored bool                 // initial show-ignored toggle in Files view
	PreviewWrap bool                 // initial soft-wrap setting in preview
	Previews    []config.PreviewRule // custom [[preview]] rules
	Views       []string             // configured default top-bar view IDs
	ViewSpecs   []config.ViewSpec    // custom [[view]] definitions

	Review    *review.Store // reviewed marks and feedback; nil keeps them in memory
	SnapDir   string        // where snapshots go; "" turns them (and undo) off
	Agent     string        // agent that gets feedback (launch.Agents setting)
	Herdr     herdr.Session // the Herdr around hop; nil outside it
	HerdrPane string        // the pane hop was opened over
	Compact   bool          // no extra space around and between things

	OpenDir    string // start directly in a repo or folder view
	OpenView   string // explicit view ID to open ("changes", "files", "log", "search", custom...)
	OpenFile   string // relative path to select and preview at start
	DirectFile bool   // launched directly on a file (hop <file>)
}

type repoState struct {
	st      git.Status
	loaded  bool
	loading bool
	busy    string // running operation, e.g. "fetch"
	newUp   int    // upstream commits fetched since the repo was last opened
	jobErr  string // error from the most recent operation on this repo

	// read for the changes view only
	stats  git.Stats
	prints map[string]string // contents of files with a reviewed mark
	since  repoSince
	detail bool // the read in flight includes them
	again  bool // read once more when it is done
}

type (
	statusMsg struct {
		dir    string
		st     git.Status
		gone   bool // the repo was deleted
		detail bool
		stats  git.Stats
		prints map[string]string
	}
	diffMsg struct {
		key    string
		path   string
		res    git.DiffResult
		err    error
		multi  bool     // a commit or stash: several files
		header []string // commit or stash header lines
		row    string   // the sidebar row it belongs to
		seq    int
		auto   bool   // a background re-read
		print  string // the file's contents when it was read
	}
	indexMsg struct{ ix *place.Index }
	opMsg    struct {
		dir      string
		what     string
		err      error
		quiet    bool         // causes no events
		job      int          // status-line job to end, 0 for none
		newUp    int          // commits a fetch brought to the upstream
		result   string       // optional pre-formatted result (e.g. partial success)
		failedAt int          // byte offset in result where the failure suffix begins
		undo     *review.Undo // a discard that can be undone
		undone   *review.Undo
	}
)

type model struct {
	nextSearchWS string // see searchIn
	wsTurn       int    // see refreshWorkspaces
	env          Env
	st           *state.Store
	ix           *place.Index
	width        int
	sp           spacing // the empty space around and between things
	height       int
	flash        string
	flashSeq     int
	rev          *review.Store
	snapMu       map[string]*sync.Mutex
	asked        bool // ^r was pressed: report what the scan found
	trees        treesView
	result       string
	scanning     bool
	states       map[string]*repoState
	sem          chan struct{}

	// list
	input     textinput.Model
	items     []place.Place // selectable places in display order, at most limit()
	lrows     []listRow     // what the list draws: places, headings, gaps
	moved     bool          // the user moved the cursor or typed
	total     int           // matches before the cap
	cur       int
	loff      int // first visible list row (full screen)
	dirtyOnly bool
	quitting  bool

	pal     palette
	pins    place.Pins
	js      *plugins.Host
	jsRuns  map[int]*jsRun
	jsQueue []plugins.Call

	jsStarting bool            // Node is loading the scripts
	jsEvents   []plugins.Event // waiting for them
	jsSaid     map[string]bool // script errors already shown
	onScan     []func(places int)
	trust      *config.Trust
	events     []plugins.Event
	opened     string // the repo on screen, for repo.opened
	quiet      bool   // what is starting now causes no events
	helpOpen   bool

	jobs           []*job
	jobSeq         int
	spinning       bool
	spinFrame      int
	resultText     string
	resultFailed   bool
	resultFailedAt int
	resultSeq      int
	wsJobs         map[string]*wsJobReport

	ticks       int
	autoFetched map[string]time.Time // when hop last started a background fetch per repo
	scopes      []scope              // folders opened with →, innermost last
	baseScopes  int                  // scopes ← cannot leave (1 when started in a folder)
	home        string               // the repo or folder hop was started in, "" for the list
	previews    map[string]*previewCache
	lastClick   int
	lastClickAt time.Time

	// screen mode & dynamic top-bar views
	mode       viewMode
	viewRoot   string
	viewIsGit  bool
	repoCfg    config.RepoConfig
	allViews   []views.View
	barViews   []views.View
	activeView views.View
	topTabs    []tabHit
	branchHit  tabHit
	bp         branchPopup
	branchWant *branchWait // a branch picker waiting for branches to load

	// files, search & rich preview
	fs             filesState
	sr             searchState
	pv             previewPane
	find           finder
	changesPreview bool // show rich file preview instead of diff inside Changes
	filesDiff      bool // show live git diff peek instead of rich preview inside Files

	// AI review tray, file jump history, resizable sidebar, and Log commit filter
	navHist      []navLoc
	navIdx       int
	navigating   bool
	sideW        int  // user sidebar width override (0 = auto)
	draggingSide bool // mouse drag on │ divider
	logFiltering bool
	logFilter    textinput.Model

	// changes (active when mode == modeChanges)
	repo      string
	rows      []fileRow
	ccur      int
	coff      int
	diffKey   string
	diff      []string       // filter output, when a diff filter is configured
	dd        *diffview.Diff // parsed diff (built-in view)
	dv        *diffview.View // dd laid out for the current mode
	diffLine  int            // first changed line, for the editor
	dscroll   int            // first diff row shown
	dcur      int            // diff row under the cursor
	dsel      int            // visual selection anchor in diff (-1 = off)
	dsearch   string
	dhits     []int
	dhitSet   map[int]bool
	dx        int  // horizontal scroll
	focusDiff bool // keys scroll the diff instead of moving files
	layout    layout
	fullCtx   bool // show the whole file, not just the hunks
	hideSide  bool

	repos     []string // repos shown (more than one for "changes across repos")
	multiRoot string   // folder name of a multi-repo changes view
	gits      map[string]*repoGit
	cmp       map[string]*comparison // two refs compared in the log, per repo
	ws        map[string]*wsInfo
	selKey    string // selected sidebar row, kept across rebuilds
	dfiles    []diffview.FileDiff
	ft        fileTree // dfiles as a tree, in the log
	dheader   []string
	raw       string // plain diff of the selected file, for hunk staging
	diffRow   string // row the scroll position belongs to
	diffSeq   int    // latest diff read
	diffBusy  bool   // it is still running
	shownRow  string // row of the diff on screen
	shownText string
	shownFP   string // contents of its file when it was read
	hunkKeys  []string
	prompt    prompt
	comp      composer
	marks     map[string]string // files selected in Changes: rowKey to contents when selected
	land      landing
	blameSeq  int
	blameFor  string
	blameText string
	blames    map[string]string
}

// Run starts the TUI and returns the chosen directory ("" when cancelled)
// and the updated persisted state store to save.
func Run(env Env, opts ...tea.ProgramOption) (string, *state.Store, error) {
	m := newModel(env)
	opts = append([]tea.ProgramOption{tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus()}, opts...)
	final, err := tea.NewProgram(m, opts...).Run()
	if err != nil {
		return "", nil, err
	}
	fm := final.(*model)
	fm.js.Close()
	return fm.result, fm.CaptureState(env.StartKey, env.SaveStart), nil
}

func newModel(env Env) *model {
	if env.Workers < 1 {
		env.Workers = 4
	}
	ti := newInput()
	ti.Prompt = "› "
	ti.PromptStyle = sAccent
	ti.Placeholder = "type to filter"
	ti.SetValue(env.Query)
	ti.CursorEnd()
	ti.Focus()
	links = env.Links
	st := env.State
	if st == nil {
		st = state.New()
	}
	lf := newInput()
	lf.Prompt = "/ "
	lf.PromptStyle = sAccent
	lf.Placeholder = "filter commits"
	rev := env.Review
	if rev == nil {
		rev, _ = review.Open("")
	}
	m := &model{
		sp:          spacing{gutter: 1},
		env:         env,
		rev:         rev,
		snapMu:      map[string]*sync.Mutex{},
		st:          st,
		ix:          env.Index,
		states:      map[string]*repoState{},
		jsRuns:      map[int]*jsRun{},
		gits:        map[string]*repoGit{},
		cmp:         map[string]*comparison{},
		ws:          map[string]*wsInfo{},
		wsJobs:      map[string]*wsJobReport{},
		autoFetched: map[string]time.Time{},
		blames:      map[string]string{},
		previews:    map[string]*previewCache{},
		jsSaid:      map[string]bool{},
		trust:       env.Trust,
		sem:         make(chan struct{}, env.Workers),
		input:       ti,
		fs:          newFilesState(env.ShowIgnored),
		sr:          newSearchState(),
		pv:          newPreviewPane(env.PreviewWrap),
		logFilter:   lf,
		navIdx:      -1,
		dsel:        -1,
	}
	m.pv.cards = m.previewCards
	if m.trust == nil {
		m.trust = config.LoadTrust("")
	}
	m.pins = env.Pins
	m.home = env.OpenDir
	m.applyGlobalState()
	if env.Scope != nil {
		m.scopes = []scope{{place: *env.Scope, sel: env.Scope.Path}}
		m.baseScopes = 1 // started scoped: stay inside this folder
	}
	m.flash = env.Note
	m.rebuild()
	return m
}

func (m *model) Init() tea.Cmd {
	var startCmd tea.Cmd
	if m.env.OpenDir != "" {
		isGit := discover.IsRepo(m.env.OpenDir)
		switch {
		case m.env.OpenFile != "":
			startCmd = m.openFiles(m.env.OpenDir, isGit, m.env.OpenFile, 0, m.env.DirectFile || m.hideSide)
		case m.env.OpenView != "":
			startCmd = m.openView(m.env.OpenDir, isGit, m.env.OpenView)
		default:
			// Smart default (e.g. `hop .`): honor saved ActiveView, else Files.
			if p := m.st.Project(m.env.OpenDir); p != nil && p.ActiveView != "" {
				startCmd = m.openView(m.env.OpenDir, isGit, p.ActiveView)
			} else {
				startCmd = m.openView(m.env.OpenDir, isGit, "files")
			}
		}
	} else {
		startCmd = m.restoreStart(m.st.Start(m.env.StartKey))
	}
	cmds := []tea.Cmd{startCmd, m.badgeCmds(), m.previewCmd(), m.refreshLater(), m.startJS()}
	if m.env.Warn != "" {
		m.resultText, m.resultFailed = m.env.Warn, true
		m.resultSeq++
		seq := m.resultSeq
		cmds = append(cmds, tea.Tick(3*resultFor, func(time.Time) tea.Msg { return resultClear{seq} }))
	}
	if sc, ok := m.scope(); ok {
		cmds = append(cmds, m.requestWorkspace(sc.Path))
	}
	if m.env.AutoRescan {
		cmds = append(cmds, m.rescan())
	}
	return tea.Batch(cmds...)
}

// ---- list ----

// inChanges reports whether the changes view shows repo.
func (m *model) inChanges(repo string) bool {
	for _, r := range m.repos {
		if r == repo {
			return true
		}
	}
	return false
}

// ---- data plumbing ----

func (m *model) state(dir string) *repoState {
	rs := m.states[dir]
	if rs == nil {
		rs = &repoState{}
		m.states[dir] = rs
	}
	return rs
}

func (m *model) requestStatus(dir string, force bool) tea.Cmd {
	if dir == "" {
		return nil
	}
	rs := m.state(dir)
	detail := m.mode == modeChanges && m.inChanges(dir)
	if rs.loading {
		rs.again = rs.again || (detail && !rs.detail)
		return nil
	}
	if rs.loaded && !force {
		return nil
	}
	rs.loading, rs.detail = true, detail
	var marked map[string]bool
	if detail {
		marked = m.markedPaths(dir)
	}
	sem := m.sem
	return func() tea.Msg {
		sem <- struct{}{}
		defer func() { <-sem }()
		msg := statusMsg{dir: dir, st: git.GetStatus(context.Background(), dir), gone: discover.Gone(dir), detail: detail}
		if detail && msg.st.Err == nil {
			msg.stats = git.ReadStats(context.Background(), dir, msg.st.Files)
			msg.prints = map[string]string{}
			for _, f := range msg.st.Files {
				if marked[f.Path] {
					msg.prints[f.Path] = git.Fingerprint(dir, f.Path)
				}
			}
		}
		return msg
	}
}

// rereadStatus reads the status after hop changed the repo: a read that is
// under way may have started before the change, so another one follows it.
func (m *model) rereadStatus(dir string) tea.Cmd {
	if rs := m.state(dir); rs.loading {
		rs.again = true
		return nil
	}
	return m.requestStatus(dir, true)
}

func (m *model) rescan() tea.Cmd {
	if m.env.Rescan == nil || m.scanning {
		return nil
	}
	m.scanning = true
	rescan := m.env.Rescan
	return func() tea.Msg { return indexMsg{rescan()} }
}

func (m *model) diffFilter(width int) string {
	if m.env.DiffWide != "" && width >= max(1, m.env.WideAt) {
		return m.env.DiffWide
	}
	return m.env.Diff
}

func (m *model) op(dir, what string, fn func(ctx context.Context) error) tea.Cmd {
	return m.opCount(dir, what, func(ctx context.Context) (int, error) { return 0, fn(ctx) })
}

// opCount is op for fetches: fn also returns the new upstream commits.
func (m *model) opCount(dir, what string, fn func(ctx context.Context) (int, error)) tea.Cmd {
	rs := m.state(dir)
	rs.busy = what
	rs.jobErr = ""
	j, spin := m.startJob(progressive(what)+"  "+filepath.Base(dir), 1)
	id, quiet := j.id, m.quiet
	return tea.Batch(spin, func() tea.Msg {
		n, err := fn(context.Background())
		return opMsg{quiet: quiet, dir: dir, what: what, err: err, job: id, newUp: n}
	})
}

func (m *model) fetch(dir string) tea.Cmd {
	sem := m.sem
	return m.opCount(dir, "fetched", func(ctx context.Context) (int, error) {
		sem <- struct{}{}
		defer func() { <-sem }()
		return git.FetchNew(ctx, dir)
	})
}

// noteNew records upstream commits a fetch brought in, for the "new" badge.
func (m *model) noteNew(repo string, n int) {
	if n > 0 && repo != "" {
		m.state(repo).newUp += n
	}
}

// markSeen clears the "new" badge once the repo is opened.
func (m *model) markSeen(repo string) {
	if rs := m.states[repo]; rs != nil {
		rs.newUp = 0
	}
}

// launch runs an editor, opener, or git tool. Terminal programs take over
// the terminal until they exit; others start in the background.
func (m *model) launch(what, dir string, c launch.Command, err error) tea.Cmd {
	if err != nil {
		m.flash = err.Error()
		return nil
	}
	if len(c.Args) == 0 {
		m.flash = what + ": empty command"
		return nil
	}
	if _, lerr := exec.LookPath(c.Args[0]); lerr != nil {
		m.flash = fmt.Sprintf("%s: %s not found", what, c.Args[0])
		return nil
	}
	cmd := exec.Command(c.Args[0], c.Args[1:]...)
	cmd.Dir = dir
	if c.Terminal {
		return tea.ExecProcess(cmd, func(err error) tea.Msg { return opMsg{dir: dir, what: what, err: err} })
	}
	if err := cmd.Start(); err != nil {
		m.flash = fmt.Sprintf("%s: %v", what, err)
		return nil
	}
	go func() { _ = cmd.Wait() }() // reap the child
	m.flash = fmt.Sprintf("opened %s in %s", filepath.Base(dir), filepath.Base(c.Args[0]))
	return nil
}

func (m *model) handoff(dir string) tea.Cmd {
	c, err := launch.Handoff(m.env.Handoff, dir)
	return m.launch("git tool", dir, c, err)
}

// edit opens file (relative to dir) at line, or dir itself when file is "".
func (m *model) edit(dir, file string, line int) tea.Cmd {
	abs := ""
	if file != "" {
		abs = filepath.Join(dir, file)
	}
	c, err := launch.Editor(m.env.Editor, abs, line, dir)
	return m.launch("editor", dir, c, err)
}

func (m *model) open(dir string) tea.Cmd {
	c, err := launch.Opener(m.env.Opener, dir)
	return m.launch("opener", dir, c, err)
}

// ---- update ----

// flashFor is how long a short message covers the key hints.
var flashFor = 4 * time.Second

type flashClear struct{ seq int }

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if c, ok := msg.(flashClear); ok {
		if c.seq == m.flashSeq {
			m.flash = ""
		}
		return m, nil
	}
	before := m.flash
	mm, cmd := m.update(msg)
	cmd = tea.Batch(cmd, m.afterUpdate())
	if m.flash != "" && m.flash != before {
		m.flashSeq++
		seq := m.flashSeq
		cmd = tea.Batch(cmd, tea.Tick(flashFor, func(time.Time) tea.Msg { return flashClear{seq} }))
	}
	return mm, cmd
}

func (m *model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if cmd, ok := m.applyTreesMsg(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.handleJobMsg(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.handleRefresh(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.applyFinderMsg(msg); ok {
		return m, cmd
	}
	if cmd, ok := m.applySearchMsg(msg); ok {
		return m, cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		switch m.mode {
		case modeChanges, modeLog:
			m.relayout()
			cmds := []tea.Cmd{m.badgeCmds(), m.requestDiff()}
			if m.changesPreview && m.pv.absPath != "" {
				cmds = append(cmds, m.requestPreview(m.pv.absPath, m.pv.relPath, true))
			}
			return m, tea.Batch(cmds...)
		case modeFiles:
			m.keepFilesInView()
			var cmds []tea.Cmd
			if m.filesDiff {
				m.relayout()
				cmds = append(cmds, m.requestFilesDiff())
			} else if m.pv.absPath != "" {
				cmds = append(cmds, m.requestPreview(m.pv.absPath, m.pv.relPath, true))
			}
			return m, tea.Batch(cmds...)
		case modeSearch:
			m.keepSearchInView()
			if m.pv.absPath != "" {
				return m, m.requestPreview(m.pv.absPath, m.pv.relPath, true)
			}
			return m, nil
		}
		m.keepListInView()
		return m, tea.Batch(m.badgeCmds(), m.previewCmd())

	case filesMsg:
		return m, m.applyFilesMsg(msg)

	case previewDocMsg:
		m.applyPreviewDoc(msg)
		return m, nil

	case hookMsg:
		if msg.err != nil {
			m.flash = "hook " + msg.event + ": " + msg.err.Error()
		}
		return m, nil

	case jsReadyMsg:
		m.jsStarting = false
		if msg.err != nil {
			m.resultText, m.resultFailed = "JS commands: "+msg.err.Error(), true
			return m, nil
		}
		m.js = msg.host
		var parts []string
		for _, e := range msg.errs {
			parts = append(parts, e.String())
		}
		var ids []string
		for _, c := range m.userCommands() {
			ids = append(ids, c.ID)
		}
		if len(msg.errs) == 0 { // with every ID known, find the typos
			parts = append(parts, config.Config{Keys: m.env.Keys, Actions: m.env.Actions}.UnknownIDs(ids, m.js.Provides())...)
		}
		waiting := []tea.Cmd{listenJS(msg.host)}
		for _, e := range m.jsEvents {
			waiting = append(waiting, m.sendJSEvent(e))
		}
		m.jsEvents = nil
		if len(parts) > 0 {
			m.resultText, m.resultFailed = "commands: "+strings.Join(parts, "; "), true
		} else if m.flash == "reloading commands…" {
			m.flash = "commands reloaded"
		}
		return m, tea.Batch(waiting...)

	case jsCallMsg:
		if msg.host != m.js {
			return m, nil // from a Node that was reloaded
		}
		return m, tea.Batch(m.handleJSCall(msg.call), listenJS(msg.host))

	case jsDoneMsg:
		return m, m.finishJS(msg)

	case jsTermMsg:
		if m.js != nil {
			m.js.Reply(msg.cid, map[string]int{"code": msg.code})
		}
		return m, nil

	case customMsg:
		return m, m.finishCustom(msg)

	case cloneMsg:
		return m.finishClone(msg)

	case trashedMsg:
		return m, m.finishTrash(msg)

	case worktreeAddedMsg:
		return m, m.finishWorktreeAdd(msg)

	case editedMsg:
		return m, m.finishEdited(msg)

	case previewMsg:
		pv := msg.pv
		m.previews[msg.path] = &pv
		if p, ok := m.ix.Get(msg.path); ok {
			return m, tea.Batch(m.maybeAutoFetch(place.RepoOf(p), pv.fetched), m.previewStats(p))
		}
		return m, nil

	case previewStatsMsg:
		if pv := m.previews[msg.path]; pv != nil && pv.statsFor == msg.print {
			pv.stats = msg.stats
		}
		return m, nil

	case tea.MouseMsg:
		msg = m.inFrame(msg)
		// Modals and prompts capture mouse input so clicks/scroll never leak underneath.
		if m.prompt.active || m.comp.active {
			return m, nil
		}
		if m.helpOpen {
			if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
				m.helpOpen = false
			}
			return m, nil
		}
		if m.bp.open {
			return m.branchPopupMouse(msg)
		}
		if m.pal.open {
			return m.paletteMouse(msg)
		}
		if m.find.mode != finderNone {
			return m.finderMouse(msg)
		}
		if m.trees.open {
			return m.treesMouse(m.inBody(msg, false))
		}
		if m.mode != modeList && msg.Y == 0 && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			if cmd, ok := m.handleTopBarClick(msg.X); ok {
				return m, cmd
			}
		}
		if m.mode != modeList && m.height > 0 && msg.Y == m.height-1 && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
			if m.branchHit.id != "" && msg.X >= m.branchHit.x0 && msg.X < m.branchHit.x1 {
				return m, m.openBranchPopup()
			}
		}
		if m.mode != modeList {
			if cmd, handled := m.handleDividerDrag(msg); handled {
				return m, cmd
			}
		}
		msg = m.inBody(msg, m.mode != modeList)
		switch m.mode {
		case modeFiles:
			return m.filesMouse(msg)
		case modeSearch:
			return m.searchMouse(msg)
		case modeChanges, modeLog:
			return m.mouse(msg)
		default:
			return m.listMouse(msg)
		}

	case statusMsg:
		rs := m.state(msg.dir)
		rs.st, rs.loaded, rs.loading = msg.st, true, false
		if msg.detail {
			// Marks made while this was being read are newer than it.
			for p, fp := range rs.prints {
				if msg.prints[p] == "" && m.rev.FileDone(msg.dir, p, fp) && msg.prints != nil {
					msg.prints[p] = fp
				}
			}
			rs.stats, rs.prints = msg.stats, msg.prints
		}
		var again tea.Cmd
		if rs.again {
			rs.again = false
			again = m.requestStatus(msg.dir, true)
		}
		if msg.st.Behind == 0 {
			rs.newUp = 0
		}
		if msg.gone {
			m.dropRepo(msg.dir)
		}
		if m.mode == modeList {
			m.regroup()
			return m, tea.Batch(again, m.previewCmd()) // the selection may have moved
		}
		if (m.mode == modeChanges || m.mode == modeLog) && m.inChanges(msg.dir) {
			m.buildRows()
			m.syncDone()
			return m, tea.Batch(again, m.reloadDiff(), m.requestSince(msg.dir))
		}
		if m.mode == modeFiles && m.fs.root == msg.dir {
			if m.fs.kind == fvRecent || m.fs.view.Sort == "recent" {
				m.rebuildFilesSidebar()
			}
			if m.filesDiff {
				return m, tea.Batch(again, m.reloadFilesDiff())
			}
		}
		return m, again

	case sinceMsg:
		return m, m.applySince(msg)

	case promptedMsg:
		return m, m.finishPrompt(msg)
	case agentMsg:
		return m, m.finishAgent(msg)

	case branchListMsg:
		return m, m.finishBranchList(msg)

	case gitInfoMsg:
		info := msg.info
		m.gits[msg.repo] = &info
		fetch := m.maybeAutoFetch(msg.repo, info.fetched)
		if (m.mode == modeChanges || m.mode == modeLog) && m.inChanges(msg.repo) {
			m.buildRows()
			var cmp tea.Cmd
			if m.mode == modeLog {
				cmp = m.loadComparison(msg.repo) // its refs may have moved too
			}
			return m, tea.Batch(fetch, cmp, m.requestDiff())
		}
		return m, fetch

	case wsMsg:
		info := msg.info
		m.ws[msg.dir] = &info
		var cmds []tea.Cmd
		for r, t := range info.fetched {
			cmds = append(cmds, m.maybeAutoFetch(r, t))
		}
		return m, tea.Batch(cmds...)

	case blameTick:
		if msg.seq == m.blameSeq && m.mode != modeList {
			return m, m.blameNow()
		}
		return m, nil

	case blameMsg:
		m.blames[msg.key] = msg.text
		m.blameFor, m.blameText = msg.key, msg.text
		return m, nil

	case diffMsg:
		if msg.seq == m.diffSeq {
			m.diffBusy = false
			if msg.key == m.diffKey {
				m.setDiff(msg)
			}
		}
		return m, nil

	case indexMsg:
		m.scanning = false
		if msg.ix != nil {
			m.ix = msg.ix
			if m.asked {
				m.flash = fmt.Sprintf("found %d places", len(m.ix.Places))
			}
			m.asked = false
			m.rebuild()
			if !m.moved {
				m.toStart()
			}
		}
		for _, done := range m.onScan {
			done(len(m.ix.Places))
		}
		m.onScan = nil
		return m, m.badgeCmds()

	case asyncMsg:
		return m, msg(m)
	case opMsg:
		m.state(msg.dir).busy = ""
		m.noteNew(msg.dir, msg.newUp)
		if msg.what == "fetched" && msg.err == nil && !msg.quiet {
			m.emit(plugins.Event{Name: "repo.fetched", Repo: msg.dir, New: msg.newUp, OK: true})
		}
		m.offerCarry(msg.dir, msg.err)
		m.forgetBlame()
		if msg.undo != nil {
			m.saved(m.rev.PushUndo(msg.dir, *msg.undo))
		}
		if msg.undone != nil {
			m.saved(m.rev.DropUndo(msg.dir, *msg.undone))
		}
		quiet := map[string]bool{"editor": true, "opener": true, "git tool": true}[msg.what]
		if msg.job != 0 {
			if msg.err != nil {
				m.state(msg.dir).jobErr = msg.err.Error()
			} else {
				m.clearRepoJobErr(msg.dir)
			}
		}
		var end tea.Cmd
		if msg.job != 0 {
			switch {
			case msg.result != "":
				end = m.endJobResult(msg.job, msg.result, msg.err != nil, msg.failedAt)
			case msg.err != nil:
				end = m.endJob(msg.job, fmt.Sprintf("%s failed: %v", strings.ToLower(progressive(msg.what)), msg.err), true)
			default:
				res := msg.what + "  " + filepath.Base(msg.dir)
				if msg.undo != nil {
					res += "  ·  z undoes it"
				}
				if msg.newUp > 0 {
					res += fmt.Sprintf("  ↓%d new", msg.newUp)
				}
				end = m.endJob(msg.job, res, false)
			}
		} else if msg.err != nil && !quiet {
			m.flash = fmt.Sprintf("%s failed: %v", msg.what, msg.err)
		}
		if m.trees.open {
			end = tea.Batch(end, m.loadTrees())
		}
		if (m.mode == modeChanges || m.mode == modeLog) && m.inChanges(msg.dir) {
			m.diffKey = "" // re-read the diff after any change
			return m, tea.Batch(end, m.rereadStatus(msg.dir), m.requestGitInfo(msg.dir))
		}
		if m.mode == modeFiles && m.fs.root == msg.dir {
			cmds := []tea.Cmd{end, m.loadFileTree(m.fs.root, m.fs.isGit)}
			if m.fs.isGit {
				cmds = append(cmds, m.requestStatus(msg.dir, true), m.requestGitInfo(msg.dir))
			}
			if m.filesDiff {
				m.diffKey = ""
				cmds = append(cmds, m.requestFilesDiff())
			} else if m.pv.absPath != "" {
				m.pv.key = ""
				cmds = append(cmds, m.requestPreview(m.pv.absPath, m.pv.relPath, true))
			}
			return m, tea.Batch(cmds...)
		}
		if m.mode == modeSearch && m.sr.root == msg.dir {
			cmds := []tea.Cmd{end}
			if m.sr.isGit {
				cmds = append(cmds, m.requestStatus(msg.dir, true), m.requestGitInfo(msg.dir))
			}
			if m.pv.absPath != "" {
				m.pv.key = ""
				cmds = append(cmds, m.requestPreview(m.pv.absPath, m.pv.relPath, true))
			}
			return m, tea.Batch(cmds...)
		}
		return m, tea.Batch(end, m.requestStatus(msg.dir, true), m.requestGitInfo(msg.dir))

	case tea.KeyMsg:
		m.flash = ""
		if m.prompt.active {
			return m.updatePrompt(msg)
		}
		if m.comp.active {
			return m.updateComposer(msg)
		}
		if m.bp.open {
			return m.updateBranchPopup(msg)
		}
		if m.pal.open {
			return m.updatePalette(msg)
		}
		if m.find.mode != finderNone {
			return m.updateFinder(msg)
		}
		if m.helpOpen {
			m.helpOpen = false
			return m, nil
		}
		if m.trees.open {
			return m.updateTrees(msg)
		}
		if msg.String() == "ctrl+c" {
			if m.stopJS() {
				return m, nil // first ctrl+c stops running JS commands
			}
			return m.quit()
		}
		// Inline filter / search inputs take priority over single-key shortcuts.
		if m.mode == modeFiles && m.fs.filtering {
			return m.updateFiles(msg)
		}
		if m.mode == modeLog && m.logFiltering {
			return m.updateLogFilter(msg)
		}
		if m.mode == modeSearch && m.sr.editing {
			return m.updateSearch(msg)
		}
		if m.isPaletteKey(msg.String()) {
			m.openPalette()
			return m, nil
		}
		// Number keys 1..9 switch top-bar tabs; 0 goes back to where hop started.
		if m.mode != modeList {
			ks := msg.String()
			if len(ks) == 1 && ks[0] >= '1' && ks[0] <= '9' {
				return m, m.openViewByIndex(int(ks[0] - '0'))
			}
			if ks == "0" {
				return m.goBack()
			}
		}
		// Keys bound to actions take the same path as the palette.
		if cmd, ok := m.dispatchKey(msg); ok {
			if m.mode == modeList && !m.quitting {
				m.keepListInView()
				cmd = tea.Batch(cmd, m.badgeCmds(), m.previewCmd())
			}
			return m, cmd
		}
		switch m.mode {
		case modeChanges, modeLog:
			return m.updateChanges(msg)
		case modeFiles:
			return m.updateFiles(msg)
		case modeSearch:
			return m.updateSearch(msg)
		}
		mm, cmd := m.updateList(msg)
		if m.mode == modeList && !m.quitting {
			m.keepListInView()
			cmd = tea.Batch(cmd, m.badgeCmds(), m.previewCmd())
		}
		return mm, cmd
	}
	return m, nil
}

func (m *model) toggleDirty() {
	m.dirtyOnly = !m.dirtyOnly
	m.rebuild()
}

// openSelected is → in the list: open a folder, or a repo (Changes if dirty, Files if clean).
func (m *model) openSelected() tea.Cmd {
	p, ok := m.selected()
	switch {
	case !ok:
		return nil
	case p.Kind == place.Group:
		m.enterScope(p)
		return m.requestWorkspace(p.Path)
	case place.RepoOf(p) != "":
		return m.openPlaceSmart(place.RepoOf(p))
	}
	return nil
}

func (m *model) choose(path string) (tea.Model, tea.Cmd) {
	m.result = path
	return m.quit()
}

// back undoes the latest step in the list: the search, the changed-only
// filter, then opened folders. With nothing left it quits, unless the app is
// set to stay open (then only ctrl+c quits).
func (m *model) back() (tea.Model, tea.Cmd) {
	switch {
	case m.input.Value() != "":
		m.input.SetValue("")
		m.rebuild()
	case m.dirtyOnly:
		m.dirtyOnly = false
		m.rebuild()
	case m.canLeaveScope():
		m.leaveScope()
	default:
		return m.quitFirst()
	}
	return m, tea.Batch(m.badgeCmds(), m.previewCmd())
}

// escHint describes what esc does next in the list.
func (m *model) escHint() string {
	switch {
	case m.input.Value() != "":
		return "clear"
	case m.dirtyOnly:
		return "show all"
	case m.canLeaveScope():
		return "back"
	case m.env.KeepOpen:
		return ""
	}
	return "quit"
}

// quit clears the inline list before exiting so it leaves no trace.
func (m *model) quit() (tea.Model, tea.Cmd) {
	m.quitting = true
	return m, tea.Quit
}

// updateList handles keys in the list (best match on top).
func (m *model) updateList(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.moved = true
	switch k.String() {
	case "esc":
		return m.back()
	case "enter":
		if p, ok := m.selected(); ok {
			return m.choose(p.Folder())
		}
		return m, nil
	case "up":
		m.cur = max(0, m.cur-1)
	case "down", "ctrl+n", "ctrl+j":
		m.cur = min(len(m.items)-1, m.cur+1)
	case "pgup":
		m.cur = max(0, m.cur-max(1, m.bodyHeight()-2))
	case "pgdown":
		m.cur = max(0, min(len(m.items)-1, m.cur+max(1, m.bodyHeight()-2)))
	case "right":
		if p, ok := m.selected(); ok && m.input.Position() == len(m.input.Value()) {
			if p.Kind == place.Group {
				m.enterScope(p)
				return m, m.requestWorkspace(p.Path)
			}
			if place.RepoOf(p) != "" {
				return m, m.openPlaceSmart(place.RepoOf(p))
			}
		}
		return m.typeKey(k)
	case "left":
		if m.canLeaveScope() && m.input.Position() == 0 {
			m.leaveScope()
			return m, nil
		}
		return m.typeKey(k)
	case "tab":
		m.toggleDirty()
	default:
		return m.typeKey(k)
	}
	m.cur = max(0, m.cur)
	return m, m.badgeCmds()
}

func (m *model) typeKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	if m.input.Value() != before {
		m.rebuild()
		m.toStart()
	}
	return m, tea.Batch(cmd, m.badgeCmds())
}
