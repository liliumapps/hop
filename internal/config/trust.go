package config

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/liliumapps/hop/internal/place"
)

// RepoFile is a project's own settings file, in the project's folder.
const RepoFile = ".hop.toml"

// Trust remembers which .hop.toml files may run commands. It keeps a hash of
// the contents, so a changed file has to be trusted again.
type Trust struct {
	path  string
	files map[string]string // file path -> hash of its contents
}

// LoadTrust reads the trusted files; an unreadable file trusts nothing. An
// empty path keeps them in memory only.
func LoadTrust(path string) *Trust {
	t := &Trust{path: path, files: map[string]string{}}
	if b, err := os.ReadFile(path); err == nil {
		if json.Unmarshal(b, &t.files) != nil || t.files == nil {
			t.files = map[string]string{}
		}
	}
	return t
}

// Has reports whether dir's file is trusted with these contents.
func (t *Trust) Has(dir string, rc RepoConfig) bool {
	return rc.Hash != "" && t.files[filepath.Join(dir, RepoFile)] == rc.Hash
}

// Add trusts dir's file as it was read into rc.
func (t *Trust) Add(dir string, rc RepoConfig) error {
	t.files[filepath.Join(dir, RepoFile)] = rc.Hash
	if t.path == "" {
		return nil
	}
	b, err := json.MarshalIndent(t.files, "", " ")
	if err != nil {
		return err
	}
	return place.WriteFileAtomic(t.path, b)
}
