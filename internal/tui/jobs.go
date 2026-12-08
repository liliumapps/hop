package tui

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Background jobs (fetch, pull, push, commit, workspace-wide commands) show in
// the status line while they run, with a spinner and live progress, and leave
// their result there for a few seconds afterwards. Key presses do not clear it.

var resultFor = 6 * time.Second // how long a result stays (shortened in tests)

var spinFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

type job struct {
	id      int
	label   string // "Pulling", "Pushing api-server"
	total   int
	done    int
	skipped int
	failed  int
	err     string   // first failure
	updated []string // "repo ↓3" per repo that took a note on success
	left    []string // "repo (why)" per repo skipped with a reason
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
	for i, j := range m.jobs {
		if j.id == id {
			m.jobs = append(m.jobs[:i], m.jobs[i+1:]...)
			break
		}
	}
	m.resultText, m.resultFailed = result, failed
	m.resultSeq++
	seq := m.resultSeq
	return tea.Tick(resultFor, func(time.Time) tea.Msg { return resultClear{seq} })
}

// summary describes a multi-repo job's progress or result.
func (j *job) summary() string {
	var parts []string
	if j.total > 1 {
		parts = append(parts, fmt.Sprintf("%d/%d", j.done+j.skipped+j.failed, j.total))
	}
	if j.skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", j.skipped))
	}
	if j.failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", j.failed))
	}
	return strings.Join(parts, " · ")
}

// jobLine is the status-line text for running jobs, else the last result.
func (m *model) jobLine() string {
	if len(m.jobs) > 0 {
		j := m.jobs[len(m.jobs)-1]
		s := sAccent.Render(spinFrames[m.spinFrame%len(spinFrames)]) + " " + sYellow.Render(j.label)
		if sum := j.summary(); sum != "" {
			s += sDim.Render(" " + sum)
		}
		if n := len(m.jobs) - 1; n > 0 {
			s += sDim.Render(fmt.Sprintf("  +%d more", n))
		}
		return s
	}
	if m.resultText == "" {
		return ""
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
		"switched": "Switching", "discarded": "Discarding", "undid": "Undoing",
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
		}
		return nil, true
	case jobStep:
		j := m.findJob(msg.id)
		if j == nil {
			return nil, true
		}
		if !msg.final {
			m.noteNew(msg.repo, msg.newUp)
			name := filepath.Base(msg.repo)
			switch {
			case msg.skipped:
				j.skipped++
				if msg.note != "" {
					j.left = append(j.left, name+" ("+msg.note+")")
				}
			case msg.err != nil:
				j.failed++
				if j.err == "" {
					j.err = filepath.Base(msg.repo) + ": " + msg.err.Error()
				}
			default:
				j.done++
				if msg.note != "" {
					j.updated = append(j.updated, name+" "+msg.note)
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
