package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Trash moves dir to the system trash. It never deletes for good: without a
// trash program it fails.
func Trash(dir string) error {
	if err := trashable(dir); err != nil {
		return err
	}
	args, err := trashCommand(dir)
	if err != nil {
		return err
	}
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		if s := strings.TrimSpace(string(out)); s != "" {
			return errors.New(s)
		}
		return err
	}
	if _, err := os.Lstat(dir); err == nil {
		return fmt.Errorf("%s is still there", dir)
	}
	return nil
}

// trashable refuses the root, the home folder, and the folders above it.
func trashable(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return fmt.Errorf("not a full path: %s", dir)
	}
	if filepath.Dir(dir) == dir {
		return errors.New("refusing to delete the root folder")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	homes := []string{filepath.Clean(home)}
	if r, err := filepath.EvalSymlinks(home); err == nil {
		homes = append(homes, r)
	}
	for _, h := range homes {
		if h == dir || strings.HasPrefix(h, dir+string(filepath.Separator)) {
			return errors.New("refusing to delete the home folder")
		}
	}
	return nil
}

func trashCommand(dir string) ([]string, error) {
	if runtime.GOOS == "darwin" {
		const trash = "/usr/bin/trash" // macOS 15 and later
		if _, err := os.Stat(trash); err == nil {
			return []string{trash, dir}, nil
		}
		return []string{
			"osascript", "-e", "on run argv",
			"-e", `tell application "Finder" to delete (POSIX file (item 1 of argv) as alias)`,
			"-e", "end run", dir,
		}, nil
	}
	if _, err := exec.LookPath("gio"); err == nil {
		return []string{"gio", "trash", "--", dir}, nil
	}
	if _, err := exec.LookPath("trash-put"); err == nil {
		return []string{"trash-put", "--", dir}, nil
	}
	return nil, errors.New("no trash program found (install gio or trash-cli)")
}
