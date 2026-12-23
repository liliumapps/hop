package herdr

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoAt(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fake answers each command by its first two words and records the calls.
func fake(replies map[string]string) (c *Client, called *[]string) {
	var calls []string
	return &Client{run: func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		out := replies[strings.Join(args[:2], " ")]
		if strings.Contains(out, `"error"`) {
			return []byte(out), errors.New("exit status 1")
		}
		return []byte(out), nil
	}}, &calls
}

func TestAgentsInRepo(t *testing.T) {
	base := t.TempDir()
	repo, other := repoAt(t, filepath.Join(base, "a")), repoAt(t, filepath.Join(base, "b"))
	sub := filepath.Join(repo, "pkg")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	c, _ := fake(map[string]string{"agent list": `{"result":{"agents":[
		{"pane_id":"w1:p1","agent":"claude","agent_status":"working","cwd":"` + repo + `"},
		{"pane_id":"w2:p1","agent":"codex","agent_status":"idle","cwd":"` + other + `"},
		{"pane_id":"w1:p2","agent":"codex","agent_status":"blocked","cwd":"` + other + `","foreground_cwd":"` + sub + `"}]}}`})
	got, err := c.Agents(repo, "w1:p2")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got[0].Label() != "Codex (waiting for an answer)" || got[1].Label() != "Claude Code (working)" {
		t.Fatalf("labels: %q, %q", got[0].Label(), got[1].Label())
	}
}

func TestGo(t *testing.T) {
	base := t.TempDir()
	repo, other := repoAt(t, filepath.Join(base, "a")), repoAt(t, filepath.Join(base, "b"))
	panes := `{"result":{"panes":[{"pane_id":"w3:p1","workspace_id":"w3","cwd":"` + repo + `"}]}}`
	c, calls := fake(map[string]string{"pane list": panes, "workspace focus": `{"result":{}}`, "workspace create": `{"result":{}}`})
	if err := errors.Join(c.Go(repo), c.Go(other)); err != nil {
		t.Fatal(err)
	}
	want := "pane list|workspace focus w3|pane list|workspace create --cwd " + other + " --label b --focus"
	if got := strings.Join(*calls, "|"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestPromptErrors(t *testing.T) {
	c, _ := fake(map[string]string{"agent prompt": `{"error":{"code":"agent_blocked","message":"blocked"}}`})
	if err := c.Prompt("w1:p1", "hi"); err == nil || !strings.Contains(err.Error(), "waiting for an answer") {
		t.Fatalf("got %v", err)
	}
	c, _ = fake(map[string]string{"agent prompt": `{"error":{"code":"agent_not_found","message":"no such agent"}}`})
	if err := c.Prompt("w1:p1", "hi"); err == nil || err.Error() != "herdr: no such agent" {
		t.Fatalf("got %v", err)
	}
}

func TestOutsideHerdr(t *testing.T) {
	t.Setenv("HERDR_ENV", "")
	if _, ok := Current(); ok {
		t.Fatal("not in Herdr")
	}
}
