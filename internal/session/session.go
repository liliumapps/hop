// Package session keeps a per-shell back/forward stack of visited places.
package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/liliumapps/hop/internal/place"
)

// MaxDepth caps the stack length.
const MaxDepth = 100

// MaxAge is how long an untouched session file is kept.
const MaxAge = 7 * 24 * time.Hour

// Session is one shell's navigation history.
type Session struct {
	Stack  []string `json:"stack"`
	Cursor int      `json:"cursor"`

	path string
}

// ValidID reports whether id is safe to use as a file name.
func ValidID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	return strings.IndexFunc(id, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '-' || r == '_')
	}) < 0
}

// Load reads the session id from dir; a missing file is an empty session.
func Load(dir, id string) (*Session, error) {
	s := &Session{path: filepath.Join(dir, id+".json"), Cursor: -1}
	b, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, s); err != nil {
		*s = Session{path: s.path}
	}
	if s.Cursor < 0 || s.Cursor >= len(s.Stack) {
		s.Cursor = len(s.Stack) - 1
	}
	return s, nil
}

// Save writes the session.
func (s *Session) Save() error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return place.WriteFileAtomic(s.path, b)
}

// Current returns the place at the cursor.
func (s *Session) Current() string {
	if s.Cursor < 0 || s.Cursor >= len(s.Stack) {
		return ""
	}
	return s.Stack[s.Cursor]
}

// Push records a visit. Visiting the place already at the cursor is a no-op
// (that is what happens after back/forward), so it returns false.
func (s *Session) Push(p string) bool {
	if s.Current() == p {
		return false
	}
	s.Cursor = max(-1, min(s.Cursor, len(s.Stack)-1))
	s.Stack = append(s.Stack[:s.Cursor+1], p)
	if len(s.Stack) > MaxDepth {
		s.Stack = s.Stack[len(s.Stack)-MaxDepth:]
	}
	s.Cursor = len(s.Stack) - 1
	return true
}

// Move steps the cursor by delta (negative is back), skipping places that no
// longer exist, and returns the place it lands on.
func (s *Session) Move(delta int, exists func(string) bool) (string, bool) {
	step := 1
	if delta < 0 {
		step, delta = -1, -delta
	}
	c := s.Cursor
	for delta > 0 {
		c += step
		if c < 0 || c >= len(s.Stack) {
			return "", false
		}
		if exists(s.Stack[c]) {
			delta--
		}
	}
	s.Cursor = c
	return s.Stack[c], true
}

// Prune deletes session files untouched for longer than MaxAge.
func Prune(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-MaxAge)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && strings.HasSuffix(e.Name(), ".json") && info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}
