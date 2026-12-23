package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/liliumapps/hop/internal/place"
)

func TestLearnFindsReposOutsideTheScannedFolders(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "team", "api", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := &state{ix: place.NewIndex(nil, 1, nil)}
	if ok, err := s.learn(dir); !ok || err != nil {
		t.Fatalf("learn = %v, %v", ok, err)
	}
	ix, err := place.LoadIndex(indexPath())
	if err != nil {
		t.Fatal(err)
	}
	rs := ix.ReposUnder(dir)
	if len(rs) != 1 || rs[0].Name != "api" || !rs[0].Learned {
		t.Errorf("saved %+v", rs)
	}
	if ok, _ := s.learn(t.TempDir()); ok {
		t.Error("an empty folder holds no repos")
	}
	if ok, _ := s.learn(os.Getenv("HOME")); ok {
		t.Error("the home folder must not be searched")
	}
}

func TestRefresh(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	for _, v := range []string{"XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(v, "")
	}
	repo := func(p string) string {
		t.Helper()
		d := filepath.Join(home, p)
		if err := os.MkdirAll(filepath.Join(d, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		return d
	}
	run := func(args ...string) *place.Index {
		t.Helper()
		if err := refresh(args); err != nil {
			t.Fatal(err)
		}
		ix, err := place.LoadIndex(indexPath())
		if err != nil {
			t.Fatal(err)
		}
		return ix
	}
	has := func(ix *place.Index, p string) bool { _, ok := ix.Get(p); return ok }

	a, b := repo("code/ws/a"), repo("code/ws/b")
	ix := run()
	if g, _ := ix.Get(home + "/code/ws"); g.Kind != place.Group || !has(ix, a) || !has(ix, b) {
		t.Fatalf("index = %+v", ix.Places)
	}

	// One folder: what is new or gone there, and nothing elsewhere.
	other := repo("code/other")
	c := repo("code/ws/c")
	os.RemoveAll(b)
	ix = run(home + "/code/ws")
	if !has(ix, a) || has(ix, b) || !has(ix, c) || has(ix, other) {
		t.Errorf("after ws: %+v", ix.Places)
	}
	// A folder that is gone.
	os.RemoveAll(home + "/code/ws")
	if ix = run(home + "/code/ws"); len(ix.Places) != 0 {
		t.Errorf("after delete: %+v", ix.Places)
	}
	// A folder outside the scanned ones stays known.
	far := repo("elsewhere/team/api")
	run(filepath.Join(home, "elsewhere"))
	if ix = run(); !has(ix, far) || !has(ix, other) {
		t.Errorf("after elsewhere: %+v", ix.Places)
	}
	if err := refresh([]string{home}); err == nil {
		t.Error("the home folder is too big")
	}

	// New settings apply without being told.
	if err := os.MkdirAll(home+"/.config/hop", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(home+"/.config/hop/config.toml", []byte("hide = [\"~/code\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := load()
	if err != nil || s.ix.Scanned != 0 || has(s.ix, other) {
		t.Errorf("settings changed: scanned %d, %+v, %v", s.ix.Scanned, s.ix.Places, err)
	}
}
