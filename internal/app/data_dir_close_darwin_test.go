//go:build darwin && !ios

package app

import (
	"os"
	"os/exec"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestAStartDoesNotSayBackupsWorkWhileAnAccessListRemains(t *testing.T) {
	cfg, data := openDataHome(t)
	if b, err := exec.Command("/bin/chmod", "+a", "everyone allow list,search", data).CombinedOutput(); err != nil {
		t.Fatalf("give the folder an access list: %v %s", err, b)
	}
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if logs.Contains(saidClosed) || !logs.Contains(saidCannotHold) {
		t.Fatalf("a folder with an access list: the start did not say it cannot hold a backup:\n%s", logs.String())
	}
}

func TestAnAccessListGrantOnAClosedModeFolderIsRefusedByTheGuardAtStart(t *testing.T) {
	cfg, data := openDataHome(t)
	if err := os.Chmod(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("/bin/chmod", "+a", "everyone allow search,list", data).CombinedOutput(); err != nil {
		t.Fatalf("give the folder an access list: %v %s", err, b)
	}
	owner, err := fileperm.IsOwnerOnlyDir(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("IS_OWNER_ONLY_DIR_WITH_EVERYONE_ALLOW_SEARCH_LIST=%v", owner)
	a := New(cfg)
	logs := logsink.CaptureForTest(t)
	claimForTest(t, a, cfg)
	if logs.Contains(saidClosed) || !logs.Contains(saidCannotHold) {
		t.Fatalf("A FOLDER AN ACCESS LIST OPENS: the start did not say it cannot hold a backup:\n%s", logs.String())
	}
}
