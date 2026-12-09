package updates

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func durabilityArchive(t *testing.T, platform, tag string) []byte {
	t.Helper()
	files := ArchiveFiles(platform)
	if platform == "windows" {
		entries := make([]zipEntry, len(files))
		for i, f := range files {
			entries[i] = zipEntry{f, 0o755, []byte(f + "-" + tag)}
		}
		return zipOf(t, entries...)
	}
	entries := make([]tarEntry, len(files))
	for i, f := range files {
		entries[i] = regularEntry(f, []byte(f+"-"+tag))
	}
	return tarGzOf(t, entries...)
}

func makeFakeBundle(t *testing.T, rootDir, appName, payload string) (bundlePath, exePath string) {
	t.Helper()
	bundlePath = filepath.Join(rootDir, appName)
	exePath = filepath.Join(bundlePath, "Contents", "MacOS", "aii")
	if err := os.MkdirAll(filepath.Dir(exePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exePath, []byte(payload), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundlePath, "Contents", "Info.plist"), []byte(payload), 0o644); err != nil {
		t.Fatal(err)
	}
	return bundlePath, exePath
}

func blockPathWithDir(t *testing.T, path string) {
	t.Helper()
	_ = os.Remove(path)
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "blocker"), []byte("block"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func unblockDir(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
}

func (rig *helperRig) offeredFailingDownload(t *testing.T, in *helperInstall, ver string) *Checker {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	c := newTestChecker(rig.signer.env, in.dir, &githubRelease{
		TagName: "v" + ver,
		Assets: []githubAsset{
			{Name: assetName(ver), BrowserDownloadURL: srv.URL + "/archive"},
			{Name: assetName(ver) + ".platform.sig", BrowserDownloadURL: srv.URL + "/sig"},
		},
	})
	c.state.setAvailable(ver)
	return c
}

func TestH11D04Control1_RollbackFaultedFailedRecordPersistsAcrossRestartsAndFailingOffers(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "release-A")
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)

	blockPathWithDir(t, tgt.failed)
	blockPathWithDir(t, tgt.highest)

	if restored := failedBoots(in); restored == "" {
		t.Fatal("two failed boots did not roll back 9.9.9")
	}
	assertApplyFile(t, in.exe, "old binary")

	again, fetched := rig.offered(t, in, "9.9.9", archiveA)
	err := again.applyTo(context.Background(), in.exe)
	var refused *FailedHereError
	if !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("same-process Apply(9.9.9) after faulted tgt.failed was not refused as FailedHereError: %v", err)
	}
	if len(fetched()) != 0 {
		t.Fatalf("refused 9.9.9 was fetched anyway: %v", fetched())
	}

	checkRollbackAt(in.dir, in.exe)
	writeBootMarkerAt(in.dir, in.exe)

	again2, fetched2 := rig.offered(t, in, "9.9.9", archiveA)
	err = again2.applyTo(context.Background(), in.exe)
	if !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("post-restart Apply(9.9.9) while tgt.failed still blocked was not refused: %v", err)
	}
	if len(fetched2()) != 0 {
		t.Fatalf("refused 9.9.9 was fetched after restart: %v", fetched2())
	}

	failB := rig.offeredFailingDownload(t, in, "9.9.10")
	if berr := failB.applyTo(context.Background(), in.exe); berr == nil {
		t.Fatal("rig: expected failing download for 9.9.10")
	}
	again3, fetched3 := rig.offered(t, in, "9.9.9", archiveA)
	if err := again3.applyTo(context.Background(), in.exe); !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("Apply(9.9.9) after failed offer of 9.9.10 was not refused: %v", err)
	}
	if len(fetched3()) != 0 {
		t.Fatalf("refused 9.9.9 was fetched after failed offer of B: %v", fetched3())
	}

	unblockDir(t, tgt.failed)
	checkRollbackAt(in.dir, in.exe)
	if !exists(tgt.failed) {
		t.Fatalf("after tgt.failed became writable, restart did not persist %s", tgt.failed)
	}
	if exists(tgt.record) {
		t.Fatalf("after persisting %s, retained %s was not retired", tgt.failed, tgt.record)
	}
	again4, fetched4 := rig.offered(t, in, "9.9.9", archiveA)
	if err := again4.applyTo(context.Background(), in.exe); !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("Apply(9.9.9) after tgt.failed persisted was not refused: %v", err)
	}
	if len(fetched4()) != 0 {
		t.Fatalf("refused 9.9.9 was fetched after tgt.failed persisted: %v", fetched4())
	}
}

func TestH11D04Control2_OfferingFailingNewReleaseDoesNotDropExistingFailedBar(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "release-A")
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)
	blockPathWithDir(t, tgt.highest)

	if failedBoots(in) == "" {
		t.Fatal("failed boots did not roll back 9.9.9")
	}
	if !exists(tgt.failed) {
		t.Fatal("rig: expected tgt.failed to be written")
	}

	failB := rig.offeredFailingDownload(t, in, "9.9.10")
	if err := failB.applyTo(context.Background(), in.exe); err == nil {
		t.Fatal("rig: expected 9.9.10 download to fail")
	}
	if !exists(tgt.failed) {
		t.Fatalf("failed offer of 9.9.10 deleted existing %s", tgt.failed)
	}
	again, fetched := rig.offered(t, in, "9.9.9", archiveA)
	var refused *FailedHereError
	if err := again.applyTo(context.Background(), in.exe); !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("9.9.9 was not refused after failed offer of 9.9.10: %v", err)
	}
	if len(fetched()) != 0 {
		t.Fatalf("9.9.9 was fetched after failed offer of 9.9.10: %v", fetched())
	}
}

func TestH11D04Control3_MultiVersionFailedBarsOrderNewestFirst(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "release-A")
	archiveB := durabilityArchive(t, platform, "release-B")
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)

	blockPathWithDir(t, tgt.failed)
	blockPathWithDir(t, tgt.highest)
	if failedBoots(in) == "" {
		t.Fatal("failed boots did not roll back 9.9.9")
	}

	cB, fetchedB := rig.offered(t, in, "9.9.10", archiveB)
	if err := cB.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("Apply(9.9.10) over retained-bar record failed: %v", err)
	}
	if len(fetchedB()) == 0 {
		t.Fatal("rig: expected 9.9.10 to download and install")
	}

	unblockDir(t, tgt.failed)
	if failedBoots(in) == "" {
		t.Fatal("failed boots did not roll back 9.9.10")
	}
	if exists(tgt.record) {
		t.Fatalf("expected %s to retire once both failed bars persisted to %s", tgt.record, tgt.failed)
	}
	raw, err := os.ReadFile(tgt.failed)
	if err != nil {
		t.Fatalf("read %s: %v", tgt.failed, err)
	}
	var primary struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(raw, &primary); err != nil {
		t.Fatalf("parse %s: %v\n%s", tgt.failed, err, raw)
	}
	if primary.Version != "9.9.10" {
		t.Fatalf("primary version in %s = %q, want newest failed release \"9.9.10\" (raw=%s)", tgt.failed, primary.Version, raw)
	}

	for _, tc := range []struct {
		ver     string
		archive []byte
	}{
		{"9.9.10", archiveB},
		{"9.9.9", archiveA},
	} {
		c, fetched := rig.offered(t, in, tc.ver, tc.archive)
		var refused *FailedHereError
		if err := c.applyTo(context.Background(), in.exe); !errors.As(err, &refused) || refused.Version != tc.ver {
			t.Fatalf("Apply(%s) was not refused as FailedHereError: %v", tc.ver, err)
		}
		if len(fetched()) != 0 {
			t.Fatalf("refused %s was fetched anyway: %v", tc.ver, fetched())
		}
	}
}

func TestH11D04Control4_HealthySubsequentInstallRetainsEarlierBarUntilFloorOrWrite(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "release-A")
	archiveB := durabilityArchive(t, platform, "release-B")
	archiveC := durabilityArchive(t, platform, "release-C")
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)
	owner, err := ownerOf(in.dir)
	if err != nil {
		t.Fatal(err)
	}

	blockPathWithDir(t, tgt.failed)
	blockPathWithDir(t, tgt.highest)
	if failedBoots(in) == "" {
		t.Fatal("failed boots did not roll back 9.9.9")
	}

	cB, _ := rig.offered(t, in, "9.9.10", archiveB)
	if err := cB.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("Apply(9.9.10) failed: %v", err)
	}
	checkRollbackAt(in.dir, in.exe)
	writeBootMarkerAt(in.dir, in.exe)

	if tgt.claimedBy(owner) {
		t.Fatal("claimedBy returned true for a settled B carrying only an earlier failed bar")
	}
	if exists(tgt.backup) {
		t.Fatal("settled B left tgt.backup behind")
	}
	againA, fetchedA := rig.offered(t, in, "9.9.9", archiveA)
	var refused *FailedHereError
	if err := againA.applyTo(context.Background(), in.exe); !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("settled B with blocked tgt.failed and tgt.highest dropped 9.9.9 bar: %v", err)
	}
	if len(fetchedA()) != 0 {
		t.Fatalf("refused 9.9.9 was fetched: %v", fetchedA())
	}

	unblockDir(t, tgt.highest)
	cC, _ := rig.offered(t, in, "9.9.11", archiveC)
	if err := cC.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("Apply(9.9.11) failed: %v", err)
	}
	checkRollbackAt(in.dir, in.exe)
	writeBootMarkerAt(in.dir, in.exe)
	if exists(tgt.record) {
		t.Fatalf("expected %s to retire once tgt.highest (9.9.11) covered 9.9.9", tgt.record)
	}
	againA2, fetchedA2 := rig.offered(t, in, "9.9.9", archiveA)
	var below *BelowHighestVerifiedError
	if err := againA2.applyTo(context.Background(), in.exe); !errors.As(err, &below) {
		t.Fatalf("expected BelowHighestVerifiedError for 9.9.9 under floor 9.9.11, got: %v", err)
	}
	if len(fetchedA2()) != 0 {
		t.Fatalf("below-highest 9.9.9 was fetched: %v", fetchedA2())
	}
}

func TestH11D04Control5_ZeroAttemptNoBackupRecordUsesHonestUnfinishedWording(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "release-A")
	in := rig.install(t, archiveA)
	tgt := targetForTest(t, in.exe)
	owner, err := ownerOf(in.dir)
	if err != nil {
		t.Fatal(err)
	}

	blockPathWithDir(t, tgt.failed)
	blockPathWithDir(t, tgt.highest)

	pend := updatePending{
		Attempts:     0,
		BackupSHA256: sha256hex([]byte("old binary")),
		NewSHA256:    sha256hex([]byte("never-published-binary")),
		Version:      "9.9.9",
		Owner:        owner,
	}
	if err := writeRecord(tgt.record, pend); err != nil {
		t.Fatal(err)
	}

	checkRollbackAt(in.dir, in.exe)
	if !exists(tgt.record) {
		t.Fatalf("CheckRollback silently deleted zero-attempt no-backup %s while tgt.failed was blocked", tgt.record)
	}

	again, fetched := rig.offered(t, in, "9.9.9", archiveA)
	err = again.applyTo(context.Background(), in.exe)
	var refused *FailedHereError
	if !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("zero-attempt no-backup record did not refuse 9.9.9: %v", err)
	}
	if len(fetched()) != 0 {
		t.Fatalf("refused unfinished update 9.9.9 was fetched: %v", fetched())
	}
	msg := strings.ToLower(err.Error())
	if !strings.Contains(msg, "did not finish") {
		t.Errorf("refusal wording should state update did not finish, got: %q", err.Error())
	}
	if strings.Contains(msg, "rolled back") || strings.Contains(msg, "boot failed") {
		t.Errorf("zero-attempt unfinished update must not claim rolled back or boot failed, got: %q", err.Error())
	}
}

func TestH11D04Control6_DelayedWriteBootMarkerDoesNotRetireNewerSwap(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveB := durabilityArchive(t, platform, "release-B")
	archiveC := durabilityArchive(t, platform, "release-C")
	in := rig.install(t, archiveB)
	tgt := targetForTest(t, in.exe)

	cB, _ := rig.offered(t, in, "9.9.9", archiveB)
	if err := cB.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("Apply(B) failed: %v", err)
	}
	checkRollbackAt(in.dir, in.exe)

	writeBootMarkerAt(in.dir, in.exe)
	checkRollbackAt(in.dir, in.exe)

	cC, _ := rig.offered(t, in, "9.9.10", archiveC)
	if err := cC.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("Apply(C) failed: %v", err)
	}
	pendBefore, present, err := readRecord(tgt.record)
	if !present || err != nil || pendBefore.Version != "9.9.10" {
		t.Fatalf("rig: expected pending record for C (9.9.10), got %+v (%v)", pendBefore, err)
	}

	writeBootMarkerAt(in.dir, in.exe)
	if !exists(tgt.record) || !exists(tgt.backup) {
		t.Fatalf("delayed writeBootMarkerAt from B retired C's recovery state (record=%v backup=%v)", exists(tgt.record), exists(tgt.backup))
	}
	if exists(filepath.Join(in.dir, markerFile)) {
		t.Fatal("delayed writeBootMarkerAt from B wrote .boot-ok over C's unbooted swap")
	}
}

func TestH11D04Control7_VerifiedArchiveSerializesSecondArchiveAndHonorsLockWaitCancel(t *testing.T) {
	t.Run("14d-1_busy_target_lock_fails_closed_without_committing_highest", func(t *testing.T) {
		rig := newHelperRig(t)
		platform := packagefmt.HostPlatform()
		archive := durabilityArchive(t, platform, "release-9.9.10")
		in := rig.install(t, archive)
		tgt := targetForTest(t, in.exe)

		release, err := lockTarget(tgt)
		if err != nil {
			t.Fatalf("lockTarget: %v", err)
		}
		defer release()

		c, _ := rig.offered(t, in, "9.9.10", archive)
		errCh := make(chan error, 1)
		go func() {
			errCh <- c.applyTo(context.Background(), in.exe)
		}()

		select {
		case err = <-errCh:
		case <-time.After(5 * time.Second):
			t.Fatal("applyTo blocked past 5s while another process held tgt.lock")
		}
		if !errors.Is(err, ErrAlreadyApplying) {
			t.Fatalf("expected ErrAlreadyApplying when another process holds tgt.lock, got: %v", err)
		}
		if exists(tgt.highest) {
			t.Fatalf("verifiedArchive committed %s while another process held tgt.lock", tgt.highest)
		}
	})

	t.Run("14e_concurrent_equal_version_different_archives_one_refused_second_archive", func(t *testing.T) {
		rig := newHelperRig(t)
		platform := packagefmt.HostPlatform()
		archive1 := durabilityArchive(t, platform, "variant-1")
		archive2 := durabilityArchive(t, platform, "variant-2")
		in := rig.install(t, archive1)
		tgt := targetForTest(t, in.exe)

		c1, _ := rig.offered(t, in, "9.9.10", archive1)
		c2, _ := rig.offered(t, in, "9.9.10", archive2)

		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make([]error, 2)
		runOne := func(idx int, c *Checker) {
			defer wg.Done()
			c.mu.Lock()
			rel := c.cachedRelease
			c.mu.Unlock()
			aURL, sURL, delegated, ferr := findReleaseAssets(rel, assetName("9.9.10"))
			if ferr != nil {
				errs[idx] = ferr
				return
			}
			list, pinned, ok := c.platformTrust()
			if !ok {
				errs[idx] = errors.New("no platform_release root pinned")
				return
			}
			<-start
			_, _, errs[idx] = c.verifiedArchive(context.Background(), tgt, rel, aURL, sURL, delegated, assetName("9.9.10"), "9.9.10", list, pinned)
		}
		wg.Add(2)
		go runOne(0, c1)
		go runOne(1, c2)
		close(start)
		wg.Wait()

		var okCount, secCount, busyCount int
		loserIdx := -1
		for i, e := range errs {
			var sec *SecondArchiveError
			switch {
			case e == nil:
				okCount++
			case errors.As(e, &sec):
				secCount++
			case errors.Is(e, ErrAlreadyApplying):
				busyCount++
				loserIdx = i
			default:
				t.Fatalf("unexpected verifiedArchive error: %v", e)
			}
		}
		if okCount != 1 || (secCount+busyCount) != 1 {
			t.Fatalf("concurrent equal-version different archives: want 1 success + 1 SecondArchiveError/ErrAlreadyApplying, got errs=%v", errs)
		}
		hBefore, ok := tgt.readHighest()
		if !ok || hBefore.Version != "9.9.10" {
			t.Fatalf("winner did not commit tgt.highest: ok=%v h=%+v", ok, hBefore)
		}

		if loserIdx >= 0 {
			loser := c1
			if loserIdx == 1 {
				loser = c2
			}
			loser.mu.Lock()
			rel := loser.cachedRelease
			loser.mu.Unlock()
			aURL, sURL, delegated, ferr := findReleaseAssets(rel, assetName("9.9.10"))
			if ferr != nil {
				t.Fatal(ferr)
			}
			list, pinned, ok := loser.platformTrust()
			if !ok {
				t.Fatal("no platform_release root pinned")
			}
			_, _, retryErr := loser.verifiedArchive(context.Background(), tgt, rel, aURL, sURL, delegated, assetName("9.9.10"), "9.9.10", list, pinned)
			var sec *SecondArchiveError
			if !errors.As(retryErr, &sec) {
				t.Fatalf("retry of losing archive did not fail with *SecondArchiveError: got %v", retryErr)
			}
			hAfter, ok := tgt.readHighest()
			if !ok || hAfter.ArchiveSHA256 != hBefore.ArchiveSHA256 {
				t.Fatalf("tgt.highest changed after losing archive retry: before=%+v after=%+v", hBefore, hAfter)
			}
		}
	})
}

func TestH11D04Control8_RollbackPathsNeverLeaveUnownedRecord(t *testing.T) {
	checkOwnerInvariant := func(t *testing.T, label string, tgt target, wantOwner string) {
		t.Helper()
		if !exists(tgt.record) {
			return
		}
		pend, present, err := readClaim(tgt.record)
		if !present || err != nil || pend.Owner != wantOwner || pend.Owner == "" {
			t.Fatalf("%s left unowned/corrupt %s: present=%v owner=%q want=%q err=%v", label, tgt.record, present, pend.Owner, wantOwner, err)
		}
	}

	for _, tc := range []struct {
		name      string
		blockFail bool
		unsettled bool
	}{
		{"writable_failed_boot", false, false},
		{"blocked_failed_boot", true, false},
		{"writable_unsettled_rollback", false, true},
		{"blocked_unsettled_rollback", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newHelperRig(t)
			in, _ := besideInstall(t, rig)
			tgt := targetForTest(t, in.exe)
			wantOwner, err := ownerOf(in.dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.blockFail {
				blockPathWithDir(t, tgt.failed)
				blockPathWithDir(t, tgt.highest)
			}
			var restored string
			if tc.unsettled {
				restored = rollBackUnsettledAt(in.dir, in.exe)
			} else {
				restored = failedBoots(in)
			}
			if restored == "" {
				t.Fatalf("%s did not roll back", tc.name)
			}
			checkOwnerInvariant(t, tc.name, tgt, wantOwner)
			if tc.blockFail && !exists(tgt.record) {
				t.Fatalf("%s dropped %s while %s was blocked", tc.name, tgt.record, tgt.failed)
			}
		})
	}
}

func TestH11D04Control9_BundleRollbackFaultedFailedRetainsBarAndOwner(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dataDir := filepath.Join(dir, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(dir, "apps")
	bundlePath, exePath := makeFakeBundle(t, appDir, "AII OS.app", "new-bundle-v9.9.9")
	backupPath, _ := makeFakeBundle(t, appDir, previousBundleName, "old-bundle-v0.2.2")
	tgt, err := targetOf(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if !tgt.bundle || tgt.path != bundlePath || tgt.backup != backupPath {
		t.Fatalf("unexpected bundle target: %+v", tgt)
	}
	newHash, err := imageHash(bundlePath)
	if err != nil {
		t.Fatal(err)
	}
	oldHash, err := imageHash(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := ownerOf(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	pend := updatePending{
		Attempts:     1,
		BackupSHA256: oldHash,
		NewSHA256:    newHash,
		Version:      "9.9.9",
		Owner:        owner,
	}
	if err := writeRecord(tgt.record, pend); err != nil {
		t.Fatal(err)
	}
	blockPathWithDir(t, tgt.failed)
	blockPathWithDir(t, tgt.highest)

	origExchange := exchangeBundles
	exchangeBundles = func(a, b string) error {
		tmp := filepath.Join(filepath.Dir(a), ".swap-tmp-test")
		if err := os.Rename(a, tmp); err != nil {
			return err
		}
		if err := os.Rename(b, a); err != nil {
			_ = os.Rename(tmp, a)
			return err
		}
		return os.Rename(tmp, b)
	}
	t.Cleanup(func() { exchangeBundles = origExchange })

	if restored := checkRollbackAt(dataDir, exePath); restored == "" {
		t.Fatal("bundle rollback did not restore previous bundle")
	}
	gotHash, err := imageHash(bundlePath)
	if err != nil || gotHash != oldHash {
		t.Fatalf("bundle was not restored to oldHash: got=%q want=%q err=%v", gotHash, oldHash, err)
	}
	if exists(tgt.backup) {
		t.Fatal("bundle backup was not withdrawn after rollback")
	}
	if !exists(tgt.record) {
		t.Fatalf("bundle rollback dropped %s while %s was blocked", tgt.record, tgt.failed)
	}
	kept, present, err := readClaim(tgt.record)
	if !present || err != nil || kept.Owner != owner {
		t.Fatalf("bundle rollback left unowned record: %+v (%v)", kept, err)
	}
	var refused *FailedHereError
	if err := tgt.refusedHere("9.9.9"); !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("bundle rollback with blocked tgt.failed did not keep 9.9.9 barred: %v", err)
	}
	if err := tgt.refusedHere("9.9.10"); err != nil {
		t.Fatalf("bundle retained bar refused later release 9.9.10: %v", err)
	}
	if !slices.Contains(Leftovers(tgt.exe), tgt.failed) {
		t.Error("bundle Leftovers missing tgt.failed")
	}
}

func TestH11D04Control16_BootMarkerValidationPreservesRecoveryOnEmptyOrTruncatedJSON(t *testing.T) {
	setupSwap := func(t *testing.T) (*helperInstall, target, []byte, []byte) {
		t.Helper()
		rig := newHelperRig(t)
		platform := packagefmt.HostPlatform()
		archive := durabilityArchive(t, platform, "release-9.9.9")
		in := rig.install(t, archive)
		tgt := targetForTest(t, in.exe)
		c, _ := rig.offered(t, in, "9.9.9", archive)
		if err := c.applyTo(context.Background(), in.exe); err != nil {
			t.Fatalf("applyTo: %v", err)
		}
		backupBytes, err := os.ReadFile(tgt.backup)
		if err != nil {
			t.Fatalf("read backup: %v", err)
		}
		recBytes, err := os.ReadFile(tgt.record)
		if err != nil {
			t.Fatalf("read record: %v", err)
		}
		return in, tgt, backupBytes, recBytes
	}

	t.Run("released_legacy_ok_marker_retires", func(t *testing.T) {
		in, tgt, _, _ := setupSwap(t)
		if err := os.WriteFile(filepath.Join(in.dir, markerFile), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		checkRollbackAt(in.dir, in.exe)
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("legacy ok marker did not retire backup/record: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("matching_current_json_marker_retires", func(t *testing.T) {
		in, tgt, _, _ := setupSwap(t)
		checkRollbackAt(in.dir, in.exe)
		writeBootMarkerAt(in.dir, in.exe)
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("matching current JSON marker did not retire backup/record: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
	})

	for _, tc := range []struct {
		name  string
		bytes []byte
	}{
		{"empty_bytes_preserves_backup_and_record", []byte{}},
		{"whitespace_only_preserves_backup_and_record", []byte("  \n\t ")},
		{"truncated_json_preserves_backup_and_record", []byte(`{"swap_id":"half-written`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, tgt, wantBackup, wantRec := setupSwap(t)
			if err := os.WriteFile(filepath.Join(in.dir, markerFile), tc.bytes, 0o644); err != nil {
				t.Fatal(err)
			}
			if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
				t.Fatalf("unexpected rollback on unreadable marker: %q", rolled)
			}
			gotBackup, err := os.ReadFile(tgt.backup)
			if err != nil || string(gotBackup) != string(wantBackup) {
				t.Fatalf("backup was not preserved on %s: err=%v", tc.name, err)
			}
			gotRec, err := os.ReadFile(tgt.record)
			if err != nil || string(gotRec) != string(wantRec) {
				t.Fatalf("record was not preserved on %s: err=%v", tc.name, err)
			}
		})
	}
}

func TestH11D04Control17_BackupWithdrawalFailureRetainsRecordForRetry(t *testing.T) {
	setupSwap := func(t *testing.T) (*helperInstall, target, []byte) {
		t.Helper()
		rig := newHelperRig(t)
		platform := packagefmt.HostPlatform()
		archive := durabilityArchive(t, platform, "release-9.9.9")
		in := rig.install(t, archive)
		origBytes, err := os.ReadFile(in.exe)
		if err != nil {
			t.Fatal(err)
		}
		tgt := targetForTest(t, in.exe)
		c, _ := rig.offered(t, in, "9.9.9", archive)
		if err := c.applyTo(context.Background(), in.exe); err != nil {
			t.Fatalf("applyTo: %v", err)
		}
		return in, tgt, origBytes
	}

	makeNonEmptyDir := func(t *testing.T, dir string) string {
		t.Helper()
		_ = os.Remove(dir)
		blocker := filepath.Join(dir, "keep")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(blocker, []byte("block-remove"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = os.Remove(blocker)
			_ = os.Remove(dir)
		})
		return blocker
	}

	t.Run("covered_marker_retire_failure_then_retry", func(t *testing.T) {
		in, tgt, _ := setupSwap(t)
		blocker := makeNonEmptyDir(t, tgt.backup)
		if err := os.WriteFile(filepath.Join(in.dir, markerFile), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		checkRollbackAt(in.dir, in.exe)
		if !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("record or backup lost on withdrawal failure: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		checkRollbackAt(in.dir, in.exe)
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("retry did not retire backup/record: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("operator_repair_retire_failure_then_retry", func(t *testing.T) {
		in, tgt, _ := setupSwap(t)
		checkRollbackAt(in.dir, in.exe)
		if err := os.WriteFile(in.exe, []byte("operator-repaired-binary"), 0o755); err != nil {
			t.Fatal(err)
		}
		pend, ok, err := readRecord(tgt.record)
		if !ok || err != nil {
			t.Fatalf("readRecord: ok=%v err=%v", ok, err)
		}
		besidePaths := besideBackups(tgt, pend)
		if len(besidePaths) == 0 {
			t.Fatal("expected at least one beside backup path on desktop platform")
		}
		blocker := makeNonEmptyDir(t, besidePaths[0])
		checkRollbackAt(in.dir, in.exe)
		if !exists(besidePaths[0]) || !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("operator-repair withdrawal failure dropped backups/record: beside=%v backup=%v record=%v",
				exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
		}
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		checkRollbackAt(in.dir, in.exe)
		if exists(besidePaths[0]) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("operator-repair retry did not retire backups/record: beside=%v backup=%v record=%v",
				exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("post_restore_rollback_withdraw_failure_then_retry", func(t *testing.T) {
		in, tgt, origBytes := setupSwap(t)
		checkRollbackAt(in.dir, in.exe)
		pend, ok, err := readRecord(tgt.record)
		if !ok || err != nil {
			t.Fatalf("readRecord: ok=%v err=%v", ok, err)
		}
		besidePaths := besideBackups(tgt, pend)
		if len(besidePaths) == 0 {
			t.Fatal("expected at least one beside backup path on desktop platform")
		}
		blocker := makeNonEmptyDir(t, besidePaths[0])

		if rolled := checkRollbackAt(in.dir, in.exe); rolled == "" {
			t.Fatal("expected rollback to restore previous binary")
		}
		gotExe, err := os.ReadFile(in.exe)
		if err != nil || string(gotExe) != string(origBytes) {
			t.Fatalf("previous binary not restored: err=%v", err)
		}
		if !exists(besidePaths[0]) || !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("post-restore withdrawal failure must retain beside backup, backup, and record: beside=%v backup=%v record=%v",
				exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
		}
		var failed *FailedHereError
		if err := tgt.refusedHere("9.9.9"); !errors.As(err, &failed) || failed.Version != "9.9.9" {
			t.Fatalf("post-restore rollback did not bar 9.9.9: %v", err)
		}
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		checkRollbackAt(in.dir, in.exe)
		if exists(besidePaths[0]) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("post-restore retry did not retire backups/record: beside=%v backup=%v record=%v",
				exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
		}
		if err := tgt.refusedHere("9.9.9"); !errors.As(err, &failed) || failed.Version != "9.9.9" {
			t.Fatalf("9.9.9 bar lost after post-restore retry: %v", err)
		}
	})
}

func TestH11D04Control18_FailedRecordReadErrorPreservesOlderBarAcrossMergeAndRetry(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveB := durabilityArchive(t, platform, "release-9.9.9")
	in := rig.install(t, archiveB)
	tgt := targetForTest(t, in.exe)

	blockPathWithDir(t, tgt.highest)
	olderRaw, err := json.Marshal(failedUpdate{
		Version:   "9.9.8",
		NewSHA256: sha256hex([]byte("old-bad-9.9.8")),
		At:        time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt.failed, olderRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	cB, _ := rig.offered(t, in, "9.9.9", archiveB)
	if err := cB.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("applyTo(9.9.9): %v", err)
	}
	checkRollbackAt(in.dir, in.exe)

	if err := os.Chmod(tgt.failed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(tgt.failed, 0o644); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("restore permissions on %s: %v", tgt.failed, err)
		}
	})
	if _, probeErr := os.ReadFile(tgt.failed); probeErr == nil {
		t.Skip("process bypasses chmod 0000 read refusal (root); covered by Control 18 seam")
	}

	if rolled := checkRollbackAt(in.dir, in.exe); rolled == "" {
		t.Fatal("expected rollback of 9.9.9")
	}
	if !exists(tgt.record) {
		t.Fatal("tgt.record was not retained when tgt.failed returned EACCES")
	}

	if err := os.Chmod(tgt.failed, 0o644); err != nil {
		t.Fatal(err)
	}
	gotRaw, err := os.ReadFile(tgt.failed)
	if err != nil || string(gotRaw) != string(olderRaw) {
		t.Fatalf("read error overwrote existing tgt.failed: err=%v got=%s want=%s", err, gotRaw, olderRaw)
	}

	checkRollbackAt(in.dir, in.exe)
	if exists(tgt.record) {
		t.Fatalf("retry after chmod 0644 did not retire %s", tgt.record)
	}
	for _, ver := range []string{"9.9.9", "9.9.8"} {
		var failed *FailedHereError
		if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
			t.Fatalf("merged tgt.failed after retry lost %s: %v", ver, err)
		}
	}
}

func TestH11D04Control19_CompoundRollbackWithdrawalAndFailedReadPreservesBothBars(t *testing.T) {
	makeNonEmptyDir := func(t *testing.T, dir string) string {
		t.Helper()
		_ = os.Remove(dir)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		nested := filepath.Join(dir, "blocker")
		if err := os.WriteFile(nested, []byte("keep"), 0o600); err != nil {
			t.Fatalf("write blocker %s: %v", nested, err)
		}
		t.Cleanup(func() {
			_ = os.Remove(nested)
			_ = os.Remove(dir)
		})
		return nested
	}

	for _, tc := range []struct {
		name    string
		recover func(t *testing.T, dir, exe string)
	}{
		{name: "retry_via_check_rollback", recover: func(_ *testing.T, dir, exe string) { checkRollbackAt(dir, exe) }},
		{name: "retry_via_healthy_write_boot_marker", recover: func(t *testing.T, dir, exe string) {

			tgt := targetForTest(t, exe)
			bootSessionsMu.Lock()
			delete(bootSessions, bootSessionKeyOf(dir, tgt.path))
			bootSessionsMu.Unlock()
			writeBootMarkerAt(dir, exe)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newHelperRig(t)
			platform := packagefmt.HostPlatform()
			archiveB := durabilityArchive(t, platform, "release-9.9.9")
			in := rig.install(t, archiveB)
			tgt := targetForTest(t, in.exe)
			origBytes, err := os.ReadFile(in.exe)
			if err != nil {
				t.Fatal(err)
			}

			blockPathWithDir(t, tgt.highest)
			olderRaw, err := json.Marshal(failedUpdate{
				Version:   "9.9.8",
				NewSHA256: sha256hex([]byte("old-bad-9.9.8")),
				At:        time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(tgt.failed, olderRaw, 0o644); err != nil {
				t.Fatal(err)
			}

			cB, _ := rig.offered(t, in, "9.9.9", archiveB)
			if err := cB.applyTo(context.Background(), in.exe); err != nil {
				t.Fatalf("applyTo(9.9.9): %v", err)
			}
			checkRollbackAt(in.dir, in.exe)

			pend, ok, err := readRecord(tgt.record)
			if !ok || err != nil {
				t.Fatalf("readRecord: ok=%v err=%v", ok, err)
			}
			besidePaths := besideBackups(tgt, pend)
			if len(besidePaths) == 0 {
				t.Fatal("expected at least one beside backup path on desktop platform")
			}
			blocker := makeNonEmptyDir(t, besidePaths[0])

			if err := os.Chmod(tgt.failed, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(tgt.failed, 0o644); err != nil && !errors.Is(err, os.ErrNotExist) {
					t.Errorf("restore permissions on %s: %v", tgt.failed, err)
				}
			})
			if _, probeErr := os.ReadFile(tgt.failed); probeErr == nil {
				t.Skip("process bypasses chmod 0000 read refusal (root); covered by Control 19 seam")
			}

			if rolled := checkRollbackAt(in.dir, in.exe); rolled == "" {
				t.Fatal("expected rollback of 9.9.9 to restore previous binary")
			}
			gotExe, err := os.ReadFile(in.exe)
			if err != nil || string(gotExe) != string(origBytes) {
				t.Fatalf("previous binary not restored: err=%v", err)
			}
			if !exists(besidePaths[0]) || !exists(tgt.backup) || !exists(tgt.record) {
				t.Fatalf("compound rollback fault must retain beside backup, backup, and record: beside=%v backup=%v record=%v",
					exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
			}

			if err := os.Chmod(tgt.failed, 0o644); err != nil {
				t.Fatal(err)
			}
			gotRaw, err := os.ReadFile(tgt.failed)
			if err != nil || string(gotRaw) != string(olderRaw) {
				t.Fatalf("compound rollback fault overwrote existing tgt.failed: err=%v got=%s want=%s", err, gotRaw, olderRaw)
			}
			if err := os.Remove(blocker); err != nil {
				t.Fatal(err)
			}

			tc.recover(t, in.dir, in.exe)
			if exists(besidePaths[0]) || exists(tgt.backup) || exists(tgt.record) {
				t.Fatalf("retry after clearing compound fault did not retire backups/record: beside=%v backup=%v record=%v",
					exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
			}
			for _, ver := range []string{"9.9.9", "9.9.8"} {
				var failed *FailedHereError
				if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
					t.Fatalf("recovery after compound rollback fault forgot %s: %v", ver, err)
				}
			}
		})
	}
}

func TestH11D04Control20_UnreadableFailedRecordRefusesBothAdmissionGatesUntilReadable(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveBarred := durabilityArchive(t, platform, "release-9.9.8")
	archiveNewer := durabilityArchive(t, platform, "release-9.9.10")
	in := rig.install(t, archiveBarred)
	tgt := targetForTest(t, in.exe)
	origBytes, err := os.ReadFile(in.exe)
	if err != nil {
		t.Fatal(err)
	}

	blockPathWithDir(t, tgt.highest)
	olderRaw, err := json.Marshal(failedUpdate{
		Version:   "9.9.8",
		NewSHA256: sha256hex([]byte("old-bad-9.9.8")),
		At:        time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt.failed, olderRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(tgt.failed, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(tgt.failed, 0o644); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("restore permissions on %s: %v", tgt.failed, err)
		}
	})
	if _, probeErr := os.ReadFile(tgt.failed); probeErr == nil {
		t.Skip("process bypasses chmod 0000 read refusal (root); covered by Control 20 seam")
	}

	for _, tc := range []struct {
		ver     string
		archive []byte
	}{
		{"9.9.8", archiveBarred},
		{"9.9.10", archiveNewer},
	} {
		c, fetched := rig.offered(t, in, tc.ver, tc.archive)
		err := c.applyTo(context.Background(), in.exe)
		if err == nil {
			t.Fatalf("applyTo(%s) succeeded while %s was unreadable", tc.ver, tgt.failed)
		}
		var failedHere *FailedHereError
		if errors.As(err, &failedHere) {
			t.Fatalf("applyTo(%s) misclassified unreadable %s as *FailedHereError: %v", tc.ver, tgt.failed, err)
		}
		if len(fetched()) != 0 {
			t.Fatalf("applyTo(%s) downloaded release while %s was unreadable: %v", tc.ver, tgt.failed, fetched())
		}
	}

	swapCalled := false
	if _, err := tgt.replaceChecked(sha256hex([]byte("candidate-9.9.8")), "9.9.8", nil, func(string) error {
		swapCalled = true
		return nil
	}); err == nil {
		t.Fatalf("replaceChecked(9.9.8) succeeded while %s was unreadable", tgt.failed)
	} else {
		var failedHere *FailedHereError
		if errors.As(err, &failedHere) {
			t.Fatalf("replaceChecked(9.9.8) misclassified unreadable %s as *FailedHereError: %v", tgt.failed, err)
		}
	}
	if swapCalled {
		t.Fatal("replaceChecked invoked swap while tgt.failed was unreadable")
	}
	if gotExe, err := os.ReadFile(in.exe); err != nil || string(gotExe) != string(origBytes) {
		t.Fatalf("installed binary changed while tgt.failed was unreadable: err=%v", err)
	}

	if err := os.Chmod(tgt.failed, 0o644); err != nil {
		t.Fatal(err)
	}
	cBarred, fetchedBarred := rig.offered(t, in, "9.9.8", archiveBarred)
	var failedHere *FailedHereError
	if err := cBarred.applyTo(context.Background(), in.exe); !errors.As(err, &failedHere) || failedHere.Version != "9.9.8" {
		t.Fatalf("after recovery, applyTo(9.9.8) want *FailedHereError, got %v", err)
	}
	if len(fetchedBarred()) != 0 {
		t.Fatalf("after recovery, barred 9.9.8 fetched URLs: %v", fetchedBarred())
	}

	cNewer, _ := rig.offered(t, in, "9.9.10", archiveNewer)
	if err := cNewer.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("after recovery, applyTo(9.9.10) failed: %v", err)
	}
}

func TestH11D04Control21_PrePublicationCleanupFailureRetainsRecordWithBackupUntilSettled(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	in := rig.install(t, contractArchive(t, platform))
	tgt := targetForTest(t, in.exe)
	origBytes, err := os.ReadFile(in.exe)
	if err != nil {
		t.Fatal(err)
	}
	names := installedBeside(platform)
	if len(names) == 0 {
		t.Fatal("expected at least one beside file on desktop platform")
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(in.exe), names[0]), []byte("previous "+names[0]), 0o755); err != nil {
		t.Fatal(err)
	}
	backupDir := besideBackup(tgt, names[0])
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(backupDir, "blocker")
	if err := os.WriteFile(blocker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Remove(blocker)
		_ = os.Remove(backupDir)
	})

	if err := in.apply(); err == nil {
		t.Fatal("expected pre-publication apply failure when beside backup path is a non-empty directory")
	}
	if gotExe, err := os.ReadFile(in.exe); err != nil || string(gotExe) != string(origBytes) {
		t.Fatalf("pre-publication failure modified installed binary: err=%v", err)
	}
	if !exists(backupDir) || !exists(tgt.backup) || !exists(tgt.record) {
		t.Fatalf("pre-publication cleanup failure must retain beside backup, backup, and record together: beside=%v backup=%v record=%v",
			exists(backupDir), exists(tgt.backup), exists(tgt.record))
	}

	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	writeBootMarkerAt(in.dir, in.exe)
	if exists(backupDir) || exists(tgt.backup) || exists(tgt.record) {
		t.Fatalf("later boot after clearing pre-publication obstacle did not settle state: beside=%v backup=%v record=%v",
			exists(backupDir), exists(tgt.backup), exists(tgt.record))
	}
	if gotExe, err := os.ReadFile(in.exe); err != nil || string(gotExe) != string(origBytes) {
		t.Fatalf("installed binary changed during settlement: err=%v", err)
	}
}
