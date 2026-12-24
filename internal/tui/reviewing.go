package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/liliumapps/hop/internal/diffview"
	"github.com/liliumapps/hop/internal/git"
	"github.com/liliumapps/hop/internal/review"
)

// Reviewing: what was read (files and hunks), what changed since the last
// look, and discards that can be undone. Marks are tied to contents, so a
// file an agent edits again is unreviewed again.

// ---- reviewed marks ----

// markedPaths lists the changed files of repo that carry a mark, so a status
// refresh checks only their contents.
func (m *model) markedPaths(repo string) map[string]bool {
	out := map[string]bool{}
	for p, mk := range m.rev.Repo(repo).Marks {
		if mk.File != "" {
			out[p] = true
		}
	}
	return out
}

func (m *model) fileReviewed(repo, path string) bool {
	rs := m.states[repo]
	return rs != nil && rs.prints[path] != "" && m.rev.FileDone(repo, path, rs.prints[path])
}

// reviewProgress counts reviewed and changed files in the changes view.
func (m *model) reviewProgress() (done, total int) {
	for _, repo := range m.repos {
		rs := m.states[repo]
		if rs == nil || !rs.loaded {
			continue
		}
		for _, f := range rs.st.Files {
			total++
			if m.fileReviewed(repo, f.Path) {
				done++
			}
		}
	}
	return done, total
}

// syncDone tells the diff view which hunks are reviewed.
func (m *model) syncDone() {
	if m.dv == nil || m.dd == nil {
		return
	}
	r, ok := m.currentRow()
	if !ok || !r.isFile() || m.mode != modeChanges {
		m.dv.Done = nil
		return
	}
	whole := m.fileReviewed(r.repo, r.file.Path)
	m.dv.Done = make([]bool, len(m.hunkKeys))
	for i, k := range m.hunkKeys {
		m.dv.Done[i] = whole || m.rev.HunkDone(r.repo, r.file.Path, k)
	}
}

// shownPrint is the contents of the selected file as the user saw it: from
// when its diff (or rendered preview) was read. ok is false when nothing of
// it is on screen yet.
func (m *model) shownPrint(r fileRow) (fp string, ok bool) {
	if m.changesPreview {
		abs := filepath.Join(r.repo, filepath.FromSlash(r.file.Path))
		if m.pv.doc == nil || m.pv.absPath != abs || m.pv.loading {
			return "", false
		}
		fi, err := os.Stat(abs)
		if err != nil || !fi.ModTime().Equal(m.pv.doc.ModTime) || fi.Size() != m.pv.doc.Size {
			return "changed", true // matches no contents
		}
		return git.Fingerprint(r.repo, r.file.Path), true
	}
	if m.shownRow != rowKey(r) || m.shownFP == "" {
		return "", false
	}
	return m.shownFP, true
}

func (m *model) saved(err error) {
	if err != nil {
		m.flash = "could not save the review: " + err.Error()
	}
}

// toggleReviewed marks the hunks under the cursor or selection (diff focused)
// or the whole file, then moves on to the next one to review.
func (m *model) toggleReviewed() tea.Cmd {
	if rows := m.marked(); len(rows) > 0 {
		return m.markReviewed(rows)
	}
	r, ok := m.currentRow()
	if !ok || !r.isFile() {
		m.flash = "select a changed file to mark it reviewed"
		return nil
	}
	path := r.file.Path
	seen, ok := m.shownPrint(r)
	if !ok {
		m.flash = "still loading " + filepath.Base(path)
		return nil
	}
	byHunk := m.focusDiff && !m.changesPreview && m.dv != nil && len(m.dv.Hunks()) > 0 && m.dd != nil
	if byHunk {
		return m.toggleHunksReviewed(r, seen)
	}
	if m.fileReviewed(r.repo, path) {
		m.saved(m.rev.Unmark(r.repo, path, nil))
		m.syncDone()
		return nil
	}
	m.markFile(r, seen)
	return m.nextUnreviewed()
}

func (m *model) markFile(r fileRow, seen string) {
	var keys []string
	if m.shownRow == rowKey(r) {
		keys = m.hunkKeys
	}
	m.saved(m.rev.MarkFile(r.repo, r.file.Path, seen, keys))
	rs := m.state(r.repo)
	if rs.prints == nil {
		rs.prints = map[string]string{}
	}
	rs.prints[r.file.Path] = seen
	m.syncDone()
}

func (m *model) toggleHunksReviewed(r fileRow, seen string) tea.Cmd {
	lo, hi, _ := m.diffSelRange()
	a, b := m.dv.HunkAt(lo), m.dv.HunkAt(hi)
	m.dsel = -1
	m.syncDone()
	keys, all := []string{}, true
	for i := a; i <= b && i < len(m.hunkKeys); i++ {
		keys = append(keys, m.hunkKeys[i])
		all = all && m.dv.Done[i]
	}
	path := r.file.Path
	if all {
		if m.fileReviewed(r.repo, path) { // keep the other hunks of a file marked whole
			m.saved(m.rev.MarkHunks(r.repo, path, m.hunkKeys))
		}
		m.saved(m.rev.Unmark(r.repo, path, keys))
		m.syncDone()
		return nil
	}
	m.saved(m.rev.MarkHunks(r.repo, path, keys))
	m.syncDone()
	for i := range m.dv.Done {
		j := (b + 1 + i) % len(m.dv.Done)
		if !m.dv.Done[j] {
			row := m.dv.Hunks()[j]
			m.scrollTo(row)
			m.moveCursor(row)
			return m.blameLater()
		}
	}
	// Every hunk here is reviewed. With both staged and unstaged parts, the
	// other part still needs a look.
	if r.file.X != '.' && r.file.Y != '.' && !r.file.Untrack {
		m.flash = "every hunk here is reviewed"
		return nil
	}
	m.markFile(r, seen)
	return m.nextUnreviewed()
}

// nextUnreviewed selects the next file to review, wrapping around.
func (m *model) nextUnreviewed() tea.Cmd {
	n := len(m.rows)
	for k := 1; k < n; k++ {
		i := (m.ccur + k) % n
		r := m.rows[i]
		if r.isFile() && !m.fileReviewed(r.repo, r.file.Path) {
			m.ccur = i
			m.fixFileCursor(1)
			return m.selectionChanged()
		}
	}
	if done, total := m.reviewProgress(); total > 0 && done == total {
		m.flash = fmt.Sprintf("all %d file%s reviewed", total, plural(total))
	}
	return nil
}

// ---- since your last look ----

// repoSince is what changed in a repository since the last look.
type repoSince struct {
	tree    string // latest snapshot
	n       int    // files that differ from the last look
	loading bool
	next    time.Time // snapshots of big repositories are spaced out
	err     string
}

type sinceMsg struct {
	repo  string
	base  string // the last look it was compared with
	tree  string
	n     int
	reset bool // the last look is gone: start over from tree
	took  time.Duration
	err   error
}

// snaps returns repo's snapshot store and the lock its users share.
func (m *model) snaps(repo string) (git.Snapshots, *sync.Mutex) {
	mu := m.snapMu[repo]
	if mu == nil {
		mu = &sync.Mutex{}
		m.snapMu[repo] = mu
		s := git.SnapshotsFor(m.env.SnapDir, repo)
		go func() {
			mu.Lock()
			defer mu.Unlock()
			pruneOld(s.Store, 14*24*time.Hour)
		}()
	}
	return git.SnapshotsFor(m.env.SnapDir, repo), mu
}

// pruneOld removes snapshot objects not written or reused for a while.
func pruneOld(dir string, age time.Duration) {
	cut := time.Now().Add(-age)
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, err := d.Info(); err == nil && fi.ModTime().Before(cut) {
			_ = os.Remove(p)
		}
		return nil
	})
}

// requestSince compares the work tree with the last look.
func (m *model) requestSince(repo string) tea.Cmd {
	if m.env.SnapDir == "" || repo == "" || m.mode != modeChanges || len(m.repos) != 1 {
		return nil
	}
	rs := m.state(repo)
	if !rs.loaded || rs.st.Err != nil || rs.since.loading || time.Now().Before(rs.since.next) {
		return nil
	}
	if len(rs.st.Files) > git.MaxSnapshotFiles {
		rs.since = repoSince{err: fmt.Sprintf("too many changed files (%d) to compare with your last look", len(rs.st.Files))}
		return nil
	}
	rs.since.loading = true
	base := m.rev.Repo(repo).Seen
	s, mu := m.snaps(repo)
	return func() tea.Msg {
		mu.Lock()
		defer mu.Unlock()
		ctx, start := context.Background(), time.Now()
		tree, err := s.Take(ctx)
		if err != nil {
			return sinceMsg{repo: repo, base: base, err: err, took: time.Since(start)}
		}
		out := sinceMsg{repo: repo, base: base, tree: tree, reset: base == ""}
		if base != "" {
			if out.n, err = s.Changed(ctx, base, tree); err != nil {
				out.n, out.reset = 0, true
			}
		}
		out.took = time.Since(start)
		return out
	}
}

func (m *model) applySince(msg sinceMsg) tea.Cmd {
	rs := m.state(msg.repo)
	rs.since.loading = false
	rs.since.next = time.Now().Add(10 * msg.took)
	if msg.err != nil {
		rs.since.err = msg.err.Error()
		return nil
	}
	rs.since.err = ""
	if msg.base != m.rev.Repo(msg.repo).Seen {
		rs.since.next = time.Time{}
		return m.requestSince(msg.repo) // marked as seen meanwhile
	}
	if msg.reset {
		m.saved(m.rev.SetSeen(msg.repo, msg.tree))
	}
	if msg.tree == rs.since.tree && msg.n == rs.since.n {
		return nil
	}
	rs.since.tree, rs.since.n = msg.tree, msg.n
	if m.mode == modeChanges && m.inChanges(msg.repo) {
		m.buildRows()
		return m.requestDiff()
	}
	return nil
}

func (m *model) seenWhen(repo string) string {
	at := time.Unix(m.rev.Repo(repo).SeenAt, 0)
	return git.Ago(at)
}

// jumpSince selects "since your last look".
func (m *model) jumpSince() tea.Cmd {
	for i, r := range m.rows {
		if r.since {
			m.ccur = i
			m.fixFileCursor(1)
			m.focusDiff = true
			return m.selectionChanged()
		}
	}
	rs := m.state(m.repo)
	switch {
	case len(m.repos) > 1:
		m.flash = "open one repo to see what changed since your last look"
	case rs.since.err != "":
		m.flash = rs.since.err
	case rs.since.tree == "":
		m.flash = "still comparing with your last look…"
		return m.requestSince(m.repo)
	default:
		m.flash = "nothing changed since your last look, " + m.seenWhen(m.repo)
	}
	return nil
}

// markAllSeen makes the state on screen the last look.
func (m *model) markAllSeen(repo string) tea.Cmd {
	rs := m.state(repo)
	if rs.since.tree == "" {
		m.flash = "still comparing with your last look…"
		return m.requestSince(repo)
	}
	m.saved(m.rev.SetSeen(repo, rs.since.tree))
	rs.since.n = 0
	m.buildRows()
	if m.flash == "" {
		m.flash = "seen: L shows what changes from here on"
	}
	return m.requestDiff()
}

// ---- discard, with undo ----

// discardOp runs a discard as a job, saving a copy of the work tree first. If
// the copy fails, nothing is discarded.
func (m *model) discardOp(repo, done string, fn func(ctx context.Context) error) tea.Cmd {
	if m.env.SnapDir == "" {
		return m.op(repo, done, fn)
	}
	m.state(repo).busy = done
	j, spin := m.startJob(progressive(done)+"  "+filepath.Base(repo), 1)
	id := j.id
	s, mu := m.snaps(repo)
	return tea.Batch(spin, func() tea.Msg {
		mu.Lock()
		defer mu.Unlock()
		ctx := context.Background()
		msg := opMsg{dir: repo, what: done, job: id}
		before, err := s.Take(ctx)
		if err != nil {
			msg.err = fmt.Errorf("nothing was changed, saving a copy failed: %w", err)
			return msg
		}
		msg.err = fn(ctx)
		if after, aerr := s.Take(ctx); aerr == nil && after != before {
			msg.undo = &review.Undo{What: done, Before: before, After: after}
		}
		return msg
	})
}

// undoDiscard brings back the latest discard.
func (m *model) undoDiscard(repo string) tea.Cmd {
	u, ok := m.rev.LastUndo(repo)
	if !ok {
		m.flash = "no discard to undo here"
		return nil
	}
	rs := m.state(repo)
	rs.busy = "undo"
	j, spin := m.startJob("Restoring what was "+u.What, 1)
	id := j.id
	s, mu := m.snaps(repo)
	return tea.Batch(spin, func() tea.Msg {
		mu.Lock()
		defer mu.Unlock()
		err := s.Restore(context.Background(), u.Before, u.After)
		msg := opMsg{dir: repo, what: "undid: " + u.What, err: err, job: id}
		if err == nil {
			msg.undone = &u
		}
		return msg
	})
}

// ---- hunks and lines ----

// partPatch is the patch for the selected lines, or the hunk under the cursor.
func (m *model) partPatch(reverse bool) (string, error) {
	if lo, hi, on := m.diffSelRange(); on {
		return git.LinesPatch(m.raw, m.dv.Selection(lo, hi), reverse)
	}
	if len(m.dv.Hunks()) == 0 {
		return "", errors.New("no hunk here")
	}
	return git.HunkPatch(m.raw, m.dv.HunkAt(m.dcur))
}

// partName says what s, u, and D act on.
func (m *model) partName() string {
	if _, _, on := m.diffSelRange(); on {
		return "selected lines"
	}
	return "hunk"
}

// ---- keeping the diff current ----

// diffAnchor remembers where the cursor is by content, so a reloaded diff
// keeps its place.
type diffAnchor struct {
	text   string
	kind   diffview.Kind
	row    int
	offset int
}

func (m *model) anchorDiff() diffAnchor {
	a := diffAnchor{row: m.dcur, offset: m.dcur - m.dscroll}
	if m.dv != nil {
		a.text, _ = m.dv.TextAt(m.dcur)
		a.kind = m.dv.KindAt(m.dcur)
	}
	return a
}

func (m *model) restoreDiff(a diffAnchor) {
	row := a.row
	if m.dv != nil && strings.TrimSpace(a.text) != "" {
		if i := m.dv.Find(a.text, a.kind, a.row); i >= 0 {
			row = i
		}
	}
	m.scrollTo(row - a.offset)
	m.moveCursor(row)
}

// forgetBlame drops cached blame; line numbers or history moved.
func (m *model) forgetBlame() {
	m.blames = map[string]string{}
	m.blameFor, m.blameText = "", ""
}
