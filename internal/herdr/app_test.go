package herdr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeApp(replies map[string]string) (a *App, called *[]string) {
	var calls []string
	return &App{run: func(prog string, args ...string) ([]byte, error) {
		line := prog + " " + strings.Join(args, " ")
		if args[0] == "do" {
			calls = append(calls, line)
		}
		for k, v := range replies {
			if strings.HasPrefix(line, k) {
				if strings.Contains(v, `"error"`) {
					return []byte(v), errors.New("exit status 1")
				}
				return []byte(v), nil
			}
		}
		return []byte(`{"ok":true}`), nil
	}}, &calls
}

func TestAppAgentsUseTheAgentsOwnFolder(t *testing.T) {
	base := t.TempDir()
	repo, other := repoAt(t, filepath.Join(base, "a")), repoAt(t, filepath.Join(base, "b"))
	a, _ := fakeApp(map[string]string{
		"hc ls": `{"terminals":[
			{"address":"t1","agent":"claude-code","cwd":"` + other + `","status":"working"},
			{"address":"t2","agent":"codex","cwd":"` + repo + `","status":"idle"},
			{"address":"t3","agent":"zsh","cwd":"` + repo + `"}]}`,
		"hc get t1": `{"cwd":"` + other + `","foreground":{"cwd":"` + repo + `"}}`,
		"hc get t2": `{"cwd":"` + repo + `","foreground":null}`,
	})
	got, err := a.Agents(repo, "t2")
	if err != nil || len(got) != 2 || got[0].ID != "t2" || got[1].Label() != "Claude Code (working)" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestAppGo(t *testing.T) {
	base := t.TempDir()
	repo, other := repoAt(t, filepath.Join(base, "a")), repoAt(t, filepath.Join(base, "b"))
	a, calls := fakeApp(map[string]string{
		"hc ls": `{"terminals":[{"address":"t1","cwd":"` + repo + `"}]}`,
		"herdr-app ls": `{"spaces":[
			{"id":"far","machine":"box","tabs":[{"id":"x","terminals":[{"terminal":"t1"}]}]},
			{"id":"s1","machine":null,"tabs":[{"id":"b1","terminals":[{"terminal":"t1"}]}]}]}`,
	})
	if err := errors.Join(a.Go(repo), a.Go(other)); err != nil {
		t.Fatal(err)
	}
	want := "herdr-app do space.select --id s1|herdr-app do tab.select --id b1|herdr-app do space.new --folder " + other
	if got := strings.Join(*calls, "|"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestAppPromptBlocked(t *testing.T) {
	a, _ := fakeApp(map[string]string{"hc send": `{"error":{"kind":"blocked","message":"it is asking"}}`})
	if err := a.Prompt("t1", "hi"); !errors.Is(err, errBlocked) {
		t.Fatalf("got %v", err)
	}
	a, _ = fakeApp(map[string]string{"hc send": `{"error":{"kind":"not_found","message":"no terminal"}}`})
	if err := a.Prompt("t1", "hi"); err == nil || err.Error() != "herdr: no terminal" {
		t.Fatalf("got %v", err)
	}
}

func TestWriteMods(t *testing.T) {
	home := t.TempDir()
	wrote, err := WriteMods(home, `/opt/my "bin"/hop`)
	if err != nil || len(wrote) != 5 {
		t.Fatalf("wrote %v, %v", wrote, err)
	}
	b, err := os.ReadFile(filepath.Join(home, "mods", "hop-review-tab", "main.js"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`const HOP = "/opt/my \"bin\"/hop";`, `const PLACE = "tab";`, `"start", "review"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("main.js lacks %s", want)
		}
	}
}
