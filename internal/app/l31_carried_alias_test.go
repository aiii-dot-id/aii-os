package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
)

func TestPutBackCarriedAtStartStaysWithClaimedAliasDirectory(t *testing.T) {
	countCarriedNotices := func(t *testing.T, a *App) int {
		t.Helper()
		page, err := a.store.Notices(t.Context(), 50)
		if err != nil {
			t.Fatalf("read notices: %v", err)
		}
		n := 0
		for _, row := range page.Rows {
			if strings.HasPrefix(row.ID, "restore_carried_") && !strings.HasPrefix(row.ID, "restore_carried_read_err_") {
				n++
			}
		}
		return n
	}

	seedCarried := func(t *testing.T, dir string, turns int, tz string) (string, []byte) {
		t.Helper()
		cdir := filepath.Join(dir, "restore-carried")
		if err := os.MkdirAll(cdir, 0o700); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(portableSettingsDoc{Carried: map[string]json.RawMessage{
			"prompt.recent_turns": json.RawMessage(fmt.Sprintf("%d", turns)),
			"timezone":            json.RawMessage(fmt.Sprintf("%q", tz)),
		}})
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(cdir, continuity.SnapshotSettings)
		if err := os.WriteFile(dst, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return dst, raw
	}

	repointSymlink := func(t *testing.T, linkDir, target string) {
		t.Helper()
		if err := os.Remove(linkDir); err != nil {
			t.Fatalf("remove symlink %s: %v", linkDir, err)
		}
		if err := os.Symlink(target, linkDir); err != nil {
			t.Fatalf("symlink %s -> %s: %v", linkDir, target, err)
		}
	}

	bootAndSyncInitialPutBack := func(t *testing.T, a *App) {
		t.Helper()
		done := make(chan struct{})
		var once sync.Once
		a.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
			data, err := os.ReadFile(p)
			if filepath.Base(p) == continuity.SnapshotPlugins {
				once.Do(func() { close(done) })
			}
			return data, err
		})
		if err := startLiveForTest(a); err != nil {
			t.Fatal(err)
		}
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("initial boot putBackCarriedAtStart did not complete within 10s")
		}
		a.continuity.SetReadCarriedFileForTest(nil)
		if n := countCarriedNotices(t, a); n != 0 {
			t.Fatalf("unexpected carried notices after empty boot: got %d, want 0", n)
		}
	}

	makeAliasedPair := func(t *testing.T) (realA, realB, linkDir, home string, cfgA, cfgB continuity.Settings) {
		t.Helper()
		dirA, dirB := t.TempDir(), t.TempDir()
		keyA, ledgerA, dbA := birthFixture(t, dirA, "ClaimedA")
		keyB, ledgerB, dbB := birthFixture(t, dirB, "DecoyB")
		var err error
		realA, err = filepath.EvalSymlinks(dirA)
		if err != nil {
			t.Fatal(err)
		}
		realB, err = filepath.EvalSymlinks(dirB)
		if err != nil {
			t.Fatal(err)
		}
		linkDir = filepath.Join(t.TempDir(), "identity-alias")
		if err := os.Symlink(realA, linkDir); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		home = t.TempDir()
		cfgA = continuity.Settings{Identity: continuity.Identity{KeyPath: keyA, LedgerPath: ledgerA, DBPath: dbA}}
		cfgB = continuity.Settings{Identity: continuity.Identity{KeyPath: keyB, LedgerPath: ledgerB, DBPath: dbB}}
		return realA, realB, linkDir, home, cfgA, cfgB
	}

	t.Run("alias_retargeted_before_read_and_after_claim", func(t *testing.T) {
		realA, realB, linkDir, home, cfgA, cfgB := makeAliasedPair(t)
		cfg := safebootConfig(
			t, home, "ClaimedA",
			filepath.Join(linkDir, "identity.sec"),
			filepath.Join(linkDir, "ledger.jsonl"),
			filepath.Join(linkDir, "aii.db"),
		)
		a := newBareApp(t, cfg)
		defer stopApp(t, a)
		bootAndSyncInitialPutBack(t, a)

		pathA, _ := seedCarried(t, realA, 9, "Europe/Lisbon")
		pathB, rawB := seedCarried(t, realB, 11, "America/Denver")

		repointSymlink(t, linkDir, realB)
		resolvedLink, err := filepath.EvalSymlinks(linkDir)
		if err != nil || resolvedLink != realB {
			t.Fatalf("alias did not retarget to realB: got %q err=%v want %q", resolvedLink, err, realB)
		}
		if gotDir := filepath.Dir(a.claimedContinuitySettings(a.activeConfig(a.configSnapshot())).Identity.LedgerPath); gotDir != realA {
			t.Fatalf("claimedContinuitySettings ledger dir = %q, want %q", gotDir, realA)
		}

		a.putBackCarriedAtStart(t.Context())

		got := a.configSnapshot()
		if got.Prompt.RecentTurns != 9 || got.Timezone != "Europe/Lisbon" {
			t.Fatalf("claimed carried settings mismatch: got recent_turns=%d tz=%q, want 9 Europe/Lisbon", got.Prompt.RecentTurns, got.Timezone)
		}
		if fileExists(pathA) {
			t.Fatalf("claimed directory carried file %s was not cleared", pathA)
		}
		if remA, err := a.continuity.PendingCarried(cfgA); err != nil || remA != nil {
			t.Fatalf("claimed directory carried set still pending: rem=%q err=%v", remA, err)
		}
		if !fileExists(pathB) {
			t.Fatalf("other directory carried file %s was cleared", pathB)
		}
		remB, err := a.continuity.PendingCarried(cfgB)
		if err != nil || !bytes.Equal(remB[continuity.SnapshotSettings], rawB) {
			t.Fatalf("other directory carried set altered: rem=%q err=%v want=%q", remB, err, rawB)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("restore_carried notice count = %d, want 1", n)
		}

		a.putBackCarriedAtStart(t.Context())
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("second put-back emitted another notice: count = %d, want 1", n)
		}
		if remB2, err := a.continuity.PendingCarried(cfgB); err != nil || !bytes.Equal(remB2[continuity.SnapshotSettings], rawB) {
			t.Fatalf("second put-back altered other directory carried set: rem=%q err=%v", remB2, err)
		}
	})

	t.Run("alias_retargeted_between_read_and_clear", func(t *testing.T) {
		realA, realB, linkDir, home, cfgA, cfgB := makeAliasedPair(t)
		cfg := safebootConfig(
			t, home, "ClaimedA",
			filepath.Join(linkDir, "identity.sec"),
			filepath.Join(linkDir, "ledger.jsonl"),
			filepath.Join(linkDir, "aii.db"),
		)
		a := newBareApp(t, cfg)
		defer stopApp(t, a)
		bootAndSyncInitialPutBack(t, a)

		pathA, _ := seedCarried(t, realA, 9, "Europe/Lisbon")
		pathB, rawB := seedCarried(t, realB, 11, "America/Denver")

		var repointOnce sync.Once
		var repointErr error
		var repointed bool
		a.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
			data, err := os.ReadFile(p)
			if err == nil && filepath.Base(p) == continuity.SnapshotSettings {
				repointOnce.Do(func() {
					if rerr := os.Remove(linkDir); rerr != nil {
						repointErr = rerr
						return
					}
					if serr := os.Symlink(realB, linkDir); serr != nil {
						repointErr = serr
						return
					}
					repointed = true
				})
			}
			return data, err
		})
		defer a.continuity.SetReadCarriedFileForTest(nil)

		a.putBackCarriedAtStart(t.Context())

		if repointErr != nil || !repointed {
			t.Fatalf("in-flight alias retarget failed: repointed=%v err=%v", repointed, repointErr)
		}
		if resolved, err := filepath.EvalSymlinks(linkDir); err != nil || resolved != realB {
			t.Fatalf("alias after in-flight retarget = %q (err=%v), want %q", resolved, err, realB)
		}
		got := a.configSnapshot()
		if got.Prompt.RecentTurns != 9 || got.Timezone != "Europe/Lisbon" {
			t.Fatalf("claimed carried settings mismatch: got recent_turns=%d tz=%q, want 9 Europe/Lisbon", got.Prompt.RecentTurns, got.Timezone)
		}
		if fileExists(pathA) {
			t.Fatalf("claimed directory carried file %s was not cleared", pathA)
		}
		if remA, err := a.continuity.PendingCarried(cfgA); err != nil || remA != nil {
			t.Fatalf("claimed directory carried set still pending: rem=%q err=%v", remA, err)
		}
		if !fileExists(pathB) {
			t.Fatalf("other directory carried file %s was cleared after mid-call alias retarget", pathB)
		}
		remB, err := a.continuity.PendingCarried(cfgB)
		if err != nil || !bytes.Equal(remB[continuity.SnapshotSettings], rawB) {
			t.Fatalf("other directory carried set altered after mid-call alias retarget: rem=%q err=%v", remB, err)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("restore_carried notice count = %d, want 1", n)
		}
	})

	t.Run("boot_retarget_immediately_after_claim_applies_claimed_set", func(t *testing.T) {
		realA, realB, linkDir, home, cfgA, cfgB := makeAliasedPair(t)
		pathA, _ := seedCarried(t, realA, 9, "Europe/Lisbon")
		pathB, rawB := seedCarried(t, realB, 11, "America/Denver")

		cfg := safebootConfig(
			t, home, "ClaimedA",
			filepath.Join(linkDir, "identity.sec"),
			filepath.Join(linkDir, "ledger.jsonl"),
			filepath.Join(linkDir, "aii.db"),
		)
		retargeted := retargetAliasAfterClaim(t, linkDir, realB)
		a := newBareApp(t, cfg)
		defer stopApp(t, a)

		if err := startLiveForTest(a); err != nil {
			t.Fatalf("startLiveForTest: %v", err)
		}
		if !*retargeted {
			t.Fatal("startupClaimStep did not retarget alias after claimStartup")
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if countCarriedNotices(t, a) >= 1 && !fileExists(pathA) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		got := a.configSnapshot()
		if got.Prompt.RecentTurns != 9 || got.Timezone != "Europe/Lisbon" {
			t.Fatalf("boot put-back did not apply claimed settings: recent_turns=%d tz=%q", got.Prompt.RecentTurns, got.Timezone)
		}
		if remA, err := a.continuity.PendingCarried(cfgA); err != nil || remA != nil {
			t.Fatalf("claimed directory carried set still pending after boot: rem=%q err=%v", remA, err)
		}
		if !fileExists(pathB) {
			t.Fatalf("decoy directory carried file %s was cleared during boot", pathB)
		}
		remB, err := a.continuity.PendingCarried(cfgB)
		if err != nil || !bytes.Equal(remB[continuity.SnapshotSettings], rawB) {
			t.Fatalf("decoy directory carried set altered during boot: rem=%q err=%v", remB, err)
		}
	})

	t.Run("claimed_settings_override_unopened_alias_and_fixed_directory_applies_once", func(t *testing.T) {
		realA, realB, linkDir, home, cfgA, _ := makeAliasedPair(t)
		cfg := safebootConfig(
			t, home, "ClaimedA",
			filepath.Join(linkDir, "identity.sec"),
			filepath.Join(linkDir, "ledger.jsonl"),
			filepath.Join(linkDir, "aii.db"),
		)

		probe := newBareApp(t, cfg)
		rel, err := probe.claimStartup(filepath.Dir(cfg.Identity.LedgerPath), cfg.Identity.DBPath)
		if err != nil {
			t.Fatalf("claimStartup: %v", err)
		}
		repointSymlink(t, linkDir, realB)
		var seenPaths []string
		probe.continuity.SetReadCarriedFileForTest(func(p string) ([]byte, error) {
			seenPaths = append(seenPaths, p)
			return nil, os.ErrNotExist
		})
		probe.putBackCarriedAtStart(t.Context())
		probe.continuity.SetReadCarriedFileForTest(nil)
		oldDir := filepath.Dir(continuitySettingsOf(probe.activeConfig(probe.configSnapshot())).Identity.LedgerPath)
		oldResolved, rerr := filepath.EvalSymlinks(oldDir)
		rel()
		if rerr != nil || oldResolved != realB {
			t.Fatalf("old activeConfig dir %q resolved to %q (err=%v), want decoy %q", oldDir, oldResolved, rerr, realB)
		}
		if len(seenPaths) == 0 {
			t.Fatal("putBackCarriedAtStart invoked read hook 0 times on unopened claimed probe")
		}
		wantCarriedDir := filepath.Join(realA, "restore-carried")
		for _, sp := range seenPaths {
			if filepath.Dir(sp) != wantCarriedDir {
				t.Fatalf("putBackCarriedAtStart read %q (dir %q), want claimed dir %q", sp, filepath.Dir(sp), wantCarriedDir)
			}
		}
		repointSymlink(t, linkDir, realA)

		a := newBareApp(t, cfg)
		defer stopApp(t, a)
		bootAndSyncInitialPutBack(t, a)

		pathA, _ := seedCarried(t, realA, 9, "Europe/Lisbon")
		a.putBackCarriedAtStart(t.Context())
		if got := a.configSnapshot(); got.Prompt.RecentTurns != 9 || got.Timezone != "Europe/Lisbon" {
			t.Fatalf("first put-back mismatch: recent_turns=%d tz=%q", got.Prompt.RecentTurns, got.Timezone)
		}
		if fileExists(pathA) {
			t.Fatalf("carried file %s not cleared after first put-back", pathA)
		}
		if remA, err := a.continuity.PendingCarried(cfgA); err != nil || remA != nil {
			t.Fatalf("carried set still pending after first put-back: rem=%q err=%v", remA, err)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("first put-back notice count = %d, want 1", n)
		}

		changed := a.configSnapshot()
		changed.Prompt.RecentTurns = 6
		changed.Timezone = "UTC"
		if _, err := saveConfig(&changed); err != nil {
			t.Fatal(err)
		}
		a.reloadConfig()
		a.putBackCarriedAtStart(t.Context())
		if got2 := a.configSnapshot(); got2.Prompt.RecentTurns != 6 || got2.Timezone != "UTC" {
			t.Fatalf("second put-back overwrote settings: recent_turns=%d tz=%q, want 6 UTC", got2.Prompt.RecentTurns, got2.Timezone)
		}
		if n := countCarriedNotices(t, a); n != 1 {
			t.Fatalf("second put-back emitted extra notice: count = %d, want 1", n)
		}
	})
}
