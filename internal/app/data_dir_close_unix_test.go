//go:build !windows

package app

import (
	"os"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestAStartDoesNotSayBackupsWorkInAFolderOfAnotherAccount(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("giving a folder to another account needs root")
	}
	cfg, data := openDataHome(t)
	if err := os.Chmod(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(data, 65534, 65534); err != nil {
		t.Fatal(err)
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if logs.Contains(saidClosed) || !logs.Contains(saidCannotHold) {
		t.Fatalf("a folder of another account: the start did not say it cannot hold a backup:\n%s", logs.String())
	}
	st, err := os.Stat(data)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o700 {
		t.Fatalf("the folder of another account was changed to %o", st.Mode().Perm())
	}
}
