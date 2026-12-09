package tools

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestN39R2AMoveRefusesAKeptPlaceThatCameUnderFilePathAfterTheSurvey(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "from")
	to := filepath.Join(base, "dst", "to")
	kept := filepath.Join(from, "kept")
	if err := os.MkdirAll(from, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "plain"), []byte("PLAIN"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := &WriteTool{deny: func(_ context.Context, p string) bool {
		return p == kept || filepath.Dir(p) == kept
	}}
	wt.window = func(at, _ string) {
		if at == "parents" {
			if err := os.WriteFile(kept, []byte("KEPT-R2-4"), 0o600); err != nil {
				t.Errorf("window: %v", err)
			}
		}
	}
	r, err := wt.Execute(context.Background(), map[string]any{"action": "move", "file_path": from, "to": to})
	_, atTo := os.Lstat(filepath.Join(to, "kept"))
	_, atFrom := os.Lstat(kept)
	carried := atTo == nil
	t.Logf("ROW R2-4 move | kept place carried to to=%v | kept place still at file_path=%v | error=%q output=%q go-error=%v", carried, atFrom == nil, r.Error, r.Output, err)
	if carried {
		t.Errorf("FAIL R2-4: the move carried a kept place that came under file_path after its survey")
	}
	if atFrom != nil {
		t.Errorf("FAIL R2-4: the kept place is not at file_path after the refusal: %v", atFrom)
	}
	if r.Error == "" {
		t.Errorf("FAIL R2-4: the move answered no refusal")
	}
}

func TestN39R2AMoveWithNothingKeptStillMoves(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "from")
	to := filepath.Join(base, "to")
	if err := os.MkdirAll(from, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "plain"), []byte("PLAIN"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := &WriteTool{deny: func(context.Context, string) bool { return false }}
	r, err := wt.Execute(context.Background(), map[string]any{"action": "move", "file_path": from, "to": to})
	t.Logf("ROW R2-4 plain-move | error=%q output=%q go-error=%v", r.Error, r.Output, err)
	if _, serr := os.Lstat(filepath.Join(to, "plain")); serr != nil || r.Error != "" {
		t.Errorf("FAIL R2-4 plain-move: %v %q", serr, r.Error)
	}
}
