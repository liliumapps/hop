package rank

import (
	"strings"
	"testing"

	"github.com/liliumapps/hop/internal/place"
)

var places = []place.Place{
	{Path: "/w/lumen", Name: "lumen", Kind: place.Group},
	{Path: "/w/lumen/LumenDesktop", Name: "LumenDesktop", Kind: place.Repo},
	{Path: "/w/lumen/LumenFileManager", Name: "LumenFileManager", Kind: place.Repo},
	{Path: "/w/kit", Name: "kit", Kind: place.Repo},
	{Path: "/w/kit/android", Name: "kit/android", Kind: place.Unit, Parent: "/w/kit"},
	{Path: "/x/desk", Name: "desk", Kind: place.Repo},
}

func first(t *testing.T, words []string, opt Options) string {
	t.Helper()
	c := Rank(places, words, opt)
	if len(c) == 0 {
		t.Fatalf("no match for %v", words)
	}
	return c[0].Place.Path
}

func TestRank(t *testing.T) {
	const now = 1_000_000
	if got := first(t, []string{"lum", "desk"}, Options{Now: now}); got != "/w/lumen/LumenDesktop" {
		t.Errorf("lum desk → %s", got)
	}
	if got := first(t, []string{"desk"}, Options{Now: now}); got != "/x/desk" {
		t.Errorf("exact name should win: %s", got)
	}
	if got := first(t, []string{"kit", "andr"}, Options{Now: now}); got != "/w/kit/android" {
		t.Errorf("unit → %s", got)
	}
	// Frecency breaks ties within a tier.
	u := place.Usage{"/w/lumen/LumenFileManager": {Count: 5, Last: now - 10}}
	if got := first(t, []string{"lumen"}, Options{Now: now, Usage: u}); got != "/w/lumen" {
		t.Errorf("exact group name still wins: %s", got)
	}
	if got := first(t, []string{"lu"}, Options{Now: now, Usage: u}); got != "/w/lumen/LumenFileManager" {
		t.Errorf("frecent prefix match: %s", got)
	}
	if c := Rank(places, []string{"lfm"}, Options{Now: now}); len(c) != 0 {
		t.Errorf("subsequence must be opt-in, got %d", len(c))
	}
	if got := first(t, []string{"lfm"}, Options{Now: now, Fuzzy: true}); got != "/w/lumen/LumenFileManager" {
		t.Errorf("fuzzy → %s", got)
	}
}

func paths(c []Candidate) string {
	var out []string
	for _, x := range c {
		out = append(out, x.Place.Path)
	}
	return strings.Join(out, " ")
}

var ws = []place.Place{
	{Path: "/w/ws", Name: "ws", Kind: place.Group},
	{Path: "/w/ws/Payments", Name: "Payments", Kind: place.Group, Parent: "/w/ws"},
	{Path: "/w/ws/Payments/src", Name: "src", Kind: place.Group, Parent: "/w/ws/Payments"},
	{Path: "/w/ws/Payments/src/A", Name: "A", Kind: place.Repo, Parent: "/w/ws/Payments/src"},
	{Path: "/w/ws/Payments/src/A/pkg", Name: "A/pkg", Kind: place.Unit, Parent: "/w/ws/Payments/src/A"},
	{Path: "/w/ws/Payments/src/B", Name: "B", Kind: place.Repo, Parent: "/w/ws/Payments/src"},
	{Path: "/w/ws/Other", Name: "Other", Kind: place.Group, Parent: "/w/ws"},
	{Path: "/w/ws/Other/src", Name: "src", Kind: place.Group, Parent: "/w/ws/Other"},
	{Path: "/w/ws/Other/src/C", Name: "C", Kind: place.Repo, Parent: "/w/ws/Other/src"},
	{Path: "/far/visited", Name: "visited", Kind: place.Repo},
	{Path: "/far/other", Name: "other", Kind: place.Repo},
}

func TestNearWorkspaceRoot(t *testing.T) {
	const now = 100_000_000
	u := place.Usage{"/far/visited": {Count: 50, Last: now}}
	// Standing in a workspace root (no Here: only the directory is known).
	got := paths(Rank(ws, nil, Options{Now: now, Usage: u, Cwd: "/w/ws/Payments"}))
	want := "/w/ws/Payments /w/ws/Payments/src /w/ws /w/ws/Payments/src/A /w/ws/Payments/src/B /w/ws/Other " +
		"/far/visited /w/ws/Other/src /w/ws/Payments/src/A/pkg /w/ws/Other/src/C /far/other"
	if got != want {
		t.Errorf("order:\n got %s\nwant %s", got, want)
	}
}

func TestNearSiblingRepo(t *testing.T) {
	const now = 100_000_000
	u := place.Usage{"/far/visited": {Count: 50, Last: now}}
	here := ws[3] // src/A
	got := paths(Rank(ws, nil, Options{Now: now, Usage: u, Here: &here, Cwd: "/w/ws/Payments/src/A/deep"}))
	want := "/w/ws/Payments/src/A /w/ws/Payments/src /w/ws/Payments/src/A/pkg /w/ws/Payments/src/B " +
		"/w/ws/Payments /far/visited /w/ws /w/ws/Other /w/ws/Other/src /w/ws/Other/src/C /far/other"
	if got != want {
		t.Errorf("order:\n got %s\nwant %s", got, want)
	}
	// With a query, nearness still orders equally good matches.
	if c := Rank(ws, []string{"src"}, Options{Now: now, Here: &here}); c[0].Place.Path != "/w/ws/Payments/src" {
		t.Errorf("nearest src should win, got %s", c[0].Place.Path)
	}
	// History breaks ties inside the name bucket when nothing is near.
	if c := Rank(places, []string{"lumen", "e"}, Options{Now: now, Usage: place.Usage{"/w/lumen/LumenFileManager": {Count: 3, Last: now}}}); c[0].Place.Path != "/w/lumen/LumenFileManager" {
		t.Errorf("history should win: %s", c[0].Place.Path)
	}
}

func TestRecent(t *testing.T) {
	u := place.Usage{"/w/kit": {Count: 1, Last: 5}, "/x/desk": {Count: 9, Last: 9}}
	got := Recent(Rank(places, nil, Options{Usage: u}), u)
	if len(got) != 2 || got[0].Place.Path != "/x/desk" || got[1].Place.Path != "/w/kit" {
		t.Errorf("recent = %+v", got)
	}
}
