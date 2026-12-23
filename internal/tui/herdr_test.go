package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liliumapps/hop/internal/herdr"
	"github.com/liliumapps/hop/internal/review"
)

func TestSendToAgentRunningInHerdr(t *testing.T) {
	m, repo := reviewModel(t)
	dir := t.TempDir()
	reply, got := filepath.Join(dir, "reply"), filepath.Join(dir, "got")
	write(t, dir, "agents", `{"result":{"agents":[{"pane_id":"w1:p1","agent":"claude","agent_status":"working","cwd":"`+repo+`"}]}}`)
	bin := filepath.Join(dir, "herdr")
	script := "#!/bin/sh\nif [ \"$2\" = list ]; then cat '" + dir + "/agents'; exit; fi\nprintf '%s\\n' \"$@\" > '" + got + "'\ncat '" + reply + "'\ngrep -q error '" + reply + "' && exit 1\nexit 0\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HERDR_ENV", "1")
	t.Setenv("HERDR_BIN_PATH", bin)
	m.env.Herdr = herdr.Around()
	if err := m.rev.AddNote(review.Note{Repo: repo, Ref: "big.txt:3", Body: "code", Note: "use three"}); err != nil {
		t.Fatal(err)
	}

	write(t, dir, "reply", `{"error":{"code":"agent_blocked","message":"blocked"}}`)
	drive(m, m.sendToAgent())
	if s := screenText(m); !strings.Contains(s, "Claude Code (working)") {
		t.Fatalf("the running agent is not offered:\n%s", s)
	}
	press(m, "enter")
	if len(m.rev.Notes()) != 1 || strings.Contains(screenText(m), "Clear the") {
		t.Fatal("notes must stay when the agent refuses them")
	}

	write(t, dir, "reply", `{"result":{}}`)
	drive(m, m.sendToAgent())
	press(m, "enter")
	b, _ := os.ReadFile(got)
	if s := string(b); !strings.HasPrefix(s, "agent\nprompt\nw1:p1\n") || !strings.Contains(s, "use three") {
		t.Fatalf("sent %q", s)
	}
	if !strings.Contains(screenText(m), "Sent. Clear the 1 note you sent?") {
		t.Fatalf("no question about the notes:\n%s", screenText(m))
	}
	press(m, "y")
	if len(m.rev.Notes()) != 0 {
		t.Fatal("notes should be cleared")
	}
}
