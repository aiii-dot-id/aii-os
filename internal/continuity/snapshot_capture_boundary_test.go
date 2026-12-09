package continuity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func TestSnapshotRefusesBeforeCaptureWithoutProvenRecovery(t *testing.T) {
	a, _, _ := maintApp(t)
	_, _ = hostSnapshotKey(t, a)
	cfg := a.configSnapshot()
	captured := false
	a.continuity.w.Capture = func(context.Context, string) (ledger.Capture, *store.Pin, error) {
		captured = true
		return ledger.Capture{}, nil, errors.New("fixture capture sentinel")
	}
	for _, onDemand := range []bool{false, true} {
		result, err := a.continuity.takeSnapshot(t.Context(), cfg, a.backupsDir(cfg), onDemand)
		if captured {
			t.Fatal("ledger capture occurred before a recovery recipient was proven")
		}
		if err == nil || result.Name != "" {
			t.Fatalf("snapshot was not refused: %+v, %v", result, err)
		}
	}
}

func TestProvenSnapshotCaptureUsesOnlyThePrivateDataDirectory(t *testing.T) {
	for _, sub := range []string{"", "split-db"} {
		name := "same-directory"
		if sub != "" {
			name = "split-directory"
		}
		t.Run(name, func(t *testing.T) {
			a, _, _ := maintAppWithDatabaseIn(t, sub)
			_, recipient := hostSnapshotKey(t, a)
			checkedEscrow(t, a, a.door.kp, recipient)
			cfg := a.configSnapshot()
			backups := a.backupsDir(cfg)
			data := filepath.Dir(a.continuity.w.Active(cfg.Identity).LedgerPath)
			capture := a.continuity.w.Capture
			visited := false
			a.continuity.w.Capture = func(ctx context.Context, dst string) (ledger.Capture, *store.Pin, error) {
				visited = true
				if sub != "" {
					t.Fatal("split live paths reached ledger capture")
				}
				if rel, err := filepath.Rel(data, dst); err != nil || !filepath.IsLocal(rel) {
					t.Fatalf("clear capture outside private data directory: %s", dst)
				}
				if rel, err := filepath.Rel(backups, dst); err == nil && filepath.IsLocal(rel) {
					t.Fatal("clear capture entered backups directory")
				}
				return capture(ctx, dst)
			}
			result, err := a.continuity.takeSnapshot(t.Context(), cfg, backups, false)
			if sub != "" {
				if err == nil || visited || result.Name != "" {
					t.Fatalf("split layout was not refused before capture: %+v %v", result, err)
				}
				return
			}
			if err != nil || !visited || !result.Encrypted || result.Name == "" {
				t.Fatalf("private layout failed encrypted publication: %+v %v", result, err)
			}
			if _, err := os.Stat(filepath.Join(backups, result.Name)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
