package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/plugins"
)

// Background jobs (fetch, pull, push, commit, workspace-wide commands) show in
// the status line while they run, with a spinner and live progress, and leave
// their result there for a few seconds afterwards. Key presses do not clear it.

var resultFor = 6 * time.Second // how long a result stays (shortened in tests)

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type repoFailure struct {
	repo string
	name string
	err  string
}

type wsJobReport struct {
	label    string // e.g. "Pulling" while running, "pulled" when finished
	total    int
	done     int
	skipped  int
	running  bool
	failures []repoFailure
}

type job struct {
	id       int
	dir      string // workspace dir for multi-repo jobs
	label    string // "Pulling", "Pushing api-server"
	total    int
	done     int
	skipped  int
	failed   int
	err      string        // first failure
	failures []repoFailure // all failures in completion order
	updated  []string      // "repo ↓3" per repo that took a note on success
	command  string        // the custom command it runs, for command.done
	quiet    bool          // causes no events
	left     []string      // "repo (why)" per repo skipped with a reason
}

type (
	spinTick    struct{}
	resultClear struct{ seq int }

	// jobStep reports one repo of a multi-repo job; final ends the job.
	jobStep struct {
		id      int
		repo    string
		err     error
		skipped bool
		note    string // why it was skipped, or what it did
		newUp   int    // upstream commits a fetch brought in
		fetched bool
		final   bool
		ch      <-chan jobStep

		// set on the final step
		dir, doneLabel string
		repos          []string
	}
)

// startJob registers a running job and starts the spinner.
func (m *model) startJob(label string, total int) (*job, tea.Cmd) {
	m.jobSeq++
	j := &job{id: m.jobSeq, label: label, total: total}
	m.jobs = append(m.jobs, j)
	return j, m.spin()
}

func (m *model) spin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return tea.Tick(90*time.Millisecond, func(time.Time) tea.Msg { return spinTick{} })
}

func (m *model) findJob(id int) *job {
	for _, j := range m.jobs {
		if j.id == id {
			return j
		}
	}
	return nil
}

// endJob removes a job and shows its result for a while.
func (m *model) endJob(id int, result string, failed bool) tea.Cmd {
	return m.endJobResult(id, result, failed, 0)
}

// endJobResult removes a job and shows its result. When failedAt > 0, the
// prefix before failedAt succeeded and is styled green while the trailing
// failure summary is styled red.
func (m *model) endJobResult(id int, result string, failed bool, failedAt int) tea.Cmd {
	for i, j := range m.jobs {
		if j.id == id {
			m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
			break
		}
	}
	m.resultText, m.resultFailed, m.resultFailedAt = result, failed, failedAt
	m.resultSeq++
	seq := m.resultSeq
	d := resultFor
	if failed {
		d = 2 * resultFor
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return resultClear{seq} })
}

// summaryStyled describes a multi-repo job's live progress with color cues.
func (j *job) summaryStyled() string {
	var parts []string
	if j.total > 1 {
		parts = append(parts, sDim.Render(fmt.Sprintf("%d/%d", j.done+j.skipped+j.failed, j.total)))
	}
	if j.done > 0 && (j.skipped > 0 || j.failed > 0) {
		parts = append(parts, sGreen.Render(fmt.Sprintf("%d ok", j.done)))
	}
	if j.skipped > 0 {
		parts = append(parts, sDim.Render(fmt.Sprintf("%d skipped", j.skipped)))
	}
	if j.failed > 0 {
		failText := fmt.Sprintf("%d failed", j.failed)
		if n := len(j.failures); n > 0 {
			last := j.failures[n-1]
			failText += fmt.Sprintf(" (%s: %s)", last.name, last.err)
		}
		parts = append(parts, sRed.Render(failText))
	}
	return strings.Join(parts, sDim.Render(" · "))
}

// formatFailures joins up to maxShow repo failures and counts any remaining ones.
func formatFailures(failures []repoFailure, maxShow int) string {
	if len(failures) == 0 || maxShow <= 0 {
		return ""
	}
	shown := min(len(failures), maxShow)
	items := make([]string, shown)
	for i := 0; i < shown; i++ {
		items[i] = failures[i].name + ": " + failures[i].err
	}
	out := strings.Join(items, "; ")
	if len(failures) > shown {
		out += fmt.Sprintf(" +%d more", len(failures)-shown)
	}
	return out
}

// clearRepoJobErr clears a repo's last error and removes it from workspace failure lists.
func (m *model) clearRepoJobErr(repo string) {
	if repo == "" {
		return
	}
	if rs := m.states[repo]; rs != nil {
		rs.jobErr = ""
	}
	for dir, rep := range m.wsJobs {
		if rep == nil || len(rep.failures) == 0 {
			continue
		}
		kept := rep.failures[:0]
		for _, f := range rep.failures {
			if f.repo != repo {
				kept = append(kept, f)
			}
		}
		rep.failures = kept
		if !rep.running && len(rep.failures) == 0 {
			delete(m.wsJobs, dir)
		}
	}
}

// jobLine is the status-line text for running jobs, else the last result.
func (m *model) jobLine() string {
	if len(m.jobs) > 0 {
		j := m.jobs[len(m.jobs)-1]
		s := sYellow.Render(spinFrames[m.spinFrame%len(spinFrames)]) + " " + sYellow.Render(j.label)
		if sum := j.summaryStyled(); sum != "" {
			s += " " + sum
		}
		if n := len(m.jobs) - 1; n > 0 {
			s += sDim.Render(fmt.Sprintf("  +%d more", n))
		}
		return s
	}
	if m.resultText == "" {
		return ""
	}
	if m.resultFailed && m.resultFailedAt > 0 && m.resultFailedAt < len(m.resultText) {
		head := m.resultText[:m.resultFailedAt]
		tail := m.resultText[m.resultFailedAt:]
		if rest, ok := strings.CutPrefix(tail, " · "); ok {
			return sGreen.Render(head) + sDim.Render(" · ") + sRed.Render(rest)
		}
		return sGreen.Render(head) + sRed.Render(tail)
	}
	if m.resultFailed {
		return sRed.Render(m.resultText)
	}
	return sGreen.Render(m.resultText)
}

// progressive maps a past-tense result ("pulled 3") to the running label.
func progressive(done string) string {
	verbs := map[string]string{
		"fetched": "Fetching", "fetch": "Fetching", "pulled": "Pulling", "pushed": "Pushing", "rebased": "Pulling with rebase",
		"staged": "Staging", "unstaged": "Unstaging", "committed": "Committing", "amended": "Amending",
		"stashed": "Stashing", "popped": "Popping", "applied": "Applying", "dropped": "Dropping",
		"switched": "Switching", "discarded": "Discarding", "undid": "Undoing", "deleted": "Deleting",
		"took": "Taking", "restored": "Restoring", "cherry-picked": "Cherry-picking", "ignored": "Ignoring",
		"added": "Adding", "folded": "Folding", "merged": "Merging",
	}
	f := strings.Fields(done)
	if len(f) > 0 {
		if v, ok := verbs[f[0]]; ok {
			return v + strings.TrimPrefix(done, f[0])
		}
	}
	return "Working: " + done
}

// handleJobMsg updates jobs; ok is false when msg is not a job message.
func (m *model) handleJobMsg(msg tea.Msg) (tea.Cmd, bool) {
	switch msg := msg.(type) {
	case spinTick:
		m.spinFrame++
		if len(m.jobs) == 0 {
			m.spinning = false
			return nil, true
		}
		return tea.Tick(90*time.Millisecond, func(time.Time) tea.Msg { return spinTick{} }), true
	case resultClear:
		if msg.seq == m.resultSeq {
			m.resultText = ""
			m.resultFailedAt = 0
		}
		return nil, true
	case jobStep:
		j := m.findJob(msg.id)
		if j == nil {
			return nil, true
		}
		if !msg.final {
			m.noteNew(msg.repo, msg.newUp)
			if msg.fetched && !j.quiet {
				m.emit(plugins.Event{Name: "repo.fetched", Repo: msg.repo, New: msg.newUp, OK: true})
			}
			name := filepath.Base(msg.repo)
			switch {
			case msg.skipped:
				j.skipped++
				if msg.note != "" {
					j.left = append(j.left, name+" ("+msg.note+")")
				}
				if msg.repo != "" {
					m.state(msg.repo).jobErr = ""
				}
			case msg.err != nil:
				j.failed++
				errMsg := msg.err.Error()
				j.failures = append(j.failures, repoFailure{repo: msg.repo, name: name, err: errMsg})
				if j.err == "" {
					j.err = name + ": " + errMsg
				}
				if msg.repo != "" {
					m.state(msg.repo).jobErr = errMsg
				}
			default:
				j.done++
				if msg.note != "" {
					j.updated = append(j.updated, name+" "+msg.note)
				}
				if msg.repo != "" {
					m.state(msg.repo).jobErr = ""
				}
			}
			if j.dir != "" {
				if rep := m.wsJobs[j.dir]; rep != nil {
					rep.done = j.done
					rep.skipped = j.skipped
					rep.failures = append(rep.failures[:0], j.failures...)
				}
			}
			if msg.repo != "" {
				m.state(msg.repo).busy = ""
			}
			ch := msg.ch
			return tea.Batch(m.requestStatus(msg.repo, true), func() tea.Msg { return <-ch }), true
		}
		return m.finishForAll(j, msg), true
	}
	return nil, false
}
