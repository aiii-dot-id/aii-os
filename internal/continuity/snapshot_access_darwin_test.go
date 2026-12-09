//go:build darwin && !ios

package continuity

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMacSnapshotRootChecksACLInAdditionToMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if ok, err := snapshotRootAccess(dir); err != nil || !ok {
		t.Fatalf("owner-only control: %v %v", ok, err)
	}
	if b, err := exec.Command("/bin/chmod", "+a", "everyone allow list,search", dir).CombinedOutput(); err != nil {
		t.Fatalf("install disposable ACL: %s %v", b, err)
	}
	st, err := os.Stat(dir)
	if err != nil || st.Mode().Perm() != 0700 {
		t.Fatalf("mode control: %v %v", st, err)
	}
	if ok, err := snapshotRootAccess(dir); err != nil || ok {
		t.Fatalf("0700 with a grant to everyone: %v %v", ok, err)
	}
}
