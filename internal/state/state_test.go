package state

import (
	"path/filepath"
	"testing"
)

func TestStoreSaveLoadAndPrune(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")

	// Missing file loads cleanly as empty store.
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load missing: %v", err)
	}
	if s.Version != Version || len(s.Projects) != 0 {
		t.Fatalf("unexpected initial store: %+v", s)
	}

	s.Global.DiffLayout = "split"
	s.Global.FullContext = true
	s.Global.PreviewWrap = BoolPtr(true)
	s.Global.HideSidebar = false

	p := s.EnsureProject("/work/hop")
	p.ActiveView = "files"
	p.TopBar = []string{"changes", "files", "docs"}
	p.FilesView = "docs"
	p.ShowIgnored = BoolPtr(true)
	p.SetExpanded(map[string]bool{"internal/tui": true, "internal": true})
	p.SelectedFile = "README.md"
	p.ChangesPreview = true
	p.TouchRecent("a.go")
	p.TouchRecent("b.go")
	p.TouchRecent("a.go")
	p.SavePos("README.md", 12, 5, true)

	s.SetStart("/work", Start{Scopes: []string{"/work"}, Selected: "/work/hop", Repo: "/work/hop", View: "files"})

	if err := s.Save(path); err != nil {
		t.Fatalf("Save: %v", err)
	}

	loaded, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Global.DiffLayout != "split" || !loaded.Global.FullContext || loaded.Global.PreviewWrap == nil || !*loaded.Global.PreviewWrap {
		t.Errorf("global = %+v", loaded.Global)
	}
	lp := loaded.Project("/work/hop")
	if lp == nil || lp.ActiveView != "files" || len(lp.TopBar) != 3 || lp.FilesView != "docs" || lp.ShowIgnored == nil || !*lp.ShowIgnored || !lp.ChangesPreview {
		t.Fatalf("project = %+v", lp)
	}
	if len(lp.RecentFiles) != 2 || lp.RecentFiles[0] != "a.go" || lp.RecentFiles[1] != "b.go" {
		t.Errorf("recent = %v", lp.RecentFiles)
	}
	if len(lp.Expanded) != 2 || lp.Expanded[0] != "internal" || lp.Expanded[1] != "internal/tui" {
		t.Errorf("expanded = %v", lp.Expanded)
	}
	pos := lp.Pos("README.md")
	if pos == nil || pos.Row != 12 || pos.Scroll != 5 || !pos.Raw {
		t.Errorf("pos = %+v", pos)
	}
	st := loaded.Start("/work")
	if st == nil || st.Selected != "/work/hop" || st.View != "files" {
		t.Errorf("start = %+v", st)
	}

	loaded.Reset()
	if loaded.Global.DiffLayout != "" || len(loaded.Projects) != 0 || len(loaded.Starts) != 0 {
		t.Errorf("Reset did not clear store: %+v", loaded)
	}
}
