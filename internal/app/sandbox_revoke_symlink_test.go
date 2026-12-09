package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangeSandboxRootRevokesThroughSymlinkAlias(t *testing.T) {
	a, base := newSandboxApp(t)
	realTarget := filepath.Join(base, "real-folder")
	otherTarget := filepath.Join(base, "other-folder")
	for _, d := range []string{realTarget, otherTarget} {
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	linkTarget := filepath.Join(base, "link-folder")
	if err := os.Symlink(realTarget, linkTarget); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	otherLink := filepath.Join(base, "other-link")
	if err := os.Symlink(otherTarget, otherLink); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	if err := a.changeSandboxRoot(linkTarget, true); err != nil {
		t.Fatalf("grant through symlink alias: %v", err)
	}
	_, got := a.toolReg.Roots()
	if len(got) != 1 || got[0] != realPath(realTarget) {
		t.Fatalf("granted roots = %v, want [%s]", got, realPath(realTarget))
	}

	for _, bad := range []string{"", "   ", ".", "relative/path", otherTarget, otherLink} {
		if err := a.changeSandboxRoot(bad, false); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
			t.Fatalf("revoke %q: err=%v, want refusal saying nothing was changed", bad, err)
		}
	}

	if err := a.changeSandboxRoot(" "+linkTarget+string(filepath.Separator)+" ", false); err != nil {
		t.Fatalf("revoke through symlink alias failed: %v", err)
	}
	if _, rem := a.toolReg.Roots(); len(rem) != 0 {
		t.Fatalf("extra roots remained after alias revoke: %v", rem)
	}
	if len(a.configSnapshot().Tools.ExtraRoots) != 0 {
		t.Fatalf("saved extra roots remained after alias revoke: %v", a.configSnapshot().Tools.ExtraRoots)
	}

	if err := a.changeSandboxRoot(linkTarget, false); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Fatalf("second revoke through alias: err=%v, want nothing was changed", err)
	}

	parentReal := filepath.Join(base, "real-parent")
	parentLink := filepath.Join(base, "link-parent")
	childReal := filepath.Join(parentReal, "vanished")
	childLink := filepath.Join(parentLink, "vanished")
	if err := os.MkdirAll(childReal, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(parentReal, parentLink); err != nil {
		t.Fatal(err)
	}
	if err := a.changeSandboxRoot(childLink, true); err != nil {
		t.Fatalf("grant child under symlinked parent: %v", err)
	}
	if err := os.Remove(childReal); err != nil {
		t.Fatal(err)
	}
	if err := a.changeSandboxRoot(childLink, false); err != nil {
		t.Fatalf("revoke vanished child through symlinked parent: %v", err)
	}
	if _, rem := a.toolReg.Roots(); len(rem) != 0 {
		t.Fatalf("extra roots remained after vanished-child alias revoke: %v", rem)
	}
}
