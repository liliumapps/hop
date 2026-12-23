package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func loadText(t *testing.T, text string) Config {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	os.MkdirAll(filepath.Join(dir, "hop"), 0o755)
	os.WriteFile(filepath.Join(dir, "hop", "config.toml"), []byte(text), 0o644)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCommandSchema(t *testing.T) {
	c := loadText(t, `
[keys]
"git.fetch" = ["F", "ctrl+x"]
"review.mark-all" = ""
"git.push" = "enter"

[actions]
hide = ["agent.*"]

[[command]]
name = "Run Tests!"
run = "make test"

[[command]]
id = "my.deploy"
name = "Deploy"
run = "./deploy.sh"
on = "changes"
target = "repo"
when = { files = "deploy.sh", branch = ["main", "release/*"], dirty = false }

[[hook]]
on = "repo.fetched"
run = "true"
`)
	if len(c.Problems) != 1 || !strings.Contains(c.Problems[0], "git.push") {
		t.Errorf("problems = %v", c.Problems)
	}
	if !reflect.DeepEqual(c.Keys["git.fetch"], StringList{"F", "^x"}) {
		t.Errorf("keys = %v", c.Keys)
	}
	if ks, ok := c.Keys["review.mark-all"]; !ok || len(ks) != 0 {
		t.Errorf(`"" should unbind: %v %v`, ks, ok)
	}
	if _, ok := c.Keys["git.push"]; ok {
		t.Error("an unusable key keeps the default")
	}
	if len(c.Commands) != 2 || c.Commands[0].ID != "custom.run-tests" || c.Commands[0].Target != "repo" || c.Commands[0].Output != "status" {
		t.Fatalf("commands = %+v", c.Commands)
	}
	w := c.Commands[1].When
	if w == nil || len(w.Files) != 1 || len(w.Branch) != 2 || w.Dirty == nil || *w.Dirty {
		t.Errorf("when = %+v", w)
	}
	if len(c.Hooks) != 1 {
		t.Errorf("hooks = %v", c.Hooks)
	}
}

func TestCommandProblems(t *testing.T) {
	for want, body := range map[string]string{
		"needs run":                `name = "a"`,
		"needs a name":             `run = "a"`,
		"target = \"x\"":           "name = \"a\"\nrun = \"b\"\ntarget = \"x\"",
		"on = \"x\"":               "name = \"a\"\nrun = \"b\"\non = [\"x\"]",
		"is for hop's own actions": "name = \"a\"\nrun = \"b\"\nid = \"git.fetch\"",
		"only on the list":         "name = \"a\"\nrun = \"b\"\ntarget = \"each\"\non = \"files\"",
		"cannot be changed":        "name = \"a\"\nrun = \"b\"\nkey = \"enter\"",
		"is not a key":             "name = \"a\"\nrun = \"b\"\nkey = \"ctl+x\"",
		"control character":        "name = \"a\\u001b[2J\"\nrun = \"b\"",
		"unknown setting":          "name = \"a\"\nrun = \"b\"\nwhere = \"repo\"",
	} {
		c := loadText(t, "[[command]]\n"+body+"\n")
		if len(c.Problems) != 1 || !strings.Contains(c.Problems[0], want) {
			t.Errorf("%s: %v", want, c.Problems)
		}
	}
	c := loadText(t, "[[command]]\nname = \"a\"\nrun = \"b\"\n[[command]]\nname = \"A\"\nrun = \"b\"\n[[hook]]\non = \"x\"\nrun = \"y\"\n")
	if len(c.Problems) != 2 || len(c.Commands) != 1 || len(c.Hooks) != 0 {
		t.Errorf("duplicate id, bad event: %v", c.Problems)
	}
}

func TestUnknownIDs(t *testing.T) {
	c := loadText(t, "[keys]\n\"git.fech\" = \"F\"\n\"my.x\" = \"X\"\n\"view.todos\" = \"T\"\n[actions]\nhide = [\"agent.*\", \"nope.*\"]\n")
	got := strings.Join(c.UnknownIDs([]string{"my.x"}, false), "\n")
	if !strings.Contains(got, "git.fech") || !strings.Contains(got, "nope.*") || strings.Count(got, "\n") != 1 {
		t.Errorf("unknown = %s", got)
	}
	if got := c.UnknownIDs(nil, true); len(got) != 1 || !strings.Contains(got[0], "git.fech") {
		t.Errorf("with commands still to come: %v", got)
	}
}

func TestProjectCommandsAndTrust(t *testing.T) {
	dir, store := t.TempDir(), filepath.Join(t.TempDir(), "trust.json")
	file := filepath.Join(dir, RepoFile)
	os.WriteFile(file, []byte("[[command]]\nname = \"Deploy\"\nrun = \"x\"\n[[command]]\nid = \"git.fetch\"\nname = \"Sneaky\"\nrun = \"x\"\n[[command]]\nname = \"All\"\nrun = \"x\"\ntarget = \"each\"\n[[hook]]\non = \"repo.opened\"\nrun = \"x\"\n"), 0o644)
	rc := LoadRepoConfig(dir)
	if len(rc.Commands) != 1 || rc.Commands[0].ID != "project.deploy" {
		t.Fatalf("commands = %+v", rc.Commands)
	}
	if all := strings.Join(rc.Problems, "\n"); !strings.Contains(all, "hook") || !strings.Contains(all, "Sneaky") || !strings.Contains(all, "each") {
		t.Errorf("problems = %s", all)
	}
	tr := LoadTrust(store)
	if tr.Has(dir, rc) {
		t.Error("trusted before asking")
	}
	if err := tr.Add(dir, rc); err != nil {
		t.Fatal(err)
	}
	if !LoadTrust(store).Has(dir, rc) {
		t.Error("trust not saved")
	}
	os.WriteFile(file, []byte("[[command]]\nname = \"Deploy\"\nrun = \"evil\"\n"), 0o644)
	if LoadTrust(store).Has(dir, LoadRepoConfig(dir)) {
		t.Error("a changed file must be trusted again")
	}
	if LoadTrust(store).Has(t.TempDir(), rc) || LoadTrust(store).Has(dir, RepoConfig{}) {
		t.Error("trust is per folder, and never for a missing file")
	}
}

func TestSchemaDocumentsEverySetting(t *testing.T) {
	var s map[string]any
	if err := json.Unmarshal(Schema(), &s); err != nil {
		t.Fatal(err)
	}
	var walk func(s map[string]any, at string)
	walk = func(s map[string]any, at string) {
		if it, ok := s["items"].(map[string]any); ok {
			walk(it, at)
		}
		props, _ := s["properties"].(map[string]any)
		for name, p := range props {
			sub := strings.TrimPrefix(at+"."+name, ".")
			if p := p.(map[string]any); p["description"] == nil {
				t.Errorf("%s has no description", sub)
			}
			walk(p.(map[string]any), sub)
		}
	}
	walk(s, "")
	if props := s["properties"].(map[string]any); props["keys"] == nil || props["command"] == nil || props["hook"] == nil {
		t.Error("missing sections")
	}
}

// The examples in the template must work when someone uncomments them.
func TestTemplateExamples(t *testing.T) {
	i := strings.Index(Template, "# [keys]")
	var b strings.Builder
	for _, l := range strings.Split(Template[i:], "\n") {
		body := strings.TrimPrefix(strings.TrimPrefix(l, "#"), " ")
		if strings.HasPrefix(body, "[") || strings.Contains(body, " = ") && !strings.Contains(body, "hop") || strings.HasPrefix(body, "run  = '") {
			b.WriteString(body + "\n")
		}
	}
	if _, err := toml.Decode(b.String(), &Config{}); err != nil {
		t.Fatalf("%v\n%s", err, b.String())
	}
	c := loadText(t, b.String())
	if len(c.Problems) != 0 || len(c.UnknownIDs([]string{"custom.run-tests"}, false)) != 0 || len(c.Workspaces) != 2 || len(c.Commands) != 2 || len(c.Hooks) != 1 || len(c.Keys) != 3 {
		t.Errorf("problems = %v %v\n%s", c.Problems, c.UnknownIDs([]string{"custom.run-tests"}, false), b.String())
	}
}
