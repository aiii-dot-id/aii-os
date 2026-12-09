package updates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestH11D04Control11d_WriteBootMarkerExecutablePathFailure(t *testing.T) {
	rig := newHelperRig(t)
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)
	markerPath := filepath.Join(in.dir, markerFile)

	origExe := executablePath
	executablePath = func() (string, error) {
		return "", errors.New("injected os.Executable failure")
	}
	t.Cleanup(func() { executablePath = origExe })

	WriteBootMarker(in.dir)

	if _, err := os.Stat(markerPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("WriteBootMarker wrote %s despite os.Executable failure (stat err=%v)", markerPath, err)
	}
	if _, err := os.Stat(tgt.record); err != nil {
		t.Fatalf("pending record %s was disturbed on os.Executable failure: %v", tgt.record, err)
	}
	if _, err := os.Stat(tgt.backup); err != nil {
		t.Fatalf("backup %s was disturbed on os.Executable failure: %v", tgt.backup, err)
	}
}

func TestH11D04Control14d2_VerifiedArchiveLockReleaseThenCancel(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveB := durabilityArchive(t, platform, "release-14d2-B")

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS(rig.trust)); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "aii")
	if err := os.WriteFile(exe, []byte("original binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	in := &helperInstall{dir: dir, exe: exe}
	tgt := targetForTest(t, exe)

	unlock, err := lockTarget(tgt)
	if err != nil {
		t.Fatalf("acquire target lock: %v", err)
	}

	cBusy, _ := rig.offered(t, in, "9.9.9", archiveB)
	if busyErr := cBusy.applyTo(context.Background(), exe); !errors.Is(busyErr, ErrAlreadyApplying) {
		unlock()
		t.Fatalf("expected ErrAlreadyApplying while tgt.lock held, got: %v", busyErr)
	}
	if exists(tgt.highest) {
		unlock()
		t.Fatalf("tgt.highest committed while tgt.lock was held")
	}

	unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, _ := rig.offered(t, in, "9.9.9", archiveB)
	c.afterVerified = func() {
		cancel()
	}

	applyErr := c.applyTo(ctx, exe)
	if !errors.Is(applyErr, context.Canceled) {
		t.Fatalf("expected context.Canceled at afterVerified, got: %v", applyErr)
	}
	assertApplyFile(t, exe, "original binary")
	if _, err := os.Stat(tgt.record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected pending record after pre-swap cancel: %v", err)
	}
	h, ok := tgt.readHighest()
	if !ok || h.Version != "9.9.9" {
		t.Fatalf("tgt.highest did not durably commit 9.9.9 before cancel: ok=%v h=%+v", ok, h)
	}
}

func TestH11D04Control14fSeam_LaunchImageMismatchAndErrorAndBundleSwap(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attempts int
		probeRes bool
		probeErr error
	}{
		{"mismatch_attempts0", 0, false, nil},
		{"mismatch_attempts1", 1, false, nil},
		{"error_attempts0", 0, false, errors.New("injected /proc/self/exe read failure")},
		{"error_attempts1", 1, false, errors.New("injected /proc/self/exe read failure")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rig := newHelperRig(t)
			in, _ := besideInstall(t, rig)
			tgt := targetForTest(t, in.exe)
			markerPath := filepath.Join(in.dir, markerFile)

			if tc.attempts > 0 {
				pend, present, err := readRecord(tgt.record)
				if err != nil || !present {
					t.Fatalf("read record: present=%v err=%v", present, err)
				}
				pend.Attempts = tc.attempts
				if err := writeRecord(tgt.record, pend); err != nil {
					t.Fatal(err)
				}
			}
			beforeRec, err := os.ReadFile(tgt.record)
			if err != nil {
				t.Fatal(err)
			}
			beforeExe, err := os.ReadFile(in.exe)
			if err != nil {
				t.Fatal(err)
			}
			beforeBak, err := os.ReadFile(tgt.backup)
			if err != nil {
				t.Fatal(err)
			}

			origProbe := runningImageMatchesTarget
			runningImageMatchesTarget = func(target) (bool, error) {
				return tc.probeRes, tc.probeErr
			}
			t.Cleanup(func() { runningImageMatchesTarget = origProbe })

			if restored := checkRollbackAt(in.dir, in.exe); restored != "" {
				t.Fatalf("checkRollbackAt rolled back despite launch-image refusal: %q", restored)
			}
			writeBootMarkerAt(in.dir, in.exe)

			if _, err := os.Stat(markerPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("writeBootMarkerAt wrote %s despite launch-image refusal (err=%v)", markerPath, err)
			}
			afterRec, err := os.ReadFile(tgt.record)
			if err != nil || !bytes.Equal(beforeRec, afterRec) {
				t.Fatalf("tgt.record mutated on launch-image refusal: err=%v\nbefore=%s\nafter=%s", err, beforeRec, afterRec)
			}
			afterExe, err := os.ReadFile(in.exe)
			if err != nil || !bytes.Equal(beforeExe, afterExe) {
				t.Fatalf("target binary mutated on launch-image refusal: err=%v", err)
			}
			afterBak, err := os.ReadFile(tgt.backup)
			if err != nil || !bytes.Equal(beforeBak, afterBak) {
				t.Fatalf("backup mutated on launch-image refusal: err=%v", err)
			}
		})
	}

	t.Run("bundle_resource_only_swap_rejects_stale_marker", func(t *testing.T) {
		root := t.TempDir()
		dataDir := filepath.Join(root, "data")
		if err := os.MkdirAll(dataDir, 0o755); err != nil {
			t.Fatal(err)
		}
		bundlePath, exePath := makeFakeBundle(t, root, "AII OS.app", "same-macho-v1")
		tgt := targetAt(exePath)
		hashBefore, err := imageHash(tgt.path)
		if err != nil {
			t.Fatal(err)
		}

		markerPath := filepath.Join(dataDir, markerFile)
		oldMarker, err := json.Marshal(bootMarkerPayload{SwapID: "swap-1", NewSHA256: hashBefore})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(markerPath, oldMarker, 0o644); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(bundlePath, "Contents", "Info.plist"), []byte("updated-plist-v2"), 0o644); err != nil {
			t.Fatal(err)
		}
		hashAfter, err := imageHash(tgt.path)
		if err != nil {
			t.Fatal(err)
		}
		if hashAfter == hashBefore {
			t.Fatalf("rig: expected bundle hash to change after Info.plist edit")
		}
		pend := updatePending{Version: "9.9.10", SwapID: "swap-2", NewSHA256: hashAfter}
		covered, err := bootMarkerCovers(markerPath, tgt, pend)
		if err != nil {
			t.Fatalf("bootMarkerCovers error: %v", err)
		}
		if covered {
			t.Fatalf("stale boot marker for swap-1/hashBefore wrongly covered resource-only bundle swap-2/hashAfter")
		}
	})
}

func TestH11D04Control15aSeam_InjectedENOSPCFallback(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "enospc-A")
	archiveB := durabilityArchive(t, platform, "enospc-B")
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)

	origWrite := writeFailedFile
	writeFailedFile = func(path string, data []byte, perm os.FileMode) error {
		return syscall.ENOSPC
	}
	t.Cleanup(func() { writeFailedFile = origWrite })

	if restored := failedBoots(in); restored == "" {
		t.Fatal("two failed boots did not roll back 9.9.9 under injected ENOSPC")
	}
	assertApplyFile(t, in.exe, "old binary")
	if _, err := os.Stat(tgt.record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tgt.record %s should have been renamed to tgt.failed, stat err=%v", tgt.record, err)
	}
	if _, err := os.Stat(tgt.failed); err != nil {
		t.Fatalf("tgt.failed %s missing after ENOSPC rename fallback: %v", tgt.failed, err)
	}

	writeFailedFile = origWrite

	againA, fetchedA := rig.offered(t, in, "9.9.9", archiveA)
	err := againA.applyTo(context.Background(), in.exe)
	var failedErr *FailedHereError
	if !errors.As(err, &failedErr) || failedErr.Version != "9.9.9" {
		t.Fatalf("expected *FailedHereError for 9.9.9 after ENOSPC rename, got: %v", err)
	}
	if len(fetchedA()) != 0 {
		t.Fatalf("refused 9.9.9 fetched URLs: %v", fetchedA())
	}

	offerB, fetchedB := rig.offered(t, in, "9.9.10", archiveB)
	if err := offerB.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("newer release 9.9.10 failed after ENOSPC rename bar on 9.9.9: %v", err)
	}
	if len(fetchedB()) == 0 {
		t.Fatal("expected 9.9.10 to download and install")
	}
}

func TestH11D04Control15dRev_ReverseOrderRenameGuard(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveOlder := durabilityArchive(t, platform, "rev-9.9.9")
	archiveHigher := durabilityArchive(t, platform, "rev-9.9.10")
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)

	blockPathWithDir(t, tgt.highest)

	higherBar := failedUpdate{
		Version:   "9.9.10",
		NewSHA256: "higher-sha-10",
		At:        time.Now().UTC().Add(-time.Minute),
	}
	rawHigher, err := json.Marshal(higherBar)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt.failed, rawHigher, 0o644); err != nil {
		t.Fatal(err)
	}
	pend, present, err := readRecord(tgt.record)
	if err != nil || !present {
		t.Fatalf("read record: present=%v err=%v", present, err)
	}
	pend.CarriedFailed = []failedUpdate{higherBar}
	if err := writeRecord(tgt.record, pend); err != nil {
		t.Fatal(err)
	}

	origWrite := writeFailedFile
	writeFailedFile = func(path string, data []byte, perm os.FileMode) error {
		return syscall.ENOSPC
	}
	t.Cleanup(func() { writeFailedFile = origWrite })

	if restored := failedBoots(in); restored == "" {
		t.Fatal("rollback of 9.9.9 did not complete")
	}
	assertApplyFile(t, in.exe, "old binary")

	rawFailed, err := os.ReadFile(tgt.failed)
	if err != nil {
		t.Fatalf("read tgt.failed: %v", err)
	}
	var top failedUpdate
	if err := json.Unmarshal(rawFailed, &top); err != nil {
		t.Fatalf("unmarshal tgt.failed: %v", err)
	}
	if top.Version != "9.9.10" {
		t.Fatalf("reverse-order rename overwrote primary 9.9.10 with %q (raw=%s)", top.Version, rawFailed)
	}

	if _, err := os.Stat(tgt.record); err != nil {
		t.Fatalf("tgt.record %s should stay on disk when rename guard refuses overwrite: %v", tgt.record, err)
	}

	for _, tc := range []struct {
		ver     string
		archive []byte
	}{
		{"9.9.10", archiveHigher},
		{"9.9.9", archiveOlder},
	} {
		offer, fetched := rig.offered(t, in, tc.ver, tc.archive)
		err := offer.applyTo(context.Background(), in.exe)
		var failedErr *FailedHereError
		if !errors.As(err, &failedErr) || failedErr.Version != tc.ver {
			t.Fatalf("expected *FailedHereError for %s, got: %v", tc.ver, err)
		}
		if len(fetched()) != 0 {
			t.Fatalf("refused %s fetched URLs: %v", tc.ver, fetched())
		}
	}
}

func TestH11D04Control15e_RenamedUnsyncedSyncDirFailure(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "syncfail-A")
	archiveB := durabilityArchive(t, platform, "syncfail-B")
	in, _ := besideInstall(t, rig)
	tgt := targetForTest(t, in.exe)

	var logMu sync.Mutex
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&syncWriter{mu: &logMu, buf: &logBuf})
	t.Cleanup(func() { log.SetOutput(origOut) })

	origWrite := writeFailedFile
	origSync := syncDirFunc
	writeFailedFile = func(path string, data []byte, perm os.FileMode) error {
		return errors.New("injected-failed-write-enospc")
	}
	syncDirFunc = func(dir string) error {
		if filepath.Clean(dir) == filepath.Clean(filepath.Dir(tgt.failed)) {
			return errors.New("injected-syncdir-eio")
		}
		return origSync(dir)
	}
	t.Cleanup(func() {
		writeFailedFile = origWrite
		syncDirFunc = origSync
	})

	if restored := failedBoots(in); restored == "" {
		t.Fatal("rollback of 9.9.9 did not complete")
	}
	assertApplyFile(t, in.exe, "old binary")
	if _, err := os.Stat(tgt.record); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("tgt.record %s should be absent after rename, stat err=%v", tgt.record, err)
	}
	if _, err := os.Stat(tgt.failed); err != nil {
		t.Fatalf("tgt.failed %s missing after unsynced rename: %v", tgt.failed, err)
	}

	logMu.Lock()
	logged := logBuf.String()
	logMu.Unlock()
	if !strings.Contains(logged, "injected-failed-write-enospc") || !strings.Contains(logged, "injected-syncdir-eio") || !strings.Contains(logged, "durability across power loss is unproven") {
		t.Fatalf("expected distinct failedBarRenamedUnsynced warning naming write and sync errors, got:\n%s", logged)
	}

	writeFailedFile = origWrite
	syncDirFunc = origSync

	offerA, fetchedA := rig.offered(t, in, "9.9.9", archiveA)
	err := offerA.applyTo(context.Background(), in.exe)
	var failedErr *FailedHereError
	if !errors.As(err, &failedErr) || failedErr.Version != "9.9.9" {
		t.Fatalf("expected *FailedHereError for 9.9.9 after unsynced rename, got: %v", err)
	}
	if len(fetchedA()) != 0 {
		t.Fatalf("refused 9.9.9 fetched URLs: %v", fetchedA())
	}

	offerB, fetchedB := rig.offered(t, in, "9.9.10", archiveB)
	if err := offerB.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("9.9.10 failed after unsynced rename bar on 9.9.9: %v", err)
	}
	if len(fetchedB()) == 0 {
		t.Fatal("expected 9.9.10 to download and install")
	}
}

type syncWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestH11D04Control15bExport_EmitActual023Artifacts(t *testing.T) {
	outDir := os.Getenv("AII_TEST_EXPORT_V022_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	} else if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveB := durabilityArchive(t, platform, "export-9.9.10")

	in1, _ := besideInstall(t, rig)
	tgt1 := targetForTest(t, in1.exe)
	if restored := failedBoots(in1); restored == "" {
		t.Fatal("export 1: rollback of 9.9.9 failed")
	}
	singleBytes, err := os.ReadFile(tgt1.failed)
	if err != nil {
		t.Fatalf("export 1 read tgt.failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "single-written.failed.json"), singleBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	in2, _ := besideInstall(t, rig)
	tgt2 := targetForTest(t, in2.exe)
	blockPathWithDir(t, tgt2.highest)
	if restored := failedBoots(in2); restored == "" {
		t.Fatal("export 2: rollback of 9.9.9 failed")
	}
	offer10, _ := rig.offered(t, in2, "9.9.10", archiveB)
	if err := offer10.applyTo(context.Background(), in2.exe); err != nil {
		t.Fatalf("export 2: apply 9.9.10: %v", err)
	}
	if restored := failedBoots(in2); restored == "" {
		t.Fatal("export 2: rollback of 9.9.10 failed")
	}
	multiBytes, err := os.ReadFile(tgt2.failed)
	if err != nil {
		t.Fatalf("export 2 read tgt.failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "multi-written.failed.json"), multiBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	in3, _ := besideInstall(t, rig)
	tgt3 := targetForTest(t, in3.exe)
	origWrite := writeFailedFile
	writeFailedFile = func(path string, data []byte, perm os.FileMode) error {
		return syscall.ENOSPC
	}
	restored3 := failedBoots(in3)
	writeFailedFile = origWrite
	if restored3 == "" {
		t.Fatal("export 3: ENOSPC rollback of 9.9.9 failed")
	}
	renamedBytes, err := os.ReadFile(tgt3.failed)
	if err != nil {
		t.Fatalf("export 3 read renamed tgt.failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "enospc-renamed.failed.json"), renamedBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	in4, _ := besideInstall(t, rig)
	tgt4 := targetForTest(t, in4.exe)
	blockPathWithDir(t, tgt4.failed)
	blockPathWithDir(t, tgt4.highest)
	if restored := failedBoots(in4); restored == "" {
		t.Fatal("export 4: blocked-failed rollback of 9.9.9 failed")
	}
	survivingBytes, err := os.ReadFile(tgt4.record)
	if err != nil {
		t.Fatalf("export 4 read surviving tgt.record: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "surviving-record.pending.json"), survivingBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	type v022Failed struct {
		Version   string    `json:"version"`
		NewSHA256 string    `json:"new_sha256,omitempty"`
		At        time.Time `json:"at"`
	}
	for _, tc := range []struct {
		name, wantVer string
		raw           []byte
	}{
		{"single-written.failed.json", "9.9.9", singleBytes},
		{"multi-written.failed.json", "9.9.10", multiBytes},
		{"enospc-renamed.failed.json", "9.9.9", renamedBytes},
	} {
		var f v022Failed
		if err := json.Unmarshal(tc.raw, &f); err != nil {
			t.Fatalf("v0.2.2 subset decode %s: %v", tc.name, err)
		}
		if f.Version != tc.wantVer {
			t.Fatalf("%s top-level Version=%q, want %q (raw=%s)", tc.name, f.Version, tc.wantVer, tc.raw)
		}
	}
}

func TestH11D04Control18Seam_FailedRecordReadErrorPreservesOlderBarAcrossMergeAndRetry(t *testing.T) {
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

	origRead := readFailedFile
	readFailedFile = func(path string) ([]byte, error) {
		if path == tgt.failed {
			return nil, syscall.EACCES
		}
		return origRead(path)
	}
	t.Cleanup(func() { readFailedFile = origRead })

	if rolled := checkRollbackAt(in.dir, in.exe); rolled == "" {
		t.Fatal("expected rollback of 9.9.9")
	}

	gotRaw, err := os.ReadFile(tgt.failed)
	if err != nil || !bytes.Equal(gotRaw, olderRaw) {
		t.Fatalf("read error overwrote existing tgt.failed: err=%v got=%s want=%s", err, gotRaw, olderRaw)
	}
	if !exists(tgt.record) {
		t.Fatal("tgt.record was not retained when tgt.failed returned a read error")
	}

	readFailedFile = origRead
	checkRollbackAt(in.dir, in.exe)
	if exists(tgt.record) {
		t.Fatalf("retry after read error cleared did not retire %s", tgt.record)
	}
	for _, ver := range []string{"9.9.9", "9.9.8"} {
		var failed *FailedHereError
		if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
			t.Fatalf("merged tgt.failed after retry lost %s: %v", ver, err)
		}
	}
	entries, corrupt, present, readErr := tgt.readFailedEntries()
	if !present || readErr != nil || corrupt || len(entries) != 2 || entries[0].Version != "9.9.9" || entries[1].Version != "9.9.8" {
		t.Fatalf("unexpected merged entries after retry: entries=%+v readErr=%v corrupt=%v present=%v", entries, readErr, corrupt, present)
	}
}

func TestH11D04Control19Seam_CompoundRollbackWithdrawalAndFailedReadPreservesBothBars(t *testing.T) {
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

			origRead := readFailedFile
			readFailedFile = func(path string) ([]byte, error) {
				if path == tgt.failed {
					return nil, syscall.EACCES
				}
				return origRead(path)
			}
			t.Cleanup(func() { readFailedFile = origRead })

			if rolled := checkRollbackAt(in.dir, in.exe); rolled == "" {
				t.Fatal("expected rollback of 9.9.9")
			}
			if gotExe, err := os.ReadFile(in.exe); err != nil || !bytes.Equal(gotExe, origBytes) {
				t.Fatalf("previous binary not restored: err=%v", err)
			}
			if !exists(besidePaths[0]) || !exists(tgt.backup) || !exists(tgt.record) {
				t.Fatalf("compound rollback fault must keep beside backup, backup, and record: beside=%v backup=%v record=%v",
					exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
			}

			readFailedFile = origRead
			if gotRaw, err := os.ReadFile(tgt.failed); err != nil || !bytes.Equal(gotRaw, olderRaw) {
				t.Fatalf("compound fault overwrote tgt.failed: err=%v got=%s want=%s", err, gotRaw, olderRaw)
			}
			if err := os.Remove(blocker); err != nil {
				t.Fatal(err)
			}

			tc.recover(t, in.dir, in.exe)
			if exists(besidePaths[0]) || exists(tgt.backup) || exists(tgt.record) {
				t.Fatalf("retry after clearing compound fault left state behind: beside=%v backup=%v record=%v",
					exists(besidePaths[0]), exists(tgt.backup), exists(tgt.record))
			}
			for _, ver := range []string{"9.9.9", "9.9.8"} {
				var failed *FailedHereError
				if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
					t.Fatalf("recovery after compound fault lost %s: %v", ver, err)
				}
			}
		})
	}
}

func TestH11D04Control20Seam_UnreadableFailedRecordReturnsTypedErrorAtBothAdmissionGates(t *testing.T) {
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

	origRead := readFailedFile
	readFailedFile = func(path string) ([]byte, error) {
		if path == tgt.failed {
			return nil, syscall.EACCES
		}
		return origRead(path)
	}
	t.Cleanup(func() { readFailedFile = origRead })

	cBarred, fetchedBarred := rig.offered(t, in, "9.9.8", archiveBarred)
	err = cBarred.applyTo(context.Background(), in.exe)
	var unreadable *FailedRecordUnreadableError
	var failedHere *FailedHereError
	if !errors.As(err, &unreadable) || !errors.Is(err, syscall.EACCES) || errors.As(err, &failedHere) {
		t.Fatalf("applyTo(9.9.8) want *FailedRecordUnreadableError wrapping EACCES (not *FailedHereError), got: %v", err)
	}
	if len(fetchedBarred()) != 0 {
		t.Fatalf("applyTo(9.9.8) fetched URLs while tgt.failed unreadable: %v", fetchedBarred())
	}

	swapCalled := false
	_, err = tgt.replaceChecked(sha256hex([]byte("candidate-9.9.8")), "9.9.8", nil, func(string) error {
		swapCalled = true
		return nil
	})
	if !errors.As(err, &unreadable) || !errors.Is(err, syscall.EACCES) || errors.As(err, &failedHere) || swapCalled {
		t.Fatalf("replaceChecked(9.9.8) want *FailedRecordUnreadableError wrapping EACCES and swapCalled=false, got err=%v swapCalled=%v", err, swapCalled)
	}
	if gotExe, err := os.ReadFile(in.exe); err != nil || !bytes.Equal(gotExe, origBytes) {
		t.Fatalf("installed binary changed while tgt.failed unreadable: err=%v", err)
	}

	readFailedFile = origRead
	cBarred2, fetchedBarred2 := rig.offered(t, in, "9.9.8", archiveBarred)
	if err := cBarred2.applyTo(context.Background(), in.exe); !errors.As(err, &failedHere) || failedHere.Version != "9.9.8" || len(fetchedBarred2()) != 0 {
		t.Fatalf("after recovery, applyTo(9.9.8) want *FailedHereError with 0 fetches, got err=%v fetched=%v", err, fetchedBarred2())
	}
	cNewer, _ := rig.offered(t, in, "9.9.10", archiveNewer)
	if err := cNewer.applyTo(context.Background(), in.exe); err != nil {
		t.Fatalf("after recovery, applyTo(9.9.10) failed: %v", err)
	}
}

func TestH11D04Control23Seam_CoveredLegacyMarkerUnreadableExeFailsClosed(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archive := durabilityArchive(t, platform, "release-9.9.9")
	in := rig.install(t, archive)
	tgt := targetForTest(t, in.exe)
	origExe, err := os.ReadFile(in.exe)
	if err != nil {
		t.Fatal(err)
	}
	blockPathWithDir(t, tgt.highest)
	t.Cleanup(func() { unblockDir(t, tgt.highest) })

	c, _ := rig.offered(t, in, "9.9.9", archive)
	if err := c.applyTo(context.Background(), in.exe); err != nil {
		t.Fatal(err)
	}
	checkRollbackAt(in.dir, in.exe)
	if err := os.WriteFile(in.exe, origExe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in.dir, markerFile), []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}

	origHash := readImageHash
	readImageHash = func(path string) (string, error) {
		if path == tgt.path {
			return "", syscall.EACCES
		}
		return origHash(path)
	}
	t.Cleanup(func() { readImageHash = origHash })

	checkRollbackAt(in.dir, in.exe)
	if !exists(tgt.backup) || !exists(tgt.record) {
		t.Fatalf("I1 seam withdrew backup=%v or record=%v while exePath unreadable", !exists(tgt.backup), !exists(tgt.record))
	}

	readImageHash = origHash
	checkRollbackAt(in.dir, in.exe)
	if exists(tgt.backup) || exists(tgt.record) {
		t.Fatalf("I1 seam did not settle once readable: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
	}
	var failed *FailedHereError
	if err := tgt.refusedHere("9.9.9"); !errors.As(err, &failed) || failed.Version != "9.9.9" {
		t.Fatalf("I1 seam forgot 9.9.9 after settling restored image: %v", err)
	}
}

func TestH11D04Control24Seam_UnreadableExeBoot1AndBoot2FailClosed(t *testing.T) {
	for _, att := range []int{0, 1} {
		name := "I2_boot1_att0"
		if att == 1 {
			name = "I3_boot2_att1"
		}
		t.Run(name, func(t *testing.T) {
			rig := newHelperRig(t)
			platform := packagefmt.HostPlatform()
			archive := durabilityArchive(t, platform, "release-9.9.9")
			in := rig.install(t, archive)
			tgt := targetForTest(t, in.exe)

			c, _ := rig.offered(t, in, "9.9.9", archive)
			if err := c.applyTo(context.Background(), in.exe); err != nil {
				t.Fatal(err)
			}
			if att == 1 {
				checkRollbackAt(in.dir, in.exe)
			}
			wantExe, err := os.ReadFile(in.exe)
			if err != nil {
				t.Fatal(err)
			}

			origHash := readImageHash
			readImageHash = func(path string) (string, error) {
				if path == tgt.path || path == tgt.exe {
					return "", syscall.EACCES
				}
				return origHash(path)
			}
			t.Cleanup(func() { readImageHash = origHash })

			if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
				t.Fatalf("%s rolled back unreadable exePath: %q", name, rolled)
			}
			if !exists(tgt.backup) || !exists(tgt.record) {
				t.Fatalf("%s withdrew state while exePath unreadable: backup=%v record=%v", name, exists(tgt.backup), exists(tgt.record))
			}
			got, ok, err := readRecord(tgt.record)
			if !ok || err != nil || got.Attempts != att {
				t.Fatalf("%s mutated Attempts from %d to %d (ok=%v err=%v)", name, att, got.Attempts, ok, err)
			}
			afterExe, err := os.ReadFile(in.exe)
			if err != nil || !bytes.Equal(afterExe, wantExe) {
				t.Fatalf("%s modified unreadable exePath: err=%v", name, err)
			}
		})
	}
}

func TestH11D04Control25Seam_RollBackUnsettledPreMutationWriteFailureSplit(t *testing.T) {
	t.Run("bare_25a_pre_rename_and_25b_post_rename_sync_failure", func(t *testing.T) {
		for _, postRename := range []bool{false, true} {
			mode := "25a_pre_rename_refusal"
			if postRename {
				mode = "25b_post_rename_dir_sync_failure"
			}
			t.Run(mode, func(t *testing.T) {
				rig := newHelperRig(t)
				platform := packagefmt.HostPlatform()
				archive := contractArchive(t, platform)
				in := rig.install(t, archive)
				tgt := targetForTest(t, in.exe)
				names := installedBeside(platform)
				if len(names) == 0 {
					t.Fatal("expected at least one beside file")
				}
				compPath := filepath.Join(filepath.Dir(in.exe), names[0])
				if err := os.WriteFile(compPath, []byte("prev-"+names[0]), 0o755); err != nil {
					t.Fatal(err)
				}
				blockPathWithDir(t, tgt.highest)
				t.Cleanup(func() { unblockDir(t, tgt.highest) })
				seedOlderFailedFile(t, tgt, "9.9.8")
				origFailedBytes, err := os.ReadFile(tgt.failed)
				if err != nil {
					t.Fatal(err)
				}

				c, _ := rig.offered(t, in, "9.9.9", archive)
				if err := c.applyTo(context.Background(), in.exe); err != nil {
					t.Fatal(err)
				}
				newExeBytes, err := os.ReadFile(in.exe)
				if err != nil {
					t.Fatal(err)
				}
				newCompBytes, err := os.ReadFile(compPath)
				if err != nil {
					t.Fatal(err)
				}
				bakBytes, err := os.ReadFile(tgt.backup)
				if err != nil {
					t.Fatal(err)
				}

				origWriteRec := writeRecordFile
				writeRecordFile = func(path string, data []byte, perm os.FileMode) (bool, error) {
					if path == tgt.record {
						if postRename {
							if pub, werr := atomicfile.WriteReplace(path, data, perm); werr != nil {
								return pub, werr
							}
							return true, syscall.EIO
						}
						return false, syscall.EIO
					}
					return origWriteRec(path, data, perm)
				}
				t.Cleanup(func() { writeRecordFile = origWriteRec })

				if rolled := rollBackUnsettledAt(in.dir, in.exe); rolled != "" {
					t.Fatalf("%s expected RollBackUnsettled to refuse before mutation, got %q", mode, rolled)
				}
				writeRecordFile = origWriteRec

				if got, err := os.ReadFile(in.exe); err != nil || !bytes.Equal(got, newExeBytes) {
					t.Fatalf("%s modified exePath: err=%v", mode, err)
				}
				if got, err := os.ReadFile(compPath); err != nil || !bytes.Equal(got, newCompBytes) {
					t.Fatalf("%s modified companion bytes before mutation gate: err=%v", mode, err)
				}
				if got, err := os.ReadFile(tgt.failed); err != nil || !bytes.Equal(got, origFailedBytes) {
					t.Fatalf("%s modified prior tgt.failed: err=%v", mode, err)
				}
				if got, err := os.ReadFile(tgt.backup); err != nil || !bytes.Equal(got, bakBytes) {
					t.Fatalf("%s modified backup: err=%v", mode, err)
				}

				rec, ok, err := readRecord(tgt.record)
				if !ok || err != nil || rec.Attempts != 0 {
					t.Fatalf("%s unexpected record after refusal: ok=%v err=%v att=%d phase=%q", mode, ok, err, rec.Attempts, rec.Phase)
				}
				if !postRename {
					if rec.Phase != "" {
						t.Fatalf("25a expected Phase==\"\" on disk, got %q", rec.Phase)
					}
					if rollbackArmedAt(in.dir, in.exe) {
						t.Fatal("25a armed rollback after pre-rename refusal")
					}

					if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
						t.Fatalf("25a next CheckRollback unexpectedly rolled back: %q", rolled)
					}
					rec2, ok, err := readRecord(tgt.record)
					if !ok || err != nil || rec2.Attempts != 1 {
						t.Fatalf("25a next CheckRollback want Attempts=1, got ok=%v err=%v att=%d", ok, err, rec2.Attempts)
					}
					if got, err := os.ReadFile(in.exe); err != nil || !bytes.Equal(got, newExeBytes) {
						t.Fatalf("25a next CheckRollback changed NEW binary: err=%v", err)
					}
				} else {
					if rec.Phase != phaseRollbackStarted {
						t.Fatalf("25b expected Phase==%q on disk, got %q", phaseRollbackStarted, rec.Phase)
					}
					if !rollbackArmedAt(in.dir, in.exe) {
						t.Fatal("25b expected rollbackArmedAt==true when Phase==rollback_started stands on disk")
					}

					clearBootSessionForTest(in.dir, tgt.path)
					if rolled := checkRollbackAt(in.dir, in.exe); rolled == "" {
						t.Fatal("25b fresh CheckRollback did not finish rollback for Phase==rollback_started")
					}
					if got, err := os.ReadFile(in.exe); err != nil || !bytes.Equal(got, bakBytes) {
						t.Fatalf("25b fresh CheckRollback did not restore OLD binary: err=%v", err)
					}
					for _, ver := range []string{"9.9.9", "9.9.8"} {
						var failed *FailedHereError
						if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
							t.Fatalf("25b forgot failed release %s: %v", ver, err)
						}
					}
				}
			})
		}
	})

	t.Run("bundle_25a_pre_rename_and_25b_post_rename_sync_failure", func(t *testing.T) {
		for _, postRename := range []bool{false, true} {
			mode := "25a_bundle_pre_rename_refusal"
			if postRename {
				mode = "25b_bundle_post_rename_dir_sync_failure"
			}
			t.Run(mode, func(t *testing.T) {
				root := t.TempDir()
				dataDir := filepath.Join(root, "data")
				if err := os.MkdirAll(dataDir, 0o755); err != nil {
					t.Fatal(err)
				}
				bundlePath, exe := makeFakeBundle(t, root, "AII.app", "NEW-9.9.9")
				tgt := targetForTest(t, exe)
				makeFakeBundle(t, root, previousBundleName, "OLD-bundle")
				blockPathWithDir(t, tgt.highest)
				t.Cleanup(func() { unblockDir(t, tgt.highest) })
				seedOlderFailedFile(t, tgt, "9.9.8")
				origFailedBytes, err := os.ReadFile(tgt.failed)
				if err != nil {
					t.Fatal(err)
				}
				newHash, err := imageHash(bundlePath)
				if err != nil {
					t.Fatal(err)
				}
				oldHash, err := imageHash(tgt.backup)
				if err != nil {
					t.Fatal(err)
				}
				if err := writeRecord(tgt.record, updatePending{
					Attempts:     0,
					BackupSHA256: oldHash,
					NewSHA256:    newHash,
					Version:      "9.9.9",
					Owner:        ownerForTest(t, dataDir),
					SwapID:       newSwapID(),
					At:           time.Now().UTC(),
				}); err != nil {
					t.Fatal(err)
				}

				exchangeCalled := false
				origExchange := exchangeBundles
				exchangeBundles = func(a, b string) error {
					exchangeCalled = true
					tmp := a + ".swap-tmp"
					if err := os.Rename(a, tmp); err != nil {
						return err
					}
					if err := os.Rename(b, a); err != nil {
						return err
					}
					return os.Rename(tmp, b)
				}
				origWriteRec := writeRecordFile
				writeRecordFile = func(path string, data []byte, perm os.FileMode) (bool, error) {
					if path == tgt.record {
						if postRename {
							if pub, werr := atomicfile.WriteReplace(path, data, perm); werr != nil {
								return pub, werr
							}
							return true, syscall.EIO
						}
						return false, syscall.EIO
					}
					return origWriteRec(path, data, perm)
				}
				t.Cleanup(func() {
					exchangeBundles = origExchange
					writeRecordFile = origWriteRec
				})

				if rolled := rollBackUnsettledAt(dataDir, exe); rolled != "" {
					t.Fatalf("%s expected bundle RollBackUnsettled refusal before preOutcome/exchange, got %q", mode, rolled)
				}
				if exchangeCalled {
					t.Fatalf("%s invoked exchangeBundles despite writeRecord failure", mode)
				}
				if got, err := os.ReadFile(tgt.failed); err != nil || !bytes.Equal(got, origFailedBytes) {
					t.Fatalf("%s mutated prior tgt.failed before mutation gate: err=%v", mode, err)
				}
				if live, err := imageHash(bundlePath); err != nil || live != newHash {
					t.Fatalf("%s modified live bundle: err=%v", mode, err)
				}

				writeRecordFile = origWriteRec
				rec, ok, err := readRecord(tgt.record)
				if !ok || err != nil || rec.Attempts != 0 {
					t.Fatalf("%s unexpected record: ok=%v err=%v att=%d phase=%q", mode, ok, err, rec.Attempts, rec.Phase)
				}
				if !postRename {
					if rec.Phase != "" {
						t.Fatalf("25a bundle expected Phase==\"\", got %q", rec.Phase)
					}
					if rolled := checkRollbackAt(dataDir, exe); rolled != "" {
						t.Fatalf("25a bundle next CheckRollback unexpectedly rolled back: %q", rolled)
					}
					rec2, ok, err := readRecord(tgt.record)
					if !ok || err != nil || rec2.Attempts != 1 {
						t.Fatalf("25a bundle next CheckRollback want Attempts=1, got ok=%v err=%v att=%d", ok, err, rec2.Attempts)
					}
				} else {
					if rec.Phase != phaseRollbackStarted {
						t.Fatalf("25b bundle expected Phase==%q, got %q", phaseRollbackStarted, rec.Phase)
					}
					clearBootSessionForTest(dataDir, tgt.path)
					if rolled := checkRollbackAt(dataDir, exe); rolled == "" {
						t.Fatal("25b bundle fresh CheckRollback did not complete exchangeBack")
					}
					if live, err := imageHash(bundlePath); err != nil || live != oldHash {
						t.Fatalf("25b bundle did not restore OLD bundle: err=%v", err)
					}
					for _, ver := range []string{"9.9.9", "9.9.8"} {
						var failed *FailedHereError
						if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
							t.Fatalf("25b bundle forgot failed release %s: %v", ver, err)
						}
					}
				}
			})
		}
	})
}

func TestH11D04Control29Seam_TransientCompanionEIOAndRemoveRetryRootSafe(t *testing.T) {
	t.Run("installed_helper_eio_then_readable", func(t *testing.T) {
		in, tgt, name, origComp := setupCutOffCoveredMarker(t, true)

		compPath := filepath.Join(filepath.Dir(tgt.exe), name)
		besideBak := besideBackup(tgt, name)
		origRead := readBesideFile
		t.Cleanup(func() { readBesideFile = origRead })
		readBesideFile = func(p string) ([]byte, error) {
			if p == compPath {
				return nil, syscall.EIO
			}
			return origRead(p)
		}

		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback: %q", rolled)
		}
		if !exists(besideBak) || !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("EIO reading installed helper retired recovery state: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}

		readBesideFile = origRead
		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback on retry: %q", rolled)
		}
		if got, err := os.ReadFile(compPath); err != nil || !bytes.Equal(got, origComp) {
			t.Fatalf("retry did not restore original helper: got=%q want=%q err=%v", got, origComp, err)
		}
		if exists(besideBak) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("retry left recovery files behind: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("saved_backup_eio_then_readable", func(t *testing.T) {
		in, tgt, name, origComp := setupCutOffCoveredMarker(t, true)
		compPath := filepath.Join(filepath.Dir(in.exe), name)
		besideBak := besideBackup(tgt, name)
		origRead := readBesideFile
		t.Cleanup(func() { readBesideFile = origRead })
		readBesideFile = func(p string) ([]byte, error) {
			if p == besideBak {
				return nil, syscall.EIO
			}
			return origRead(p)
		}

		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback: %q", rolled)
		}
		if !exists(besideBak) || !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("EIO reading saved backup retired recovery state: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}

		readBesideFile = origRead
		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback on retry: %q", rolled)
		}
		if got, err := os.ReadFile(compPath); err != nil || !bytes.Equal(got, origComp) {
			t.Fatalf("retry did not restore original helper: got=%q want=%q err=%v", got, origComp, err)
		}
		if exists(besideBak) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("retry left recovery files behind: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("added_companion_remove_eio_then_removable", func(t *testing.T) {
		in, tgt, name, _ := setupCutOffCoveredMarker(t, false)

		compPath := filepath.Join(filepath.Dir(tgt.exe), name)
		origRemove := removeBesideFile
		t.Cleanup(func() { removeBesideFile = origRemove })
		removeBesideFile = func(p string) error {
			if p == compPath {
				return syscall.EIO
			}
			return origRemove(p)
		}

		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback: %q", rolled)
		}
		if !exists(compPath) || !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("EIO removing added companion retired recovery state: comp=%v backup=%v record=%v",
				exists(compPath), exists(tgt.backup), exists(tgt.record))
		}

		removeBesideFile = origRemove
		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback on retry: %q", rolled)
		}
		if exists(compPath) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("retry left files behind: comp=%v backup=%v record=%v",
				exists(compPath), exists(tgt.backup), exists(tgt.record))
		}
	})
}
