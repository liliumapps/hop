// Package rank matches queries against places and orders them by match
// quality, frecency, and locality.
package rank

import (
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/liliumapps/hop/internal/place"
)

// Match tiers, best first.
const (
	TierExact    = iota // last word equals the place's folder name
	TierPrefix          // folder name starts with the last word
	TierContains        // folder name contains the last word
	TierPath            // words match the path, in order
	TierFuzzy           // query skips letters of the name (interactive only)
)

// Candidate is a ranked place.
type Candidate struct {
	Place  place.Place
	Tier   int
	Score  float64 // frecency
	near   near
	pinned bool
}

// Options tune ranking.
type Options struct {
	Usage place.Usage
	Now   int64
	Here  *place.Place // place of the working directory, if any
	Cwd   string       // working directory; distances are measured from Here, else from it
	Fuzzy bool         // allow subsequence matches
	Pins  map[string]bool
}

// near is where a place sits relative to the working directory.
type near struct {
	group int // groupHere, groupClose, groupVisited, groupFar
	dist  int // folder steps between the place and the anchor
	up    int // steps from the anchor up to the shared folder
	unit  bool
}

// Groups, closest first: the current place; places within closeDist steps of
// it (a few folders up or down, siblings included); visited places; the rest.
const (
	groupHere = iota
	groupClose
	groupVisited
	groupFar
)

// closeDist is how many folder steps away still counts as close.
const closeDist = 2

func components(p string) []string {
	return strings.Split(strings.Trim(filepath.ToSlash(p), "/"), "/")
}

// distance returns steps up from a to the shared ancestor, and down to b.
func distance(a, b []string) (up, down int) {
	c := 0
	for c < len(a) && c < len(b) && a[c] == b[c] {
		c++
	}
	return len(a) - c, len(b) - c
}

func nearness(p place.Place, anchor []string, visited bool) near {
	n := near{group: groupFar, unit: p.Kind == place.Unit}
	if visited {
		n.group = groupVisited
	}
	if anchor == nil {
		return n
	}
	up, down := distance(anchor, components(p.Folder()))
	n.dist, n.up = up+down, up
	switch {
	case n.dist == 0:
		n.group = groupHere
	case n.dist <= closeDist:
		n.group = groupClose
	}
	return n
}

func less(a, b Candidate) bool {
	if a.pinned != b.pinned {
		return a.pinned // pinned places lead
	}
	if a.near.group != b.near.group {
		return a.near.group < b.near.group
	}
	if a.near.group == groupVisited && a.Score != b.Score {
		return a.Score > b.Score // history orders visited places
	}
	if a.near.dist != b.near.dist {
		return a.near.dist < b.near.dist
	}
	if a.near.unit != b.near.unit {
		return !a.near.unit // packages after repos and folders at the same distance
	}
	if a.near.up != b.near.up {
		return a.near.up < b.near.up // below the anchor before beside it
	}
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	if a.Tier != b.Tier {
		return a.Tier < b.Tier
	}
	if a.Place.Kind.Order() != b.Place.Kind.Order() {
		return a.Place.Kind.Order() < b.Place.Kind.Order()
	}
	return a.Place.Path < b.Place.Path
}

// bucket merges name tiers so history and context can reorder them; an exact
// name match still stands alone.
func bucket(tier int) int {
	switch tier {
	case TierExact:
		return 0
	case TierPrefix, TierContains:
		return 1
	case TierPath:
		return 2
	}
	return 3
}

// Frecency weights a use count by the age of its last use (zoxide-style).
func Frecency(s place.Stat, now int64) float64 {
	if s.Count <= 0 || s.Last <= 0 {
		return 0
	}
	age := time.Duration(now-s.Last) * time.Second
	switch {
	case age < time.Hour:
		return float64(s.Count) * 4
	case age < 24*time.Hour:
		return float64(s.Count) * 2
	case age < 7*24*time.Hour:
		return float64(s.Count) * 0.5
	}
	return float64(s.Count) * 0.25
}

// Rank returns the places matching words, best first.
func Rank(places []place.Place, words []string, opt Options) []Candidate {
	lw := make([]string, 0, len(words))
	for _, w := range words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			lw = append(lw, w)
		}
	}
	var anchor []string
	switch {
	case opt.Here != nil:
		anchor = components(opt.Here.Folder())
	case opt.Cwd != "":
		anchor = components(opt.Cwd)
	}
	out := make([]Candidate, 0, len(places))
	for _, p := range places {
		tier, ok := match(p, lw, opt.Fuzzy)
		if !ok {
			continue
		}
		f := Frecency(opt.Usage[p.Folder()], opt.Now)
		out = append(out, Candidate{Place: p, Tier: tier, Score: f, near: nearness(p, anchor, f > 0), pinned: opt.Pins[p.Path]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ba, bb := bucket(a.Tier), bucket(b.Tier); ba != bb {
			return ba < bb
		}
		return less(a, b)
	})
	return out
}

func match(p place.Place, words []string, fuzzy bool) (int, bool) {
	if len(words) == 0 {
		return TierExact, true
	}
	hay := strings.ToLower(p.Path)
	if inOrder(hay, words) {
		base := strings.ToLower(filepath.Base(p.Path))
		last := words[len(words)-1]
		switch {
		case base == last:
			return TierExact, true
		case strings.HasPrefix(base, last):
			return TierPrefix, true
		case strings.Contains(base, last):
			return TierContains, true
		}
		return TierPath, true
	}
	if fuzzy && fuzzyName(p, strings.Join(words, "")) {
		return TierFuzzy, true
	}
	return 0, false
}

// fuzzyName allows for skipped letters in a place's own name ("lmnfm" finds
// LumenFileManager), not in the folders above it: letters scattered over a
// long path match almost everything. Matches that sprawl are dropped too.
func fuzzyName(p place.Place, needle string) bool {
	name := strings.ToLower(p.Name)
	if len(needle) < 2 {
		return false
	}
	best := -1
	for i := 0; i < len(name); i++ {
		if name[i] != needle[0] || (i > 0 && isWord(name[i-1]) && !upperAt(p.Name, i)) {
			continue // start at the start of a word
		}
		j, k := i, 0
		for ; j < len(name) && k < len(needle); j++ {
			if name[j] == needle[k] {
				k++
			}
		}
		if k == len(needle) && (best < 0 || j-i < best) {
			best = j - i
		}
	}
	return best >= 0 && best <= 4*len(needle)
}

func isWord(c byte) bool { return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' }

func upperAt(s string, i int) bool { return i < len(s) && s[i] >= 'A' && s[i] <= 'Z' }

func inOrder(hay string, words []string) bool {
	i := 0
	for _, w := range words {
		j := strings.Index(hay[i:], w)
		if j < 0 {
			return false
		}
		i += j + len(w)
	}
	return true
}

// Recent keeps the visited candidates and orders them by last visit, newest
// first, keeping match quality only as a tie-break.
func Recent(cands []Candidate, usage place.Usage) []Candidate {
	out := cands[:0:0]
	for _, c := range cands {
		if usage[c.Place.Path].Last > 0 {
			out = append(out, c)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return usage[out[i].Place.Path].Last > usage[out[j].Place.Path].Last
	})
	return out
}
