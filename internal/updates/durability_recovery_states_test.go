package updates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func clearBootSessionForTest(dataDir, targetPath string) {
	bootSessionsMu.Lock()
	delete(bootSessions, bootSessionKeyOf(dataDir, targetPath))
	bootSessionsMu.Unlock()
}

func runUntilReplaceStep(t *testing.T, stopAt string, fn func()) {
	t.Helper()
	type stepStop struct{}
	prev := replaceStep
	replaceStep = func(step string) {
		if step == stopAt {
			panic(stepStop{})
		}
	}
	t.Cleanup(func() { replaceStep = prev })
	defer func() {
		replaceStep = prev
		if r := recover(); r != nil {
			if _, ok := r.(stepStop); !ok {
				panic(r)
			}
		}
	}()
	fn()
}

func seedOlderFailedFile(t *testing.T, tgt target, ver string) {
	t.Helper()
	raw, err := json.Marshal(failedUpdate{
		Version:   ver,
		NewSHA256: sha256hex([]byte("old-bad-" + ver)),
		At:        time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt.failed, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestH11D04Control22_InterruptedPrePublishAndAbortedRetainedRecordNeverBarCandidate(t *testing.T) {
	t.Run("bare_beside_installed_cutoff_via_RollBackUnsettled", func(t *testing.T) {
		rig := newHelperRig(t)
		platform := packagefmt.HostPlatform()
		archive := contractArchive(t, platform)
		in := rig.install(t, archive)
		tgt := targetForTest(t, in.exe)
		names := installedBeside(platform)
		if len(names) == 0 {
			t.Fatal("expected at least one beside file on desktop platform")
		}
		origExe, err := os.ReadFile(in.exe)
		if err != nil {
			t.Fatal(err)
		}
		companionPath := filepath.Join(filepath.Dir(in.exe), names[0])
		origComp := []byte("previous-" + names[0])
		if err := os.WriteFile(companionPath, origComp, 0o755); err != nil {
			t.Fatal(err)
		}

		runUntilReplaceStep(t, "beside-installed", func() { _ = in.apply() })
		if gotExe, err := os.ReadFile(in.exe); err != nil || !bytes.Equal(gotExe, origExe) {
			t.Fatalf("S6 setup expected original binary still at %s: err=%v", in.exe, err)
		}
		if !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("S6 setup expected backup and record present: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}

		if rolled := rollBackUnsettledAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("RollBackUnsettled on S6 should settle cut-off without rolling back: got %q", rolled)
		}
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("S6 settlement left backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
		if gotComp, err := os.ReadFile(companionPath); err != nil || !bytes.Equal(gotComp, origComp) {
			t.Fatalf("S6 settlement did not restore beside file: got=%q err=%v", gotComp, err)
		}
		if err := tgt.refusedHere("9.9.9"); err != nil {
			t.Fatalf("S6 falsely barred unpublished candidate 9.9.9: %v", err)
		}

		cRetry, _ := rig.offered(t, in, "9.9.9", archive)
		if err := cRetry.applyTo(context.Background(), in.exe); err != nil {
			t.Fatalf("retry of unpublished candidate 9.9.9 failed after S6 settlement: %v", err)
		}
	})

	t.Run("bare_pre_publish_obstacle_cleared_two_check_rollbacks_S4a_S5", func(t *testing.T) {
		rig := newHelperRig(t)
		platform := packagefmt.HostPlatform()
		archive := contractArchive(t, platform)
		in := rig.install(t, archive)
		tgt := targetForTest(t, in.exe)
		names := installedBeside(platform)
		if len(names) == 0 {
			t.Fatal("expected at least one beside file")
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(in.exe), names[0]), []byte("prev-"+names[0]), 0o755); err != nil {
			t.Fatal(err)
		}
		backupDir := besideBackup(tgt, names[0])
		blockPathWithDir(t, backupDir)
		t.Cleanup(func() { unblockDir(t, backupDir) })

		cFail, _ := rig.offered(t, in, "9.9.9", archive)
		if err := cFail.applyTo(context.Background(), in.exe); err == nil {
			t.Fatal("expected pre-publish apply failure with blocked beside backup")
		}
		unblockDir(t, backupDir)

		_ = os.Remove(filepath.Join(in.dir, markerFile))

		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("first checkRollbackAt on S4a/S5 rolled back: %q", rolled)
		}
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("first checkRollbackAt on S4a/S5 did not settle pre-publish state: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("second checkRollbackAt rolled back: %q", rolled)
		}
		if err := tgt.refusedHere("9.9.9"); err != nil {
			t.Fatalf("S4a/S5 falsely barred unpublished candidate 9.9.9: %v", err)
		}
		cRetry, _ := rig.offered(t, in, "9.9.9", archive)
		if err := cRetry.applyTo(context.Background(), in.exe); err != nil {
			t.Fatalf("retry of 9.9.9 after S4a/S5 failed: %v", err)
		}
	})

	t.Run("bare_pre_publish_abort_with_prior_bar_preserves_older_and_admits_retry_S4b", func(t *testing.T) {
		rig := newHelperRig(t)
		platform := packagefmt.HostPlatform()
		archive := contractArchive(t, platform)
		in := rig.install(t, archive)
		tgt := targetForTest(t, in.exe)
		names := installedBeside(platform)
		if len(names) == 0 {
			t.Fatal("expected at least one beside file")
		}

		blockPathWithDir(t, tgt.highest)
		blockPathWithDir(t, tgt.failed)
		t.Cleanup(func() {
			unblockDir(t, tgt.highest)
			unblockDir(t, tgt.failed)
		})
		oldHash, err := imageHash(in.exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeRecord(tgt.record, updatePending{
			Attempts:     1,
			BackupSHA256: oldHash,
			NewSHA256:    sha256hex([]byte("failed-9.9.8")),
			Version:      "9.9.8",
			Owner:        ownerForTest(t, in.dir),
			At:           time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
		}); err != nil {
			t.Fatal(err)
		}

		origPub := publishBeside
		publishBeside = func(aside bool, tmp, path string) (bool, error) {
			return false, syscall.EIO
		}
		t.Cleanup(func() { publishBeside = origPub })

		cAbort, _ := rig.offered(t, in, "9.9.9", archive)
		if err := cAbort.applyTo(context.Background(), in.exe); err == nil {
			t.Fatal("expected pre-publish abort when publishBeside fails")
		}
		publishBeside = origPub

		if exists(tgt.backup) {
			t.Fatalf("expected backup withdrawn after S4b abort")
		}
		if !exists(tgt.record) {
			t.Fatalf("expected tgt.record retained to carry prior bar 9.9.8")
		}
		var failed *FailedHereError
		if err := tgt.refusedHere("9.9.8"); !errors.As(err, &failed) || failed.Version != "9.9.8" {
			t.Fatalf("S4b dropped older carried bar 9.9.8: %v", err)
		}
		if err := tgt.refusedHere("9.9.9"); err != nil {
			t.Fatalf("S4b falsely barred aborted pre-publish candidate 9.9.9: %v", err)
		}
		cRetry, _ := rig.offered(t, in, "9.9.9", archive)
		if err := cRetry.applyTo(context.Background(), in.exe); err != nil {
			t.Fatalf("S4b blocked retry of the same candidate 9.9.9: %v", err)
		}
	})

	t.Run("bundle_pre_exchange_in_slot_cutoff_B3_and_B2b", func(t *testing.T) {
		for _, mode := range []string{"check_rollback", "rollback_unsettled", "retained_with_prior_bar_B2b"} {
			t.Run(mode, func(t *testing.T) {
				root := t.TempDir()
				dataDir := filepath.Join(root, "data")
				if err := os.MkdirAll(dataDir, 0o755); err != nil {
					t.Fatal(err)
				}
				bundlePath, exe := makeFakeBundle(t, root, "AII.app", "OLD-bundle")
				tgt := targetForTest(t, exe)

				makeFakeBundle(t, root, previousBundleName, "NEW-bundle-9.9.9")
				oldHash, err := imageHash(bundlePath)
				if err != nil {
					t.Fatal(err)
				}
				newHash, err := imageHash(tgt.backup)
				if err != nil {
					t.Fatal(err)
				}
				pend := updatePending{
					Attempts:     0,
					BackupSHA256: oldHash,
					NewSHA256:    newHash,
					Version:      "9.9.9",
					Owner:        ownerForTest(t, dataDir),
					SwapID:       newSwapID(),
					At:           time.Now().UTC(),
				}
				if mode == "retained_with_prior_bar_B2b" {
					blockPathWithDir(t, tgt.highest)
					blockPathWithDir(t, tgt.failed)
					t.Cleanup(func() {
						unblockDir(t, tgt.highest)
						unblockDir(t, tgt.failed)
					})
					pend.CarriedFailed = []failedUpdate{{
						Version:   "9.9.8",
						NewSHA256: sha256hex([]byte("old-bad-9.9.8")),
						At:        time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC),
					}}
				}
				if err := writeRecord(tgt.record, pend); err != nil {
					t.Fatal(err)
				}

				switch mode {
				case "check_rollback", "retained_with_prior_bar_B2b":
					if rolled := checkRollbackAt(dataDir, exe); rolled != "" {
						t.Fatalf("B3 checkRollbackAt rolled back pre-exchange bundle: %q", rolled)
					}
					if rolled := checkRollbackAt(dataDir, exe); rolled != "" {
						t.Fatalf("second B3 checkRollbackAt rolled back: %q", rolled)
					}
				case "rollback_unsettled":
					if rolled := rollBackUnsettledAt(dataDir, exe); rolled != "" {
						t.Fatalf("B3 rollBackUnsettledAt rolled back pre-exchange bundle: %q", rolled)
					}
				}

				if exists(tgt.backup) {
					t.Fatalf("B3 left staged backup bundle behind")
				}
				if err := tgt.refusedHere("9.9.9"); err != nil {
					t.Fatalf("B3/%s falsely barred unpublished bundle 9.9.9: %v", mode, err)
				}
				if mode == "retained_with_prior_bar_B2b" {
					if !exists(tgt.record) {
						t.Fatalf("B2b dropped retained record carrying older bar 9.9.8")
					}
					var failed *FailedHereError
					if err := tgt.refusedHere("9.9.8"); !errors.As(err, &failed) || failed.Version != "9.9.8" {
						t.Fatalf("B2b dropped older carried bar 9.9.8: %v", err)
					}
				} else if exists(tgt.record) {
					t.Fatalf("B3/%s left record behind", mode)
				}
			})
		}
	})
}

func TestH11D04Control23_CompoundRollbackAtt1AndUnreadableCoveredMarker(t *testing.T) {
	t.Run("compound_rollback_unchanged_att1_R11_and_R12", func(t *testing.T) {
		for _, partialFirst := range []bool{false, true} {
			name := "direct_R11_healthy_restart"
			if partialFirst {
				name = "partial_R12_then_full_recovery"
			}
			t.Run(name, func(t *testing.T) {
				rig := newHelperRig(t)
				platform := packagefmt.HostPlatform()
				archive := contractArchive(t, platform)
				in := rig.install(t, archive)
				tgt := targetForTest(t, in.exe)
				names := installedBeside(platform)
				if len(names) == 0 {
					t.Fatal("expected at least one beside file")
				}
				origExe, err := os.ReadFile(in.exe)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(filepath.Dir(in.exe), names[0]), []byte("prev-"+names[0]), 0o755); err != nil {
					t.Fatal(err)
				}
				blockPathWithDir(t, tgt.highest)
				t.Cleanup(func() { unblockDir(t, tgt.highest) })
				seedOlderFailedFile(t, tgt, "9.9.8")

				c, _ := rig.offered(t, in, "9.9.9", archive)
				if err := c.applyTo(context.Background(), in.exe); err != nil {
					t.Fatalf("apply 9.9.9: %v", err)
				}
				if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
					t.Fatalf("Boot 1 unexpectedly rolled back: %q", rolled)
				}
				pendAtt1, ok, err := readRecord(tgt.record)
				if !ok || err != nil || pendAtt1.Attempts != 1 {
					t.Fatalf("expected Attempts=1 after Boot 1: ok=%v err=%v att=%d", ok, err, pendAtt1.Attempts)
				}

				if err := os.WriteFile(in.exe, origExe, 0o755); err != nil {
					t.Fatal(err)
				}
				obsDir := besideBackup(tgt, names[0])
				blockPathWithDir(t, obsDir)
				t.Cleanup(func() { unblockDir(t, obsDir) })
				if err := writeRecord(tgt.record, pendAtt1); err != nil {
					t.Fatal(err)
				}

				origRead := readFailedFile
				origWrite := writeFailedFile
				t.Cleanup(func() {
					readFailedFile = origRead
					writeFailedFile = origWrite
				})

				if partialFirst {

					unblockDir(t, obsDir)
					readFailedFile = func(string) ([]byte, error) { return nil, syscall.EACCES }
					writeFailedFile = func(string, []byte, os.FileMode) error { return syscall.EACCES }
					clearBootSessionForTest(in.dir, tgt.path)
					writeBootMarkerAt(in.dir, in.exe)
					if exists(tgt.backup) {
						t.Fatalf("expected backup withdrawn once obstacle cleared")
					}
					if !exists(tgt.record) {
						t.Fatalf("dropped tgt.record while tgt.failed was still EACCES")
					}
					var failed *FailedHereError
					if err := tgt.refusedHere("9.9.9"); !errors.As(err, &failed) || failed.Version != "9.9.9" {
						t.Fatalf("forgot 9.9.9 while tgt.failed was EACCES: %v", err)
					}

					readFailedFile = origRead
					writeFailedFile = origWrite
					checkRollbackAt(in.dir, in.exe)
				} else {

					unblockDir(t, obsDir)
					clearBootSessionForTest(in.dir, tgt.path)
					writeBootMarkerAt(in.dir, in.exe)
				}

				if exists(tgt.backup) || exists(tgt.record) {
					t.Fatalf("%s left backup=%v record=%v after recovery", name, exists(tgt.backup), exists(tgt.record))
				}
				for _, ver := range []string{"9.9.9", "9.9.8"} {
					var failed *FailedHereError
					if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
						t.Fatalf("%s forgot failed release %s: %v", name, ver, err)
					}
				}
			})
		}
	})

	t.Run("covered_legacy_ok_marker_unreadable_exe_I1", func(t *testing.T) {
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
		if err := os.Chmod(in.exe, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(in.exe, 0o755) })
		if _, probeErr := os.ReadFile(in.exe); probeErr == nil {
			t.Skip("process bypasses chmod 0000 read refusal (root); covered by Control 23Seam")
		}

		checkRollbackAt(in.dir, in.exe)
		if !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("I1 withdrew backup=%v or record=%v while exePath was unreadable", !exists(tgt.backup), !exists(tgt.record))
		}

		if err := os.Chmod(in.exe, 0o755); err != nil {
			t.Fatal(err)
		}
		checkRollbackAt(in.dir, in.exe)
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("I1 did not settle after readability returned: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
		var failed *FailedHereError
		if err := tgt.refusedHere("9.9.9"); !errors.As(err, &failed) || failed.Version != "9.9.9" {
			t.Fatalf("I1 forgot 9.9.9 after settling restored image: %v", err)
		}
	})
}

func TestH11D04Control24_UnreadableOrAbsentExecutableFailsClosedAndPreservesOld(t *testing.T) {
	t.Run("absent_exe_preserves_dot_old_backup_and_record_W1_W2", func(t *testing.T) {
		for _, att := range []int{0, 1} {
			name := "W1_att0"
			if att == 1 {
				name = "W2_att1"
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

				oldDot := in.exe + ".old"
				if err := os.WriteFile(oldDot, []byte("displaced-running-image"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(in.exe); err != nil {
					t.Fatal(err)
				}

				if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
					t.Fatalf("%s unexpectedly reported rollback when exePath was absent: %q", name, rolled)
				}
				if !exists(oldDot) {
					t.Fatalf("%s deleted %s while canonical exePath was absent", name, oldDot)
				}
				if exists(in.exe) {
					t.Fatalf("%s recreated/clobbered absent exePath without reading it", name)
				}
				if !exists(tgt.backup) || !exists(tgt.record) {
					t.Fatalf("%s withdrew backup=%v or record=%v while exePath was absent", name, !exists(tgt.backup), !exists(tgt.record))
				}
				got, ok, err := readRecord(tgt.record)
				if !ok || err != nil || got.Attempts != att {
					t.Fatalf("%s mutated Attempts from %d: ok=%v err=%v got=%d", name, att, ok, err, got.Attempts)
				}
			})
		}
	})

	t.Run("unreadable_exe_boot1_and_boot2_I2_I3", func(t *testing.T) {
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
				if err := os.Chmod(in.exe, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(in.exe, 0o755) })
				if _, probeErr := os.ReadFile(in.exe); probeErr == nil {
					t.Skip("process bypasses chmod 0000 read refusal (root); covered by Control 24Seam")
				}

				if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
					t.Fatalf("%s rolled back unreadable exePath: %q", name, rolled)
				}
				if !exists(tgt.backup) || !exists(tgt.record) {
					t.Fatalf("%s withdrew state while exePath was unreadable: backup=%v record=%v", name, exists(tgt.backup), exists(tgt.record))
				}
				got, ok, err := readRecord(tgt.record)
				if !ok || err != nil || got.Attempts != att {
					t.Fatalf("%s mutated Attempts from %d to %d (ok=%v err=%v)", name, att, got.Attempts, ok, err)
				}
				if err := os.Chmod(in.exe, 0o755); err != nil {
					t.Fatal(err)
				}
				afterExe, err := os.ReadFile(in.exe)
				if err != nil || !bytes.Equal(afterExe, wantExe) {
					t.Fatalf("%s modified unreadable exePath: err=%v", name, err)
				}
			})
		}
	})
}

func TestH11D04Control25_RollBackUnsettledCompoundFaultPreservesBothBars(t *testing.T) {
	t.Run("bare_R4", func(t *testing.T) {
		for _, healthyRestart := range []bool{false, true} {
			mode := "check_rollback"
			if healthyRestart {
				mode = "healthy_write_boot_marker"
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
				if err := os.WriteFile(filepath.Join(filepath.Dir(in.exe), names[0]), []byte("prev-"+names[0]), 0o755); err != nil {
					t.Fatal(err)
				}
				blockPathWithDir(t, tgt.highest)
				t.Cleanup(func() { unblockDir(t, tgt.highest) })
				seedOlderFailedFile(t, tgt, "9.9.8")

				c, _ := rig.offered(t, in, "9.9.9", archive)
				if err := c.applyTo(context.Background(), in.exe); err != nil {
					t.Fatal(err)
				}

				if err := os.WriteFile(filepath.Join(filepath.Dir(in.exe), names[0]), []byte("prev-"+names[0]), 0o755); err != nil {
					t.Fatal(err)
				}
				obsDir := besideBackup(tgt, names[0])
				blockPathWithDir(t, obsDir)
				t.Cleanup(func() { unblockDir(t, obsDir) })
				origRead := readFailedFile
				origWrite := writeFailedFile
				readFailedFile = func(string) ([]byte, error) { return nil, syscall.EACCES }
				writeFailedFile = func(string, []byte, os.FileMode) error { return syscall.EACCES }
				t.Cleanup(func() {
					readFailedFile = origRead
					writeFailedFile = origWrite
				})

				if rolled := rollBackUnsettledAt(in.dir, in.exe); rolled == "" {
					t.Fatal("RollBackUnsettled did not restore previous binary")
				}
				got, ok, err := readRecord(tgt.record)
				if !ok || err != nil {
					t.Fatalf("expected retained record after compound fault: ok=%v err=%v", ok, err)
				}
				if got.Attempts != 0 {
					t.Fatalf("uncounted RollBackUnsettled mutated Attempts to %d, want 0", got.Attempts)
				}

				unblockDir(t, obsDir)
				readFailedFile = origRead
				writeFailedFile = origWrite
				if healthyRestart {
					clearBootSessionForTest(in.dir, tgt.path)
					writeBootMarkerAt(in.dir, in.exe)
				} else {
					checkRollbackAt(in.dir, in.exe)
				}
				if exists(tgt.backup) || exists(tgt.record) {
					t.Fatalf("R4/%s left backup=%v record=%v", mode, exists(tgt.backup), exists(tgt.record))
				}
				for _, ver := range []string{"9.9.9", "9.9.8"} {
					var failed *FailedHereError
					if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
						t.Fatalf("R4/%s forgot failed release %s: %v", mode, ver, err)
					}
				}
			})
		}
	})

	t.Run("bundle_B11c", func(t *testing.T) {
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

		origExchange := exchangeBundles
		origRead := readFailedFile
		origWrite := writeFailedFile
		t.Cleanup(func() {
			exchangeBundles = origExchange
			readFailedFile = origRead
			writeFailedFile = origWrite
		})
		readFailedFile = func(string) ([]byte, error) { return nil, syscall.EACCES }
		writeFailedFile = func(string, []byte, os.FileMode) error { return syscall.EACCES }
		var lockedSubdir string
		exchangeBundles = func(a, b string) error {
			tmp := a + ".swap-tmp"
			if err := os.Rename(a, tmp); err != nil {
				return err
			}
			if err := os.Rename(b, a); err != nil {
				return err
			}
			if err := os.Rename(tmp, b); err != nil {
				return err
			}

			lockedSubdir = filepath.Join(b, "Contents")
			return os.Chmod(lockedSubdir, 0o500)
		}
		t.Cleanup(func() {
			if lockedSubdir != "" {
				_ = os.Chmod(lockedSubdir, 0o755)
			}
		})

		if rolled := rollBackUnsettledAt(dataDir, exe); rolled == "" {
			t.Fatal("bundle RollBackUnsettled did not restore previous bundle")
		}
		if lockedSubdir != "" {
			_ = os.Chmod(lockedSubdir, 0o755)
		}
		if exists(tgt.backup) {

			got, ok, err := readRecord(tgt.record)
			if !ok || err != nil {
				t.Fatalf("B11c expected retained record: ok=%v err=%v", ok, err)
			}
			if got.Attempts != 0 {
				t.Fatalf("B11c uncounted RollBackUnsettled mutated Attempts to %d, want 0", got.Attempts)
			}
		}

		readFailedFile = origRead
		writeFailedFile = origWrite
		clearBootSessionForTest(dataDir, tgt.path)
		writeBootMarkerAt(dataDir, exe)
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("B11c left backup=%v record=%v after healthy restart", exists(tgt.backup), exists(tgt.record))
		}
		for _, ver := range []string{"9.9.9", "9.9.8"} {
			var failed *FailedHereError
			if err := tgt.refusedHere(ver); !errors.As(err, &failed) || failed.Version != ver {
				t.Fatalf("B11c forgot failed release %s: %v", ver, err)
			}
		}
	})
}

func TestH11D04Control26_SeededEqualHashMainBinaryHealthyBootPreservesUpdatedCompanions(t *testing.T) {
	platform := packagefmt.HostPlatform()
	names := installedBeside(platform)
	if len(names) == 0 {
		t.Fatal("expected at least one beside file on desktop platform")
	}
	for _, viaCoveredMarker := range []bool{false, true} {
		mode := "write_boot_marker"
		if viaCoveredMarker {
			mode = "covered_legacy_ok_marker"
		}
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "aii")
			sameBinary := []byte("identical-main-binary-bytes")
			oldComp := []byte("old-companion-bytes")
			newComp := []byte("new-companion-bytes-9.9.9")
			compPath := filepath.Join(dir, names[0])

			if err := os.WriteFile(exe, sameBinary, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(compPath, oldComp, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, markerFile), []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}
			tgt := targetForTest(t, exe)
			if err := swapWithBeside(tgt, sameBinary, []installedFile{{name: names[0], data: newComp}}, dir, ownerForTest(t, dir), "9.9.9"); err != nil {
				t.Fatalf("direct swapWithBeside seed: %v", err)
			}

			if rolled := checkRollbackAt(dir, exe); rolled != "" {
				t.Fatalf("Boot 1 on equal-hash seeded swap unexpectedly rolled back: %q", rolled)
			}
			if viaCoveredMarker {
				if err := os.WriteFile(filepath.Join(dir, markerFile), []byte("ok"), 0o644); err != nil {
					t.Fatal(err)
				}
				if rolled := checkRollbackAt(dir, exe); rolled != "" {
					t.Fatalf("covered-marker settlement unexpectedly rolled back: %q", rolled)
				}
			} else {
				writeBootMarkerAt(dir, exe)
			}

			gotComp, err := os.ReadFile(compPath)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(gotComp, newComp) {
				t.Fatalf("%s clobbered updated companion bytes: got %q, want %q", mode, gotComp, newComp)
			}
			if exists(tgt.backup) || exists(tgt.record) {
				t.Fatalf("%s left backup=%v record=%v", mode, exists(tgt.backup), exists(tgt.record))
			}
			if err := tgt.refusedHere("9.9.9"); err != nil {
				t.Fatalf("%s falsely barred healthy equal-hash release 9.9.9: %v", mode, err)
			}
		})
	}
}

func TestH11D04Control27_CoveredMarkerAfterFailedCompanionRestoreRestoresCompanionBeforeRetiring(t *testing.T) {
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archive := contractArchive(t, platform)
	in := rig.install(t, archive)
	tgt := targetForTest(t, in.exe)
	names := installedBeside(platform)
	if len(names) == 0 {
		t.Fatal("expected at least one beside file on desktop platform")
	}
	origExe, err := os.ReadFile(in.exe)
	if err != nil {
		t.Fatal(err)
	}
	compPath := filepath.Join(filepath.Dir(in.exe), names[0])
	origComp := []byte("original-companion-before-s6")
	if err := os.WriteFile(compPath, origComp, 0o755); err != nil {
		t.Fatal(err)
	}

	runUntilReplaceStep(t, "beside-installed", func() { _ = in.apply() })
	if gotExe, err := os.ReadFile(in.exe); err != nil || !bytes.Equal(gotExe, origExe) {
		t.Fatalf("S6 setup expected original binary: err=%v", err)
	}
	if gotComp, err := os.ReadFile(compPath); err != nil || bytes.Equal(gotComp, origComp) {
		t.Fatalf("S6 setup expected new companion on disk: err=%v", err)
	}
	besideBak := besideBackup(tgt, names[0])
	if !exists(besideBak) || !exists(tgt.backup) || !exists(tgt.record) {
		t.Fatalf("S6 setup missing recovery files: besideBak=%v backup=%v record=%v", exists(besideBak), exists(tgt.backup), exists(tgt.record))
	}

	origPub := publishBeside
	publishBeside = func(aside bool, tmp, path string) (bool, error) {
		return false, syscall.EIO
	}
	t.Cleanup(func() { publishBeside = origPub })

	clearBootSessionForTest(in.dir, tgt.path)
	writeBootMarkerAt(in.dir, in.exe)
	if !exists(filepath.Join(in.dir, markerFile)) {
		t.Fatal("expected boot marker published before settleCutOff failure")
	}
	if !exists(besideBak) || !exists(tgt.backup) || !exists(tgt.record) {
		t.Fatalf("writeBootMarkerAt dropped backups after settleCutOff failed: besideBak=%v backup=%v record=%v", exists(besideBak), exists(tgt.backup), exists(tgt.record))
	}

	clearBootSessionForTest(in.dir, tgt.path)
	if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
		t.Fatalf("covered-marker recovery with blocked companion unexpectedly rolled back: %q", rolled)
	}
	if !exists(besideBak) || !exists(tgt.backup) || !exists(tgt.record) {
		t.Fatalf("settleCoveredMarker retired backups before companion restore succeeded: besideBak=%v backup=%v record=%v", exists(besideBak), exists(tgt.backup), exists(tgt.record))
	}

	publishBeside = origPub
	clearBootSessionForTest(in.dir, tgt.path)
	if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
		t.Fatalf("covered-marker recovery after obstacle cleared unexpectedly rolled back: %q", rolled)
	}
	gotComp, err := os.ReadFile(compPath)
	if err != nil || !bytes.Equal(gotComp, origComp) {
		t.Fatalf("original companion was not restored before retiring backup: got=%q want=%q err=%v", gotComp, origComp, err)
	}
	if exists(besideBak) || exists(tgt.backup) || exists(tgt.record) {
		t.Fatalf("recovery left files behind after restoring companion: besideBak=%v backup=%v record=%v", exists(besideBak), exists(tgt.backup), exists(tgt.record))
	}
	if err := tgt.refusedHere("9.9.9"); err != nil {
		t.Fatalf("interrupted pre-publish candidate 9.9.9 was barred: %v", err)
	}
}

func TestH11D04Control28_EqualMainHashUnreadableExePreservesRecoveryState(t *testing.T) {
	platform := packagefmt.HostPlatform()
	names := installedBeside(platform)
	if len(names) == 0 {
		t.Fatal("expected at least one beside file on desktop platform")
	}

	seedEqualHash := func(t *testing.T) (dir, exe, compPath string, tgt target, newComp []byte) {
		t.Helper()
		dir = t.TempDir()
		exe = filepath.Join(dir, "aii")
		sameBinary := []byte("identical-main-binary-r14-unreadable")
		oldComp := []byte("old-companion-r14")
		newComp = []byte("new-companion-r14-9.9.9")
		compPath = filepath.Join(dir, names[0])
		if err := os.WriteFile(exe, sameBinary, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(compPath, oldComp, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, markerFile), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		tgt = targetForTest(t, exe)
		if err := swapWithBeside(tgt, sameBinary, []installedFile{{name: names[0], data: newComp}}, dir, ownerForTest(t, dir), "9.9.9"); err != nil {
			t.Fatalf("direct swapWithBeside seed: %v", err)
		}
		return dir, exe, compPath, tgt, newComp
	}

	t.Run("covered_legacy_ok_marker_committed_att1_unreadable_exe", func(t *testing.T) {
		dir, exe, compPath, tgt, newComp := seedEqualHash(t)
		checkRollbackAt(dir, exe)
		if err := os.WriteFile(filepath.Join(dir, markerFile), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		besideBak := besideBackup(tgt, names[0])

		origHash := readImageHash
		readImageHash = func(path string) (string, error) {
			if path == tgt.path || path == tgt.exe {
				return "", syscall.EACCES
			}
			return origHash(path)
		}
		t.Cleanup(func() { readImageHash = origHash })

		checkRollbackAt(dir, exe)
		if !exists(tgt.backup) || !exists(besideBak) || !exists(tgt.record) {
			t.Fatalf("equal-hash covered marker withdrew state while exe unreadable: backup=%v besideBak=%v record=%v",
				exists(tgt.backup), exists(besideBak), exists(tgt.record))
		}
		if gotComp, err := os.ReadFile(compPath); err != nil || !bytes.Equal(gotComp, newComp) {
			t.Fatalf("equal-hash covered marker altered companion while exe unreadable: got=%q err=%v", gotComp, err)
		}

		readImageHash = origHash
		checkRollbackAt(dir, exe)
		if exists(tgt.backup) || exists(besideBak) || exists(tgt.record) {
			t.Fatalf("equal-hash covered marker did not settle once readable: backup=%v besideBak=%v record=%v",
				exists(tgt.backup), exists(besideBak), exists(tgt.record))
		}
		if gotComp, err := os.ReadFile(compPath); err != nil || !bytes.Equal(gotComp, newComp) {
			t.Fatalf("equal-hash covered marker clobbered updated companion on settlement: got=%q err=%v", gotComp, err)
		}
		if err := tgt.refusedHere("9.9.9"); err != nil {
			t.Fatalf("equal-hash healthy release 9.9.9 was barred: %v", err)
		}
	})

	t.Run("no_marker_att0_unreadable_exe", func(t *testing.T) {
		dir, exe, compPath, tgt, newComp := seedEqualHash(t)
		besideBak := besideBackup(tgt, names[0])

		origHash := readImageHash
		readImageHash = func(path string) (string, error) {
			if path == tgt.path || path == tgt.exe {
				return "", syscall.EACCES
			}
			return origHash(path)
		}
		t.Cleanup(func() { readImageHash = origHash })

		checkRollbackAt(dir, exe)
		if !exists(tgt.backup) || !exists(besideBak) || !exists(tgt.record) {
			t.Fatalf("equal-hash Boot 1 withdrew state while exe unreadable: backup=%v besideBak=%v record=%v",
				exists(tgt.backup), exists(besideBak), exists(tgt.record))
		}
		rec, ok, err := readRecord(tgt.record)
		if !ok || err != nil || rec.Attempts != 0 {
			t.Fatalf("equal-hash Boot 1 mutated Attempts while exe unreadable: ok=%v err=%v att=%d", ok, err, rec.Attempts)
		}
		if gotComp, err := os.ReadFile(compPath); err != nil || !bytes.Equal(gotComp, newComp) {
			t.Fatalf("equal-hash Boot 1 altered companion while exe unreadable: got=%q err=%v", gotComp, err)
		}

		readImageHash = origHash
		checkRollbackAt(dir, exe)
		rec2, ok, err := readRecord(tgt.record)
		if !ok || err != nil || rec2.Attempts != 1 {
			t.Fatalf("equal-hash Boot 1 after readability want Attempts=1, got ok=%v err=%v att=%d", ok, err, rec2.Attempts)
		}
		writeBootMarkerAt(dir, exe)
		if exists(tgt.backup) || exists(besideBak) || exists(tgt.record) {
			t.Fatalf("equal-hash healthy boot did not retire state: backup=%v besideBak=%v record=%v",
				exists(tgt.backup), exists(besideBak), exists(tgt.record))
		}
		if gotComp, err := os.ReadFile(compPath); err != nil || !bytes.Equal(gotComp, newComp) {
			t.Fatalf("equal-hash healthy boot clobbered updated companion: got=%q err=%v", gotComp, err)
		}
	})
}

func makeTemporarilyUnreadable(t *testing.T, path string, restoreMode os.FileMode) func() {
	t.Helper()
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		if err := os.Chmod(path, 0o000); err != nil {
			t.Fatalf("chmod 000 %s: %v", path, err)
		}
		restored := false
		restore := func() {
			if restored {
				return
			}
			restored = true
			if err := os.Chmod(path, restoreMode); err != nil {
				t.Fatalf("chmod %o %s: %v", restoreMode, path, err)
			}
		}
		t.Cleanup(func() { _ = os.Chmod(path, restoreMode) })
		return restore
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s before obstacle: %v", path, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove %s before dir obstacle: %v", path, err)
	}
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("mkdir %s obstacle: %v", path, err)
	}
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove dir obstacle %s: %v", path, err)
		}
		if err := os.WriteFile(path, saved, restoreMode); err != nil {
			t.Fatalf("restore %s bytes: %v", path, err)
		}
	}
	t.Cleanup(func() {
		if !restored {
			_ = os.Remove(path)
		}
	})
	return restore
}

func setupCutOffCoveredMarker(t *testing.T, withOriginalComp bool) (*helperInstall, target, string, []byte) {
	t.Helper()
	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	in := rig.install(t, contractArchive(t, platform))
	tgt := targetForTest(t, in.exe)
	names := installedBeside(platform)
	if len(names) == 0 {
		t.Fatal("expected at least one beside file on desktop platform")
	}
	compPath := filepath.Join(filepath.Dir(in.exe), names[0])
	var origComp []byte
	if withOriginalComp {
		origComp = []byte("original-companion-before-c29")
		if err := os.WriteFile(compPath, origComp, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	runUntilReplaceStep(t, "beside-installed", func() { _ = in.apply() })

	pend, present, err := readRecord(tgt.record)
	if !present || err != nil {
		t.Fatalf("readRecord after S6 setup: present=%v err=%v", present, err)
	}
	rawMarker, err := json.Marshal(bootMarkerPayload{SwapID: pend.SwapID, NewSHA256: pend.BackupSHA256})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in.dir, markerFile), rawMarker, 0o644); err != nil {
		t.Fatal(err)
	}
	if !exists(tgt.backup) || !exists(tgt.record) {
		t.Fatalf("setup missing backup or record: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
	}
	return in, tgt, names[0], origComp
}

func TestH11D04Control29_TransientCompanionIOErrorsRetryBeforeRetiringBackups(t *testing.T) {
	t.Run("unreadable_installed_companion_then_readable", func(t *testing.T) {
		in, tgt, name, origComp := setupCutOffCoveredMarker(t, true)
		compPath := filepath.Join(filepath.Dir(in.exe), name)
		besideBak := besideBackup(tgt, name)
		restore := makeTemporarilyUnreadable(t, compPath, 0o755)

		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback: %q", rolled)
		}
		if !exists(besideBak) || !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("unreadable installed companion retired recovery state: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}

		restore()
		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback on retry: %q", rolled)
		}
		if got, err := os.ReadFile(compPath); err != nil || !bytes.Equal(got, origComp) {
			t.Fatalf("retry did not restore original companion: got=%q want=%q err=%v", got, origComp, err)
		}
		if exists(besideBak) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("retry left recovery files behind: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("unreadable_saved_backup_then_readable", func(t *testing.T) {
		in, tgt, name, origComp := setupCutOffCoveredMarker(t, true)
		compPath := filepath.Join(filepath.Dir(in.exe), name)
		besideBak := besideBackup(tgt, name)
		restore := makeTemporarilyUnreadable(t, besideBak, 0o644)

		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback: %q", rolled)
		}
		if !exists(besideBak) || !exists(tgt.backup) || !exists(tgt.record) {
			t.Fatalf("unreadable saved backup retired recovery state: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}

		restore()
		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback on retry: %q", rolled)
		}
		if got, err := os.ReadFile(compPath); err != nil || !bytes.Equal(got, origComp) {
			t.Fatalf("retry did not restore original companion: got=%q want=%q err=%v", got, origComp, err)
		}
		if exists(besideBak) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("retry left recovery files behind: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("unremovable_added_companion_then_removable", func(t *testing.T) {
		in, tgt, name, _ := setupCutOffCoveredMarker(t, false)
		compPath := filepath.Join(filepath.Dir(in.exe), name)
		if !exists(compPath) {
			t.Fatalf("setup expected newly added companion at %s", compPath)
		}
		if runtime.GOOS != "windows" && os.Geteuid() != 0 {
			pend, present, err := readRecord(tgt.record)
			if !present || err != nil {
				t.Fatalf("readRecord: present=%v err=%v", present, err)
			}
			r, ok, err := recoveryOf(in.dir, in.exe)
			if !ok || err != nil {
				t.Fatalf("recoveryOf: ok=%v err=%v", ok, err)
			}
			if err := os.Chmod(in.dir, 0o555); err != nil {
				t.Fatalf("chmod 0555 dir: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(in.dir, 0o755) })
			if err := r.restoreBeside(pend); err == nil {
				_ = os.Chmod(in.dir, 0o755)
				t.Fatal("restoreBeside returned nil when removing newly added companion failed")
			}
			if err := os.Chmod(in.dir, 0o755); err != nil {
				t.Fatalf("chmod 0755 dir: %v", err)
			}
		}
		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback removing added companion: %q", rolled)
		}
		if exists(compPath) {
			t.Fatalf("added companion %s survived retry", compPath)
		}
		if exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("retry left recovery files behind: backup=%v record=%v", exists(tgt.backup), exists(tgt.record))
		}
	})

	t.Run("operator_edit_preserved_and_retired", func(t *testing.T) {
		in, tgt, name, _ := setupCutOffCoveredMarker(t, true)
		compPath := filepath.Join(filepath.Dir(in.exe), name)
		besideBak := besideBackup(tgt, name)
		opEdit := []byte("verified-operator-companion-edit")
		if err := os.WriteFile(compPath, opEdit, 0o755); err != nil {
			t.Fatal(err)
		}
		clearBootSessionForTest(in.dir, tgt.path)
		if rolled := checkRollbackAt(in.dir, in.exe); rolled != "" {
			t.Fatalf("unexpected rollback with operator edit: %q", rolled)
		}
		if got, err := os.ReadFile(compPath); err != nil || !bytes.Equal(got, opEdit) {
			t.Fatalf("operator edit was not preserved: got=%q want=%q err=%v", got, opEdit, err)
		}
		if exists(besideBak) || exists(tgt.backup) || exists(tgt.record) {
			t.Fatalf("recovery state not retired after preserving operator edit: besideBak=%v backup=%v record=%v",
				exists(besideBak), exists(tgt.backup), exists(tgt.record))
		}
	})
}
