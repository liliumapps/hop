package session

import "testing"

func TestBackForward(t *testing.T) {
	dir := t.TempDir()
	s, _ := Load(dir, "1")
	for _, p := range []string{"a", "b", "c"} {
		s.Push(p)
	}
	if s.Push("c") {
		t.Error("re-visiting the current place must not push")
	}
	all := func(string) bool { return true }
	if p, _ := s.Move(-1, all); p != "b" {
		t.Errorf("back = %s", p)
	}
	if s.Push("b") {
		t.Error("landing after back must not push")
	}
	if p, _ := s.Move(-1, all); p != "a" {
		t.Errorf("back again = %s", p)
	}
	if _, ok := s.Move(-1, all); ok {
		t.Error("moved before the start")
	}
	if p, _ := s.Move(2, all); p != "c" {
		t.Errorf("forward 2 = %s", p)
	}
	s.Move(-2, all)
	s.Push("d") // a new visit drops the forward history
	if _, ok := s.Move(1, all); ok {
		t.Error("forward history should be gone")
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	r, _ := Load(dir, "1")
	if r.Current() != "d" || len(r.Stack) != 2 {
		t.Errorf("reloaded = %+v", r)
	}
	// Missing places are skipped.
	if p, _ := r.Move(-1, func(p string) bool { return p != "a" }); p != "" {
		t.Errorf("skipped to %q", p)
	}
}
