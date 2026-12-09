//go:build linux

package updates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestH11D04Control15a_RealFullTmpfsENOSPCFallbackAndFreshProcessReadback(t *testing.T) {
	switch os.Getenv("AII_TEST_ENOSPC_ROLE") {
	case "rollback":
		runENOSPCRollbackChild(t)
		return
	case "reader":
		runENOSPCCheckReaderChild(t)
		return
	}
	if _, err := exec.LookPath("unshare"); err != nil {
		t.Skip("unshare unavailable: " + err.Error())
	}
	if _, err := exec.LookPath("mount"); err != nil {
		t.Skip("mount unavailable: " + err.Error())
	}

	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	unshareArgs := []string{"-m"}
	if os.Geteuid() != 0 {
		unshareArgs = []string{"-r", "-m"}
	}

	if out, err := exec.Command("unshare", append(append([]string{}, unshareArgs...), "true")...).CombinedOutput(); err != nil {
		t.Skipf("private mount namespace for real tmpfs ENOSPC unavailable on this host (%v): %s", err, strings.TrimSpace(string(out)))
	}

	script := `
set -eu
MNT=$(mktemp -d /tmp/aii-enospc-mnt.XXXXXX)
trap 'umount "$MNT" 2>/dev/null || true; rmdir "$MNT" 2>/dev/null || true' EXIT
mount -t tmpfs -o size=512k tmpfs "$MNT"
AII_TEST_ENOSPC_ROLE=rollback AII_TEST_ENOSPC_MNT="$MNT" "$1" -test.v -test.run '^TestH11D04Control15a_RealFullTmpfsENOSPCFallbackAndFreshProcessReadback$'
AII_TEST_ENOSPC_ROLE=reader AII_TEST_ENOSPC_MNT="$MNT" "$1" -test.v -test.run '^TestH11D04Control15a_RealFullTmpfsENOSPCFallbackAndFreshProcessReadback$'
`
	cmd := exec.Command("unshare", append(unshareArgs, "sh", "-c", script, "enospc", testBin)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("real tmpfs ENOSPC fallback + fresh-process readback failed: %v\n%s", err, out)
	}
}

func fillVolumeUntilENOSPC(t *testing.T, dir string) string {
	t.Helper()
	fillPath := filepath.Join(dir, "fill.bin")
	f, err := os.OpenFile(fillPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatalf("create filler: %v", err)
	}
	defer f.Close()
	chunk := make([]byte, 4096)
	var hitENOSPC bool
	for i := 0; i < 1024; i++ {
		if _, werr := f.Write(chunk); werr != nil {
			if errors.Is(werr, syscall.ENOSPC) {
				hitENOSPC = true
				break
			}
			t.Fatalf("filler write failed with non-ENOSPC error: %v", werr)
		}
	}
	if !hitENOSPC {
		t.Fatal("rig: failed to fill tmpfs to real kernel ENOSPC")
	}

	probe := filepath.Join(dir, "probe.json")
	if perr := writeFileAtomic(probe, []byte(`{"probe":true}`), 0o644); !errors.Is(perr, syscall.ENOSPC) {
		t.Fatalf("rig: expected real syscall.ENOSPC on probe write, got: %v", perr)
	}
	return fillPath
}

func runENOSPCRollbackChild(t *testing.T) {
	mnt := os.Getenv("AII_TEST_ENOSPC_MNT")
	dataDir := filepath.Join(mnt, "data")
	binDir := filepath.Join(mnt, "bin")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(binDir, "aii")
	oldBytes := []byte("old-v0.2.2-binary")
	newBytes := []byte("new-v0.2.3-binary")
	if err := os.WriteFile(exePath, newBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	tgt, err := targetOf(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt.backup, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	owner, err := ownerOf(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	pend := updatePending{
		Attempts:     1,
		BackupSHA256: sha256hex(oldBytes),
		NewSHA256:    sha256hex(newBytes),
		Version:      "9.9.9",
		Owner:        owner,
	}
	if err := writeRecord(tgt.record, pend); err != nil {
		t.Fatal(err)
	}

	oldBytes = make([]byte, 8192)
	copy(oldBytes, "old-v0.2.2-binary")
	newBytes = make([]byte, 4096)
	copy(newBytes, "new-v0.2.3-binary")
	if err := os.WriteFile(exePath, newBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tgt.backup, oldBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	pend.BackupSHA256 = sha256hex(oldBytes)
	pend.NewSHA256 = sha256hex(newBytes)
	if err := writeRecord(tgt.record, pend); err != nil {
		t.Fatal(err)
	}

	pinFD, err := os.Open(exePath)
	if err != nil {
		t.Fatal(err)
	}
	defer pinFD.Close()
	backupFD, err := os.Open(tgt.backup)
	if err != nil {
		t.Fatal(err)
	}
	defer backupFD.Close()

	pendingInfo, err := os.Stat(tgt.record)
	if err != nil {
		t.Fatal(err)
	}
	pendingIno := pendingInfo.Sys().(*syscall.Stat_t).Ino

	fillPath := fillVolumeUntilENOSPC(t, mnt)
	fi, err := os.Stat(fillPath)
	if err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(fillPath, fi.Size()-int64(len(oldBytes))); err != nil {
		t.Fatal(err)
	}

	if restored := checkRollbackAt(dataDir, exePath); restored == "" {
		t.Fatal("checkRollbackAt did not roll back under real full tmpfs")
	}

	if perr := writeFileAtomic(filepath.Join(mnt, "post-probe.json"), []byte("x"), 0o644); !errors.Is(perr, syscall.ENOSPC) {
		t.Fatalf("rig: expected real syscall.ENOSPC immediately after rollback (0 free blocks), got: %v", perr)
	}

	if exists(tgt.record) {
		t.Fatalf("expected %s to have been renamed to %s on ENOSPC fallback", tgt.record, tgt.failed)
	}
	failedInfo, err := os.Stat(tgt.failed)
	if err != nil {
		t.Fatalf("ENOSPC fallback did not create %s via rename: %v", tgt.failed, err)
	}
	if failedIno := failedInfo.Sys().(*syscall.Stat_t).Ino; failedIno != pendingIno {
		t.Fatalf("tgt.failed inode %d != original tgt.record inode %d (not an in-place rename)", failedIno, pendingIno)
	}
	rawFailed, err := os.ReadFile(tgt.failed)
	if err != nil {
		t.Fatalf("read real-tmpfs tgt.failed: %v", err)
	}
	if !strings.Contains(string(rawFailed), `"backup_sha256"`) {
		t.Fatalf("tgt.failed does not retain renamed updatePending payload: %s", rawFailed)
	}
	if exportPath := os.Getenv("AII_TEST_EXPORT_REAL_TMPFS_FAILED"); exportPath != "" {
		if err := os.WriteFile(exportPath, rawFailed, 0o644); err != nil {
			t.Fatalf("export real-tmpfs tgt.failed to %s: %v", exportPath, err)
		}
	}
	gotExe, err := os.ReadFile(exePath)
	if err != nil || sha256hex(gotExe) != sha256hex(oldBytes) {
		t.Fatalf("exePath was not restored to oldBytes: err=%v", err)
	}
}

func runENOSPCCheckReaderChild(t *testing.T) {
	mnt := os.Getenv("AII_TEST_ENOSPC_MNT")
	dataDir := filepath.Join(mnt, "data")
	exePath := filepath.Join(mnt, "bin", "aii")
	tgt, err := targetOf(exePath)
	if err != nil {
		t.Fatal(err)
	}

	checkRollbackAt(dataDir, exePath)

	rig := newHelperRig(t)
	platform := packagefmt.HostPlatform()
	archiveA := durabilityArchive(t, platform, "release-9.9.9")
	archiveB := durabilityArchive(t, platform, "release-9.9.10")
	in := &helperInstall{dir: dataDir, exe: exePath}

	cA, fetchedA := rig.offered(t, in, "9.9.9", archiveA)
	var refused *FailedHereError
	if err := cA.applyTo(context.Background(), exePath); !errors.As(err, &refused) || refused.Version != "9.9.9" {
		t.Fatalf("fresh process did not refuse 9.9.9 from ENOSPC-renamed %s: %v", tgt.failed, err)
	}
	if len(fetchedA()) != 0 {
		t.Fatalf("fresh process fetched refused 9.9.9: %v", fetchedA())
	}

	_ = os.Remove(filepath.Join(mnt, "fill.bin"))
	if err := os.CopyFS(dataDir, os.DirFS(rig.trust)); err != nil {
		t.Fatalf("stage trust snapshot for 9.9.10 install: %v", err)
	}
	cB, fetchedB := rig.offered(t, in, "9.9.10", archiveB)
	if err := cB.applyTo(context.Background(), exePath); err != nil {
		t.Fatalf("fresh process could not install later release 9.9.10 after ENOSPC rename: %v", err)
	}
	if len(fetchedB()) == 0 {
		t.Fatal("rig: expected 9.9.10 to download and install")
	}
}

func TestH11D04Control14f_RealProcessLaunchImageReplacementRefusesSettlement(t *testing.T) {
	if role := os.Getenv("AII_TEST_LAUNCH_ROLE"); role != "" {
		runLaunchImageChild(t, role)
		return
	}
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	copyFile := func(src, dst string) {
		t.Helper()
		in, err := os.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
	}

	for _, initAttempts := range []int{0, 1} {
		t.Run(fmt.Sprintf("replaced_before_CheckRollback_attempts_%d", initAttempts), func(t *testing.T) {
			dir := t.TempDir()
			dataDir := filepath.Join(dir, "data")
			if err := os.MkdirAll(dataDir, 0o755); err != nil {
				t.Fatal(err)
			}
			exePath := filepath.Join(dir, "aii")
			copyFile(testBin, exePath)

			cmd := exec.Command(exePath, "-test.v", "-test.run", "^TestH11D04Control14f_RealProcessLaunchImageReplacementRefusesSettlement$")
			cmd.Env = append(os.Environ(),
				"AII_TEST_LAUNCH_ROLE=old_b",
				"AII_TEST_LAUNCH_DATA="+dataDir,
			)
			stdin, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			readyFile := filepath.Join(dir, "ready")
			cmd.Env = append(cmd.Env, "AII_TEST_LAUNCH_READY="+readyFile)
			var outBuf strings.Builder
			cmd.Stdout = &outBuf
			cmd.Stderr = &outBuf
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(10 * time.Second)
			for !exists(readyFile) && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if !exists(readyFile) {
				_ = stdin.Close()
				_ = cmd.Wait()
				t.Fatalf("child B did not become ready:\n%s", outBuf.String())
			}

			tgt, err := targetOf(exePath)
			if err != nil {
				t.Fatal(err)
			}
			copyFile(exePath, tgt.backup)
			cStaging := filepath.Join(dir, "aii-c.stage")
			copyFile(testBin, cStaging)

			if err := os.Rename(cStaging, exePath); err != nil {
				t.Fatal(err)
			}
			bHash, err := imageHash(tgt.backup)
			if err != nil {
				t.Fatal(err)
			}
			cHash, err := imageHash(exePath)
			if err != nil {
				t.Fatal(err)
			}
			owner, err := ownerOf(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			pendC := updatePending{
				Attempts:     initAttempts,
				BackupSHA256: bHash,
				NewSHA256:    cHash,
				Version:      "9.9.10",
				Owner:        owner,
			}
			if err := writeRecord(tgt.record, pendC); err != nil {
				t.Fatal(err)
			}
			recBefore, err := os.ReadFile(tgt.record)
			if err != nil {
				t.Fatal(err)
			}

			_ = stdin.Close()
			if err := cmd.Wait(); err != nil {
				t.Fatalf("child B exited with error: %v\n%s", err, outBuf.String())
			}

			recAfter, err := os.ReadFile(tgt.record)
			if err != nil {
				t.Fatalf("old B deleted C's %s: %v\n%s", tgt.record, err, outBuf.String())
			}
			if string(recAfter) != string(recBefore) {
				var pAfter updatePending
				_ = json.Unmarshal(recAfter, &pAfter)
				t.Fatalf("old B mutated C's record (Attempts %d -> %d):\nbefore=%s\nafter=%s", initAttempts, pAfter.Attempts, recBefore, recAfter)
			}
			if !exists(tgt.backup) {
				t.Fatalf("old B removed C's backup %s", tgt.backup)
			}
			if exists(filepath.Join(dataDir, markerFile)) {
				t.Fatalf("old B wrote .boot-ok over C's unbooted image")
			}

			if initAttempts == 0 {
				cmdC := exec.Command(exePath, "-test.v", "-test.run", "^TestH11D04Control14f_RealProcessLaunchImageReplacementRefusesSettlement$")
				cmdC.Env = append(os.Environ(),
					"AII_TEST_LAUNCH_ROLE=genuine_c",
					"AII_TEST_LAUNCH_DATA="+dataDir,
				)
				outC, err := cmdC.CombinedOutput()
				if err != nil {
					t.Fatalf("genuine C launch failed: %v\n%s", err, outC)
				}
				if exists(tgt.record) || exists(tgt.backup) || !exists(filepath.Join(dataDir, markerFile)) {
					t.Fatalf("genuine C did not settle cleanly (record=%v backup=%v marker=%v)\n%s",
						exists(tgt.record), exists(tgt.backup), exists(filepath.Join(dataDir, markerFile)), outC)
				}
			}
		})
	}
}

func runLaunchImageChild(t *testing.T, role string) {
	dataDir := os.Getenv("AII_TEST_LAUNCH_DATA")
	switch role {
	case "old_b":
		ready := os.Getenv("AII_TEST_LAUNCH_READY")
		if err := os.WriteFile(ready, []byte("ready\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, _ = io.ReadAll(os.Stdin)
		if restored := CheckRollback(dataDir); restored != "" {
			t.Fatalf("old B rolled back C: restored=%q", restored)
		}
		WriteBootMarker(dataDir)
	case "genuine_c":
		if restored := CheckRollback(dataDir); restored != "" {
			t.Fatalf("genuine C rolled itself back: restored=%q", restored)
		}
		WriteBootMarker(dataDir)
	default:
		t.Fatalf("unknown role %q", role)
	}
}
