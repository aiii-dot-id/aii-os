//go:build ios

package continuity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestIOSSnapshotRootRefusesClearStagingFailClosed(t *testing.T) {
	if !snapshotStagingUnavailable {
		t.Fatal("snapshotStagingUnavailable must be true on ios")
	}
	a, _, _ := maintAppWithRecovery(t)
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)
	if _, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false); err == nil || !strings.Contains(err.Error(), "ios") {
		t.Fatalf("ordinary capture entry point on valid encryption-ready ios layout must fail closed naming ios, got err=%v", err)
	}
	hasDebris, probeErr := hasSnapshotDebris(cfg.PrivateDataDir, dir)
	if probeErr != nil || hasDebris {
		t.Fatalf("refused ios capture must create no staging artifacts, got hasDebris=%v err=%v", hasDebris, probeErr)
	}
	if kept, _ := keptSnapshots(dir); len(kept) != 0 {
		t.Fatalf("refused ios capture must publish no snapshot, got %+v", kept)
	}
}

func TestIOSCompiledStatusAndCleanBootSweep(t *testing.T) {
	a, _, _ := maintApp(t)
	cfg := a.configSnapshot()
	now := time.Now()

	emptyStatus, err := a.continuity.continuityRead("", now)
	if err != nil {
		t.Fatalf("continuityRead empty store: %v", err)
	}
	for _, forbidden := range []string{"the daily pass makes the first", "backup.take makes one now", "backup.verify proves one"} {
		if strings.Contains(emptyStatus, forbidden) {
			t.Errorf("ios empty-store status must not promise %q:\n%s", forbidden, emptyStatus)
		}
	}
	for _, want := range []string{"backup.take", "backup.verify", "adopting a kept snapshot", "FAILED", "alerting your operator"} {
		if !strings.Contains(emptyStatus, want) {
			t.Errorf("ios empty-store status must name %q:\n%s", want, emptyStatus)
		}
	}

	dir := a.backupsDir(cfg)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	encName := "ledger-" + stampAt(now.Add(-time.Hour)) + "-seq10" + escrow.SnapshotSuffix
	if err := os.WriteFile(filepath.Join(dir, encName), []byte("ciphertext"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept, _ := keptSnapshots(dir)
	if len(kept) != 1 || kept[0].Name != encName || !kept[0].Encrypted {
		t.Fatalf("expected keptSnapshots to recognize %s as encrypted, got %+v", encName, kept)
	}
	one, err := a.continuity.continuityRead(encName, now)
	if err != nil {
		t.Fatalf("continuityRead named encrypted snapshot: %v", err)
	}
	if strings.Contains(one, "opens it in scratch") || strings.Contains(one, "work action=backup.verify id=") {
		t.Errorf("ios named encrypted snapshot must not promise backup.verify opens it in scratch:\n%s", one)
	}
	for _, want := range []string{"backup.verify", "adopting a kept snapshot"} {
		if !strings.Contains(one, want) {
			t.Errorf("ios named encrypted snapshot must name unavailable operation %q:\n%s", want, one)
		}
	}

	logs := logsink.CaptureForTest(t)
	a.continuity.SweepSnapshotDebrisAtBoot(cfg)
	if logs.Contains("preserved interrupted snapshot work") || logs.Contains("skipped snapshot debris sweep") {
		t.Fatalf("clean ios boot must emit neither preserved-debris nor skipped-sweep notice:\n%s", logs.String())
	}
}
