package updates

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

// Exercise normal startup, the signed in-app update, and its healthy
// boot. Only the fixture release may replace the fixture executable.
func TestLegacyRollbackFilesSurviveAnInAppUpdate(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(t.TempDir(), "aii")
	writeFile(t, filepath.Dir(exe), "aii", "installed image")
	writeFile(t, dir, previousFile, "previous image from earlier release")
	if err := writeRecord(filepath.Join(dir, pendingFile), updatePending{Attempts: 1}); err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(filepath.Join(dir, pendingFile))
	if err != nil {
		t.Fatal(err)
	}
	log := logsink.CaptureForTest(t)
	if got := checkRollbackAt(dir, exe); got != "" {
		bytes, _ := os.ReadFile(exe)
		t.Fatalf("startup restored the legacy image: %q; returned %s", bytes, got)
	}
	assertApplyFile(t, exe, "installed image")
	if rollbackArmedAt(dir, exe) || unretiredSwap(dir) {
		t.Fatal("retired rollback is still armed or blocks the updater")
	}
	var kept string
	for _, phase := range []string{"before update", "after healthy boot"} {
		if phase == "after healthy boot" {
			c, hits := applyOwnerFixture(t, dir)
			if err := c.applyTo(t.Context(), exe); err != nil {
				t.Fatalf("signed update: %v", err)
			}
			if hits.Load() == 0 {
				t.Fatal("fixture release was never fetched")
			}
			assertApplyFile(t, exe, "new binary")
			if rolled := checkRollbackAt(dir, exe); rolled != "" {
				t.Fatalf("first normal boot rolled back: %s", rolled)
			}
			writeBootMarkerAt(dir, exe)
			if rolled := checkRollbackAt(dir, exe); rolled != "" {
				t.Fatalf("healthy boot rolled back: %s", rolled)
			}
			assertApplyFile(t, exe, "new binary")
		}
		dirs, err := filepath.Glob(filepath.Join(dir, "retired-update-*"))
		if err != nil || len(dirs) != 1 {
			t.Fatalf("%s: expected one retained pair; found %d: %v", phase, len(dirs), err)
		}
		if kept != "" && kept != dirs[0] {
			t.Fatalf("healthy boot moved historical files a second time")
		}
		kept = dirs[0]
		for name, want := range map[string]string{previousFile: "previous image from earlier release", pendingFile: string(record)} {
			assertApplyFile(t, filepath.Join(kept, name), want)
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				t.Fatalf("live name %s still present: %v", name, err)
			}
		}
	}
	if strings.Count(log.String(), "Earlier updater files were set aside") != 1 || !strings.Contains(log.String(), filepath.Join(kept, previousFile)) || !strings.Contains(log.String(), filepath.Join(kept, pendingFile)) {
		t.Fatalf("one notice naming both preserved files was required: %s", log.String())
	}
}

func TestHealthyBootPreservesEitherLegacyFileAlone(t *testing.T) {
	for _, name := range []string{previousFile, pendingFile} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(t.TempDir(), "aii")
			writeFile(t, filepath.Dir(exe), "aii", "current")
			writeFile(t, dir, name, "preserve these bytes")
			writeBootMarkerAt(dir, exe)
			found, err := filepath.Glob(filepath.Join(dir, "retired-update-*", name))
			if err != nil || len(found) != 1 {
				t.Fatalf("healthy boot did not preserve %s: %v, %v", name, found, err)
			}
			assertApplyFile(t, found[0], "preserve these bytes")
			assertApplyFile(t, exe, "current")
			if unretiredSwap(dir) {
				t.Fatal("preserved legacy file still blocks an update")
			}
		})
	}
}

// A legacy record is never authority over the executable. Its matching
// installed-image hash still identifies a release that shipped aii alone.
func TestLegacyCompanionCompletionRequiresThisImageAndAHealthyBoot(t *testing.T) {
	for _, tc := range []struct {
		name            string
		matches, linked bool
	}{
		{"matching", true, false},
		{"replaced", false, false},
		{"linked", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(t.TempDir(), "aii")
			writeFile(t, filepath.Dir(exe), "aii", "running image")
			writeFile(t, dir, previousFile, "not authority")
			hash := sha256hex([]byte("running image"))
			if !tc.matches {
				hash = sha256hex([]byte("replaced image"))
			}
			path := filepath.Join(dir, pendingFile)
			recordPath := path
			if tc.linked {
				recordPath = filepath.Join(t.TempDir(), "outside.json")
			}
			if err := writeRecord(recordPath, updatePending{NewSHA256: hash, Attempts: 1}); err != nil {
				t.Fatal(err)
			}
			if tc.linked {
				if err := os.Symlink(recordPath, path); err != nil {
					t.Skipf("fixture link unavailable: %v", err)
				}
			}
			tgt := targetForTest(t, exe)
			if got := checkRollbackAt(dir, exe); got != "" {
				t.Fatalf("old record restored %s", got)
			}
			if exists(tgt.incomplete) {
				t.Fatal("unfinished boot requested companion installation")
			}
			if rollbackArmedAt(dir, exe) {
				t.Fatal("old record armed rollback")
			}
			writeBootMarkerAt(dir, exe)
			want := tc.matches && !tc.linked
			if got := exists(tgt.incomplete); got != want {
				t.Fatalf("companion completion recorded = %v, want %v", got, want)
			}
			if unretiredSwap(dir) {
				t.Fatal("healthy boot left the old names active")
			}
			assertApplyFile(t, exe, "running image")
		})
	}
}

func TestRepeatedLegacyRetirementKeepsDistinctCopiesAndRefusesDirectories(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(t.TempDir(), "aii")
	writeFile(t, filepath.Dir(exe), "aii", "installed")
	writeFile(t, dir, previousFile, "first")
	if err := os.Mkdir(filepath.Join(dir, pendingFile), 0700); err != nil {
		t.Fatal(err)
	}
	checkRollbackAt(dir, exe)
	assertApplyFile(t, filepath.Join(dir, previousFile), "first")
	if !unretiredSwap(dir) {
		t.Fatal("unreadable layout allowed an update")
	}
	if err := os.Remove(filepath.Join(dir, pendingFile)); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"first", "second"} {
		writeFile(t, dir, previousFile, s)
		writeFile(t, dir, pendingFile, "record "+s)
		writeBootMarkerAt(dir, exe)
	}
	found, err := filepath.Glob(filepath.Join(dir, "retired-update-*", previousFile))
	if err != nil || len(found) != 2 {
		t.Fatalf("expected two retained versions; got %v: %v", found, err)
	}
	seen := map[string]bool{}
	for _, path := range found {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		seen[string(raw)] = true
		assertApplyFile(t, filepath.Join(filepath.Dir(path), pendingFile), "record "+string(raw))
	}
	if !seen["first"] || !seen["second"] {
		t.Fatalf("retired bytes changed: %v", seen)
	}
	assertApplyFile(t, exe, "installed")
}

func TestBlockedLegacyRetirementDoesNotSuppressOwnedRollback(t *testing.T) {
	for _, tc := range []struct {
		name    string
		restore func(string, string) string
	}{
		{"normal", checkRollbackAt}, {"uncounted", rollBackUnsettledAt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(t.TempDir(), "aii")
			writeFile(t, filepath.Dir(exe), "aii", "previous signed image")
			writeFile(t, dir, markerFile, "ok")
			if _, err := swapForTest(t, exe, []byte("updated image"), dir); err != nil {
				t.Fatal(err)
			}
			if got := checkRollbackAt(dir, exe); got != "" {
				t.Fatalf("first boot rolled back: %s", got)
			}
			writeFile(t, dir, previousFile, "keep old layout")
			if err := os.Mkdir(filepath.Join(dir, pendingFile), 0700); err != nil {
				t.Fatal(err)
			}
			if !rollbackArmedAt(dir, exe) {
				t.Fatal("modern rollback was not armed")
			}
			if got := tc.restore(dir, exe); got == "" {
				t.Fatal("armed modern rollback was suppressed by old layout")
			}
			assertApplyFile(t, exe, "previous signed image")
			assertApplyFile(t, filepath.Join(dir, previousFile), "keep old layout")
			if rollbackArmedAt(dir, exe) {
				t.Fatal("modern rollback remained armed after restoring")
			}
		})
	}
}

func TestLegacyCompanionCompletionRetriesAnIOFailure(t *testing.T) {
	for _, cause := range []string{"cannot_write_note", "cannot_read_record"} {
		t.Run(cause, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(t.TempDir(), "aii")
			writeFile(t, filepath.Dir(exe), "aii", "matching image")
			writeFile(t, dir, previousFile, "keep this too")
			path := filepath.Join(dir, pendingFile)
			if err := writeRecord(path, updatePending{NewSHA256: sha256hex([]byte("matching image"))}); err != nil {
				t.Fatal(err)
			}
			tgt := targetForTest(t, exe)
			if cause == "cannot_write_note" {
				if err := os.Mkdir(tgt.incomplete, 0700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, tgt.incomplete, "keep", "obstruction")
			} else {
				if err := os.Chmod(path, 0); err != nil {
					t.Fatal(err)
				}
				if _, err := os.ReadFile(path); err == nil {
					t.Skip("this account can read a mode-000 file")
				}
			}
			writeBootMarkerAt(dir, exe)
			if _, err := os.Lstat(path); err != nil {
				t.Fatalf("transient failure consumed the old record: %v", err)
			}
			assertApplyFile(t, filepath.Join(dir, previousFile), "keep this too")
			if cause == "cannot_write_note" {
				assertApplyFile(t, filepath.Join(tgt.incomplete, "keep"), "obstruction")
				if err := os.Remove(filepath.Join(tgt.incomplete, "keep")); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(tgt.incomplete); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
			writeBootMarkerAt(dir, exe)
			if !exists(tgt.incomplete) || unretiredSwap(dir) {
				t.Fatal("healthy retry did not save the note and retire both old files")
			}
			assertApplyFile(t, exe, "matching image")
		})
	}
}
