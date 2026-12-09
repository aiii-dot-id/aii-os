package tools

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const (
	n39r4MovedBack      = "it was moved back to file_path, and nothing was moved"
	n39r4FoldersLeft    = "it was moved back to file_path, and nothing was moved, but folders this call made to hold to could not all be removed"
	n39r4BackFailed     = "moving it back to file_path failed, so it may still be at to"
	n39r4NotTried       = "what lies at to is no longer what this call moved there, so it was not moved back, and where it is now is not known"
	n39r4SurveyFailed   = "file_path could not be surveyed again after the move"
	n39r4ChangedAfterIt = "file_path changed after it was surveyed: "
)

func n39r4NoPath(t *testing.T, row, answer, base string) {
	t.Helper()
	for _, p := range []string{base, os.TempDir(), filepath.Clean(os.TempDir())} {
		if p != "" && strings.Contains(answer, p) {
			t.Errorf("FAIL %s: the answer names an absolute path (%s): %q", row, p, answer)
			return
		}
	}
}

func TestN39R4AMoveNotMovedBackDoesNotSayItMayBeLeftAtTo(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "from")
	to := filepath.Join(base, "dst", "to")
	away := filepath.Join(base, "away")
	if err := os.MkdirAll(from, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "plain"), []byte("PLAIN"), 0o644); err != nil {
		t.Fatal(err)
	}
	keptAtFrom := filepath.Join(from, "kept")
	wt := &WriteTool{deny: func(_ context.Context, p string) bool { return p == keptAtFrom }}
	calls := 0
	wt.rename = func(oldpath, newpath string) error {
		calls++
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if calls == 1 {

			if err := os.Rename(to, away); err != nil {
				t.Errorf("seam: %v", err)
			}
			if err := os.MkdirAll(to, 0o755); err != nil {
				t.Errorf("seam: %v", err)
			}
			if err := os.WriteFile(filepath.Join(to, "kept"), []byte("NOT-WHAT-WAS-MOVED"), 0o600); err != nil {
				t.Errorf("seam: %v", err)
			}
		}
		return nil
	}
	r, err := wt.Execute(context.Background(), map[string]any{"action": "move", "file_path": from, "to": to})
	_, atAway := os.Lstat(filepath.Join(away, "plain"))
	_, atFrom := os.Lstat(filepath.Join(from, "plain"))
	t.Logf("ROW R4-1 post-rename-not-tried | renames tried=%d | moved tree at away=%v | at file_path=%v | error=%q output=%q go-error=%v", calls, atAway == nil, atFrom == nil, r.Error, r.Output, err)
	if strings.Contains(r.Error, "may be left at to") {
		t.Errorf("FAIL R4-1: the answer says it may be left at to, but what lies at to is not what was moved: %q", r.Error)
	}
	if !strings.HasSuffix(r.Error, "; "+n39r4NotTried) {
		t.Errorf("FAIL R4-1: the answer does not end with the not-tried outcome: %q", r.Error)
	}
	if calls != 1 {
		t.Errorf("FAIL R4-1: a rename back was tried (%d renames)", calls)
	}
	n39r4NoPath(t, "R4-1", r.Error, base)
}

func TestN39R4AKeptDestinationNotMovedBackDoesNotSayWhatIsLeft(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "from.txt")
	to := filepath.Join(base, "dst", "to.txt")
	away := filepath.Join(base, "away.txt")
	if err := os.WriteFile(from, []byte("MOVED"), 0o644); err != nil {
		t.Fatal(err)
	}
	renamed := false
	wt := &WriteTool{kept: func(_ context.Context, p string) error {
		if renamed && p == to {
			return errors.New("STAND-IN: the wall keeps this place")
		}
		return nil
	}}
	calls := 0
	wt.rename = func(oldpath, newpath string) error {
		calls++
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if calls == 1 {
			renamed = true
			if err := os.Rename(to, away); err != nil {
				t.Errorf("seam: %v", err)
			}
			if err := os.WriteFile(to, []byte("NOT-WHAT-WAS-MOVED"), 0o600); err != nil {
				t.Errorf("seam: %v", err)
			}
		}
		return nil
	}
	r, err := wt.Execute(context.Background(), map[string]any{"action": "move", "file_path": from, "to": to})
	_, atAway := os.Lstat(away)
	t.Logf("ROW R4-1' kept-destination-not-tried | renames tried=%d | moved file at away=%v | error=%q output=%q go-error=%v", calls, atAway == nil, r.Error, r.Output, err)
	if !strings.HasPrefix(r.Error, "access denied: to STAND-IN: the wall keeps this place; ") {
		t.Errorf("FAIL R4-1': the answer lost the wall's reason: %q", r.Error)
	}
	if !strings.HasSuffix(r.Error, "; "+n39r4NotTried) {
		t.Errorf("FAIL R4-1': the answer does not end with the not-tried outcome: %q", r.Error)
	}
	if strings.Contains(r.Error, "may be left") {
		t.Errorf("FAIL R4-1': the answer says something may be left, but what lies at to is not what was moved: %q", r.Error)
	}
	n39r4NoPath(t, "R4-1'", r.Error, base)
}

func TestN39R4ASurveyThatFailedAfterTheMoveCarriesNoSystemDetail(t *testing.T) {
	log := logsink.CaptureForTest(t)
	base := t.TempDir()
	from := filepath.Join(base, "from")
	to := filepath.Join(base, "dst", "to")
	if err := os.MkdirAll(from, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(from, "plain"), []byte("PLAIN"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wt := &WriteTool{deny: func(context.Context, string) bool { return false }}
	calls := 0
	wt.rename = func(oldpath, newpath string) error {
		calls++
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if calls == 1 {
			cancel()
		}
		return nil
	}
	r, err := wt.Execute(ctx, map[string]any{"action": "move", "file_path": from, "to": to})
	serr := context.Canceled.Error()
	_, atFrom := os.Lstat(filepath.Join(from, "plain"))
	t.Logf("ROW R4-2 survey-failed | renames tried=%d | back at file_path=%v | error=%q output=%q go-error=%v | log holds %q=%v", calls, atFrom == nil, r.Error, r.Output, err, serr, log.Contains(serr))
	if strings.Contains(r.Error, serr) || strings.Contains(r.Error, "(") {
		t.Errorf("FAIL R4-2: the answer carries the system's error: %q", r.Error)
	}
	if r.Error != n39r4SurveyFailed+"; "+n39r4MovedBack {
		t.Errorf("FAIL R4-2: the answer is not the survey-failed reason and the moved-back outcome: %q", r.Error)
	}
	if !log.Contains(serr) {
		t.Errorf("FAIL R4-2: the tool's log does not carry the survey's error %q; log:\n%s", serr, log.String())
	}
}

func TestN39R4ARenameBackThatFailedNamesNoAbsolutePath(t *testing.T) {
	log := logsink.CaptureForTest(t)
	r, _, to, _ := n39r3Move(t, func(calls int, oldpath, newpath string) error {
		if calls == 2 {
			return errors.New("STAND-IN: the rename back failed")
		}
		return os.Rename(oldpath, newpath)
	})
	base := filepath.Dir(filepath.Dir(to))
	t.Logf("ROW R4-3a rename-back-fails | error=%q output=%q | log holds the rename's error=%v", r.Error, r.Output, log.Contains("STAND-IN: the rename back failed"))
	n39r4NoPath(t, "R4-3a", r.Error, base)
	if !strings.HasPrefix(r.Error, n39r4ChangedAfterIt) || !strings.HasSuffix(r.Error, "; "+n39r4BackFailed) || strings.Count(r.Error, "; ") != 1 {
		t.Errorf("FAIL R4-3a: the answer is not one reason and outcome (a): %q", r.Error)
	}
	if strings.Contains(r.Error, "STAND-IN") {
		t.Errorf("FAIL R4-3a: the answer carries the rename's own error: %q", r.Error)
	}
}

func TestN39R4AFolderLeftAfterTheMoveBackNamesNoAbsolutePath(t *testing.T) {
	r, _, to, kept := n39r3Move(t, func(calls int, oldpath, newpath string) error {
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		if calls == 2 {
			if err := os.WriteFile(filepath.Join(filepath.Dir(oldpath), "STRANGER"), []byte("not made by the call"), 0o644); err != nil {
				t.Errorf("seam: %v", err)
			}
		}
		return nil
	})
	base := filepath.Dir(filepath.Dir(to))
	_, atFrom := os.Lstat(kept)
	t.Logf("ROW R4-3b folder-left | kept place at file_path=%v | error=%q output=%q", atFrom == nil, r.Error, r.Output)
	n39r4NoPath(t, "R4-3b", r.Error, base)
	if !strings.HasPrefix(r.Error, n39r4ChangedAfterIt) || !strings.HasSuffix(r.Error, "; "+n39r4FoldersLeft) || strings.Count(r.Error, "; ") != 1 {
		t.Errorf("FAIL R4-3b: the answer is not one reason and outcome (b): %q", r.Error)
	}
}

func TestN39R4AMoveBackThatWorkedSaysSo(t *testing.T) {
	r, _, to, kept := n39r3Move(t, nil)
	_, atFrom := os.Lstat(kept)
	_, dstLeft := os.Lstat(filepath.Dir(to))
	t.Logf("ROW R4-4c both-succeed | kept place at file_path=%v | folder left=%v | error=%q output=%q", atFrom == nil, dstLeft == nil, r.Error, r.Output)
	if !strings.HasPrefix(r.Error, n39r4ChangedAfterIt) || !strings.HasSuffix(r.Error, "; "+n39r4MovedBack) || strings.Count(r.Error, "; ") != 1 {
		t.Errorf("FAIL R4-4c: the answer is not one reason and outcome (c): %q", r.Error)
	}
	if atFrom != nil || dstLeft == nil {
		t.Errorf("FAIL R4-4c: not moved back (%v) or the folder is left (%v)", atFrom, dstLeft)
	}
}

func TestN39R4AKeptDestinationMovedBackSaysWhereTheFileIs(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "from.txt")
	to := filepath.Join(base, "dst", "to.txt")
	if err := os.WriteFile(from, []byte("MOVED"), 0o644); err != nil {
		t.Fatal(err)
	}
	renamed := false
	wt := &WriteTool{kept: func(_ context.Context, p string) error {
		if renamed && p == to {
			return errors.New("STAND-IN: the wall keeps this place")
		}
		return nil
	}}
	calls := 0
	wt.rename = func(oldpath, newpath string) error {
		calls++
		if err := os.Rename(oldpath, newpath); err != nil {
			return err
		}
		renamed = true
		return nil
	}
	r, err := wt.Execute(context.Background(), map[string]any{"action": "move", "file_path": from, "to": to})
	_, atFrom := os.Lstat(from)
	_, dstLeft := os.Lstat(filepath.Dir(to))
	t.Logf("ROW R4-4c' kept-destination-moved-back | renames tried=%d | at file_path=%v | folder left=%v | refused=%v reason=%q | error=%q output=%q go-error=%v", calls, atFrom == nil, dstLeft == nil, r.Refused, r.ReasonCode, r.Error, r.Output, err)
	if r.Error != "access denied: to STAND-IN: the wall keeps this place; "+n39r4MovedBack {
		t.Errorf("FAIL R4-4c': the answer is not the wall's reason and outcome (c): %q", r.Error)
	}
	if !r.Refused || r.ReasonCode != ReasonPathRefused {
		t.Errorf("FAIL R4-4c': the answer is no longer the wall's typed refusal: refused=%v reason=%q", r.Refused, r.ReasonCode)
	}
	if calls != 2 || atFrom != nil || dstLeft == nil {
		t.Errorf("FAIL R4-4c': renames=%d, at file_path=%v, folder left=%v", calls, atFrom, dstLeft)
	}
	n39r4NoPath(t, "R4-4c'", r.Error, base)
}
