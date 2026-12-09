package continuity

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestStep17TheDataFoldersReasonIsWhatThisPlatformTests(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the Linux words are asserted on Linux; darwin and windows hold their own constant, compiled by vet")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("FIXTURE: %v", err)
	}
	ok, why, err := DataDirAcceptedForBackups(dir)
	if ok || err != nil {
		t.Fatalf("FIXTURE: a folder others may read was not refused as open: ok=%v err=%v", ok, err)
	}
	if want := "the data folder is open to other accounts or is not owned by this account"; why != want {
		t.Errorf("A3: the reason is %q, want %q", why, want)
	}
}

func TestStep17ABackupsFolderThatCannotBeLookedAtSaysNoSnapshotWasMade(t *testing.T) {
	backups := unreadableBackupsDir(t)
	if _, lstatErr := os.Lstat(backups); lstatErr == nil || errors.Is(lstatErr, os.ErrNotExist) || !errors.Is(lstatErr, os.ErrPermission) {
		t.Fatalf("FIXTURE: os.Lstat(%q) = %v, want a permission refusal (not nil and not ErrNotExist)", backups, lstatErr)
	}
	err := destinationIsPrivate(backups)
	if err == nil {
		t.Fatalf("A4: destinationIsPrivate(%q) returned nil (absent path) for an unexaminable backups folder", backups)
	}
	if errors.Is(err, os.ErrNotExist) || !errors.Is(err, os.ErrPermission) {
		t.Fatalf("A4: refusal %q does not wrap the Lstat permission refusal", err)
	}
	if !strings.HasPrefix(err.Error(), "no snapshot was made: ") || strings.Contains(err.Error(), "workspace") {
		t.Errorf("A4: the refusal is %q, want it to open \"no snapshot was made: \"", err)
	}
}
