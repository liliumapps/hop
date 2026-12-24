package launch

import (
	"errors"
	"strings"
	"testing"
)

func args(c Command) string { return strings.Join(c.Args, " ") }

func TestEditor(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	cases := []struct {
		setting, file string
		line          int
		want          string
		term          bool
	}{
		{"code", "/r/a b.go", 7, "code -g /r/a b.go:7", false},
		{"code", "", 0, "code /r", false},
		{"idea", "/r/x.java", 3, "idea --line 3 /r/x.java", false},
		{"nvim", "/r/x", 0, "nvim +1 /r/x", true},
		{"nvim", "", 0, "nvim /r", true},
		{"mycode --wait {file}:{line}", "/r/x", 5, "mycode --wait /r/x:5", false},
		{"mycode --goto {line} {file}", "", 0, "mycode /r", false},
		{"vim -u NONE +{line} {file}", "", 0, "vim -u NONE /r", true},
		{"emacsclient -n", "/r/x", 2, "emacsclient -n /r/x", false},
	}
	for _, c := range cases {
		got, err := Editor(c.setting, c.file, c.line, "/r")
		if err != nil || args(got) != c.want || got.Terminal != c.term {
			t.Errorf("Editor(%q, %q) = %q term=%v, %v; want %q term=%v", c.setting, c.file, args(got), got.Terminal, err, c.want, c.term)
		}
	}
	// Space-containing paths stay one argument.
	got, _ := Editor("code", "/r/a b.go", 1, "/r")
	if len(got.Args) != 3 || got.Args[2] != "/r/a b.go:1" {
		t.Errorf("args = %#v", got.Args)
	}
}

func TestEditorFallbacks(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "nvim")
	if got, _ := Editor("", "/r/x", 4, "/r"); args(got) != "nvim +4 /r/x" {
		t.Errorf("$EDITOR = %q", args(got))
	}
	t.Setenv("EDITOR", "")
	prev := lookPath
	t.Cleanup(func() { lookPath = prev })
	lookPath = func(n string) (string, error) {
		if n == "idea" {
			return "/bin/idea", nil
		}
		return "", errors.New("no")
	}
	if got, _ := Editor("", "/r/x", 4, "/r"); args(got) != "idea --line 4 /r/x" {
		t.Errorf("detected = %q", args(got))
	}
	lookPath = func(string) (string, error) { return "", errors.New("no") }
	if _, err := Editor("", "/r/x", 4, "/r"); err == nil {
		t.Error("expected an error with no editor")
	}
}

func TestOpenerAndHandoff(t *testing.T) {
	for setting, want := range map[string]string{
		"finder":             "open /r",
		"code":               "code /r",
		"yazi":               "yazi /r",
		"open -a Fork {dir}": "open -a Fork /r",
		"my-fm":              "my-fm /r",
	} {
		got, err := Opener(setting, "/r")
		if err != nil || args(got) != want {
			t.Errorf("Opener(%q) = %q, %v", setting, args(got), err)
		}
	}
	if got, _ := Opener("yazi", "/r"); !got.Terminal {
		t.Error("yazi runs in the terminal")
	}
	for setting, want := range map[string]string{
		"lazygit":              "lazygit -p /r",
		"tig":                  "tig",
		"fork":                 "open -a Fork /r",
		"lazygit -p {dir} log": "lazygit -p /r log",
	} {
		got, err := Handoff(setting, "/r")
		if err != nil || args(got) != want {
			t.Errorf("Handoff(%q) = %q, %v", setting, args(got), err)
		}
	}
}

func TestOpenFileAndReveal(t *testing.T) {
	for _, c := range []struct{ goos, open, reveal string }{
		{"darwin", "open /r/a b.md", "open -R /r/a b.md"},
		{"linux", "xdg-open /r/a b.md", "xdg-open /r"},
		{"windows", "explorer /r/a b.md", "explorer /select,/r/a b.md"},
	} {
		if got := args(openFile(c.goos, "/r/a b.md")); got != c.open {
			t.Errorf("%s: open %q", c.goos, got)
		}
		if got := args(reveal(c.goos, "/r/a b.md")); got != c.reveal {
			t.Errorf("%s: reveal %q", c.goos, got)
		}
	}
}
