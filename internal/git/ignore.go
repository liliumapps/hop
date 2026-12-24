package git

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

var ignoreEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "?", `\?`, "[", `\[`)

// ignoreText writes a name so that .gitignore takes it literally.
func ignoreText(s string) string {
	s = ignoreEscaper.Replace(s)
	if t := strings.TrimRight(s, " "); t != s {
		s = t + strings.Repeat(`\ `, len(s)-len(t))
	}
	return s
}

// IgnorePatterns are the ways to ignore a file: the file itself, each folder
// it is in (nearest first), and every file of its type ("" when it has none).
func IgnorePatterns(file string) (self string, folders []string, kind string) {
	self = "/" + ignoreText(file)
	for d := path.Dir(file); d != "." && d != "/"; d = path.Dir(d) {
		folders = append(folders, "/"+ignoreText(d)+"/")
	}
	if ext := path.Ext(file); ext != "" && ext != path.Base(file) && ext != "." {
		kind = "*" + ignoreText(ext)
	}
	return self, folders, kind
}

// AddIgnore adds patterns to the .gitignore at the top of dir, leaving out
// those already there.
func AddIgnore(dir string, patterns []string) error {
	p := filepath.Join(dir, ".gitignore")
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	text, nl := string(b), "\n"
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
	}
	have := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	add := ""
	for _, x := range patterns {
		if !slices.Contains(have, x) {
			have = append(have, x)
			add += x + nl
		}
	}
	if add == "" {
		return nil
	}
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += nl
	}
	return os.WriteFile(p, []byte(text+add), 0o644)
}
