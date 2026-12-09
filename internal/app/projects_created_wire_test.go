package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/project"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestTheProjectsFrameCarriesWhenEachProjectWasCreated(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewForTest(filepath.Join(dir, "aii.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a := New(&Config{SourcePath: filepath.Join(dir, "config.json")})
	a.store = st
	a.projects = project.NewManager(filepath.Join(dir, "projects"))

	p, err := a.projects.Create("Alpha", "", "operator", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.CreatedAt == "" {
		t.Fatal("a created project has no creation time in its manifest")
	}
	states, err := a.projectsState()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(states)
	if err != nil {
		t.Fatal(err)
	}
	var frame []map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatal(err)
	}
	if len(frame) != 1 || frame[0]["created"] != p.CreatedAt {
		t.Fatalf("the projects frame does not carry when Alpha was created (%s): %s", p.CreatedAt, raw)
	}
}
