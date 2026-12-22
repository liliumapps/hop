package launch

import (
	"errors"
	"reflect"
	"testing"
)

func TestAgents(t *testing.T) {
	old := lookPath
	defer func() { lookPath = old }()
	lookPath = func(n string) (string, error) {
		if n == "claude" {
			return n, nil
		}
		return "", errors.New("no")
	}
	cs, err := Agents("")
	if err != nil || len(cs) != 2 {
		t.Fatalf("choices = %+v, %v", cs, err)
	}
	const prompt = "fix `x`; $(rm) \"now\""
	if got := cs[0].Command(prompt, "/r").Args; !reflect.DeepEqual(got, []string{"claude", "--continue", prompt}) {
		t.Errorf("args = %q", got)
	}
	cs, _ = Agents("aider --message {prompt}")
	if got := cs[0].Command("a b", "/r").Args; !reflect.DeepEqual(got, []string{"aider", "--message", "a b"}) {
		t.Errorf("custom args = %q", got)
	}
	if _, err := Agents("codex"); err == nil {
		t.Error("a missing agent should say so")
	}
}
