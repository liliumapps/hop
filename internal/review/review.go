// Package review stores what the user has reviewed: marks on files and hunks,
// the last "seen" snapshot of each repository, discards that can be undone,
// and the feedback being collected for an agent. Every change is saved right
// away, so nothing is lost when hop closes or crashes.
package review

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/liliumapps/hop/internal/place"
)

const (
	maxUndo   = 10
	undoFor   = 7 * 24 * time.Hour
	maxRepos  = 200
	maxHunks  = 500
	staleRepo = 90 * 24 * time.Hour
)

// Mark is what was reviewed in one file.
type Mark struct {
	File  string   `json:"file,omitempty"`  // contents when the whole file was reviewed
	Hunks []string `json:"hunks,omitempty"` // reviewed hunks, by what they change
}

// Undo is a discard that can be taken back.
type Undo struct {
	What   string `json:"what"`
	Before string `json:"before"` // snapshots around the discard
	After  string `json:"after"`
	At     int64  `json:"at"`
}

// Repo is the review state of one repository.
type Repo struct {
	Seen   string           `json:"seen,omitempty"` // snapshot at the last look
	SeenAt int64            `json:"seenAt,omitempty"`
	Marks  map[string]*Mark `json:"marks,omitempty"`
	Undo   []Undo           `json:"undo,omitempty"` // newest last
	At     int64            `json:"at"`
}

// Note is one piece of feedback for an agent.
type Note struct {
	Repo string `json:"repo"`
	Ref  string `json:"ref"` // "internal/tui/model.go:42-50"
	Lang string `json:"lang,omitempty"`
	Body string `json:"body"`
	Note string `json:"note,omitempty"`

	// Where to show it: the last line it is about (0 for the whole file), and
	// that line's text, to find it again after edits.
	Path string `json:"path,omitempty"`
	Line int    `json:"line,omitempty"`
	Old  bool   `json:"old,omitempty"` // Line is in the old version: it was removed
	Code string `json:"code,omitempty"`
}

// Place is the file and line a note is shown at. Notes saved by older versions
// only have them in Ref.
func (n Note) Place() (path string, line int) {
	if n.Path != "" {
		return n.Path, n.Line
	}
	i := strings.LastIndex(n.Ref, ":")
	if i < 0 {
		return n.Ref, 0
	}
	last := n.Ref[i+1:]
	if j := strings.LastIndex(last, "-"); j >= 0 {
		last = last[j+1:]
	}
	line, err := strconv.Atoi(last)
	if err != nil {
		return n.Ref, 0
	}
	return n.Ref[:i], line
}

// WholeFile is whether the note is about a file and no part of it.
func (n Note) WholeFile() bool {
	_, line := n.Place()
	return line == 0 && n.Body == ""
}

type data struct {
	Repos map[string]*Repo `json:"repos,omitempty"`
	Notes []Note           `json:"notes,omitempty"`
}

// Store is the review file. An empty path keeps everything in memory.
type Store struct {
	path string
	d    data
}

// Open reads the store; a missing or damaged file is an empty store.
func Open(path string) (*Store, error) {
	s := &Store{path: path}
	return s, s.load()
}

func (s *Store) load() error {
	if s.path == "" {
		return nil
	}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var d data
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	s.d = d
	return nil
}

// update re-reads the file first, so another hop's changes are kept.
func (s *Store) update(fn func(d *data)) error {
	_ = s.load()
	fn(&s.d)
	if s.path == "" {
		return nil
	}
	if len(s.d.Repos) > maxRepos {
		cut := time.Now().Add(-staleRepo).Unix()
		for k, r := range s.d.Repos {
			if r.At < cut {
				delete(s.d.Repos, k)
			}
		}
	}
	b, err := json.MarshalIndent(s.d, "", " ")
	if err != nil {
		return err
	}
	return place.WriteFileAtomic(s.path, b)
}

func (s *Store) updateRepo(repo string, fn func(r *Repo)) error {
	return s.update(func(d *data) {
		if d.Repos == nil {
			d.Repos = map[string]*Repo{}
		}
		r := d.Repos[repo]
		if r == nil {
			r = &Repo{}
			d.Repos[repo] = r
		}
		if r.Marks == nil {
			r.Marks = map[string]*Mark{}
		}
		fn(r)
		r.At = time.Now().Unix()
	})
}

// Repo returns a repository's review state (empty when there is none).
func (s *Store) Repo(repo string) Repo {
	if r := s.d.Repos[repo]; r != nil {
		return *r
	}
	return Repo{}
}

// FileDone reports whether path was reviewed with exactly these contents.
func (s *Store) FileDone(repo, path, contents string) bool {
	m := s.Repo(repo).Marks[path]
	return m != nil && m.File != "" && m.File == contents
}

// HunkDone reports whether a hunk of path was reviewed.
func (s *Store) HunkDone(repo, path, hunk string) bool {
	m := s.Repo(repo).Marks[path]
	return m != nil && slices.Contains(m.Hunks, hunk)
}

// MarkFile marks path reviewed as of contents, with its hunks.
func (s *Store) MarkFile(repo, path, contents string, hunks []string) error {
	return s.updateRepo(repo, func(r *Repo) {
		m := r.Marks[path]
		if m == nil {
			m = &Mark{}
			r.Marks[path] = m
		}
		m.File = contents
		m.add(hunks)
	})
}

// MarkHunks marks some hunks of path reviewed.
func (s *Store) MarkHunks(repo, path string, hunks []string) error {
	return s.updateRepo(repo, func(r *Repo) {
		m := r.Marks[path]
		if m == nil {
			m = &Mark{}
			r.Marks[path] = m
		}
		m.add(hunks)
	})
}

func (m *Mark) add(hunks []string) {
	for _, h := range hunks {
		if !slices.Contains(m.Hunks, h) {
			m.Hunks = append(m.Hunks, h)
		}
	}
	if n := len(m.Hunks) - maxHunks; n > 0 {
		m.Hunks = m.Hunks[n:]
	}
}

// Unmark forgets hunks of path, or everything about path when hunks is nil.
func (s *Store) Unmark(repo, path string, hunks []string) error {
	return s.updateRepo(repo, func(r *Repo) {
		m := r.Marks[path]
		if m == nil {
			return
		}
		m.File = ""
		if hunks != nil {
			m.Hunks = slices.DeleteFunc(slices.Clone(m.Hunks), func(h string) bool { return slices.Contains(hunks, h) })
		}
		if hunks == nil || len(m.Hunks) == 0 {
			delete(r.Marks, path)
		}
	})
}

// SetSeen records the snapshot of the latest look.
func (s *Store) SetSeen(repo, tree string) error {
	return s.updateRepo(repo, func(r *Repo) { r.Seen, r.SeenAt = tree, time.Now().Unix() })
}

// PushUndo remembers a discard.
func (s *Store) PushUndo(repo string, u Undo) error {
	return s.updateRepo(repo, func(r *Repo) {
		u.At = time.Now().Unix()
		r.Undo = append(r.fresh(), u)
		if n := len(r.Undo) - maxUndo; n > 0 {
			r.Undo = r.Undo[n:]
		}
	})
}

// LastUndo is the newest discard that can still be undone.
func (s *Store) LastUndo(repo string) (Undo, bool) {
	r := s.Repo(repo)
	f := r.fresh()
	if len(f) == 0 {
		return Undo{}, false
	}
	return f[len(f)-1], true
}

func (r *Repo) fresh() []Undo {
	cut := time.Now().Add(-undoFor).Unix()
	return slices.DeleteFunc(slices.Clone(r.Undo), func(u Undo) bool { return u.At < cut })
}

// DropUndo forgets an undone discard.
func (s *Store) DropUndo(repo string, u Undo) error {
	return s.updateRepo(repo, func(r *Repo) {
		r.Undo = slices.DeleteFunc(slices.Clone(r.Undo), func(x Undo) bool { return x == u })
	})
}

// Notes is the feedback collected so far.
func (s *Store) Notes() []Note { return s.d.Notes }

// AddNote appends feedback.
func (s *Store) AddNote(n Note) error {
	return s.update(func(d *data) { d.Notes = append(d.Notes, n) })
}

// ReplaceNote changes a note in its place; it is added when old is gone.
func (s *Store) ReplaceNote(old, n Note) error {
	return s.update(func(d *data) {
		d.Notes = slices.Clone(d.Notes)
		if i := slices.Index(d.Notes, old); i >= 0 {
			d.Notes[i] = n
			return
		}
		d.Notes = append(d.Notes, n)
	})
}

// RemoveNotes drops the given notes, keeping any added meanwhile.
func (s *Store) RemoveNotes(ns []Note) error {
	ns = slices.Clone(ns)
	return s.update(func(d *data) {
		d.Notes = slices.DeleteFunc(slices.Clone(d.Notes), func(x Note) bool { return slices.Contains(ns, x) })
	})
}
