package launch

import (
	"path/filepath"
	"testing"
)

func TestTrashable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{"/", "", "repo", home, filepath.Dir(home), home + "/a/../.."} {
		if trashable(dir) == nil {
			t.Errorf("%q must be refused", dir)
		}
	}
	for _, dir := range []string{home + "/repo", home + "-other"} {
		if err := trashable(dir); err != nil {
			t.Errorf("%q: %v", dir, err)
		}
	}
}
