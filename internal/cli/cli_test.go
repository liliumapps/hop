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
