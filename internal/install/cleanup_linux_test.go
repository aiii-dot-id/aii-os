//go:build linux && !android

package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func cleanupUnder(t *testing.T, owner func(string) (uint32, error)) bool {
	t.Helper()
	rt := t.TempDir()
	link := filepath.Join(rt, machineLinkDirName)
	if err := os.Mkdir(link, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", rt)
	prev := runtimeDirOwner
	t.Cleanup(func() { runtimeDirOwner = prev })
	runtimeDirOwner = owner
	removeEmptyLinkDir()
	_, err := os.Lstat(link)
	return err == nil
}

func TestTheCleanupKeepsTheLinkFolderInARuntimeDirectoryOfAnotherAccount(t *testing.T) {
	if !cleanupUnder(t, func(string) (uint32, error) { return uint32(os.Geteuid()) + 1, nil }) {
		t.Errorf("the cleanup removed aii-machine in a runtime directory known to be another account's; want it left")
	}
}

func TestTheCleanupKeepsTheLinkFolderWhereTheOwnerCouldNotBeLookedUp(t *testing.T) {
	if !cleanupUnder(t, func(string) (uint32, error) { return 0, errors.New("permission denied") }) {
		t.Errorf("the cleanup removed aii-machine in a runtime directory whose owner could not be looked up; want it left")
	}
}

func TestTheCleanupRemovesTheEmptyLinkFolderInTheAccountsOwnRuntimeDirectory(t *testing.T) {
	if cleanupUnder(t, func(string) (uint32, error) { return uint32(os.Geteuid()), nil }) {
		t.Errorf("the cleanup left aii-machine in the account's own runtime directory; want it removed")
	}
}

func realCleanup(t *testing.T, env string) bool {
	t.Helper()
	uid := os.Geteuid()
	rt, scratch := os.Getenv(env), os.Getenv("AII_TEST_N36_SCRATCH")
	if !filepath.IsAbs(rt) || !filepath.IsAbs(scratch) || !strings.HasPrefix(filepath.Clean(rt), filepath.Clean(scratch)+string(filepath.Separator)) {
		t.Skipf("NOT RUN as uid %d: %s (%q) names no folder under AII_TEST_N36_SCRATCH (%q)", uid, env, rt, scratch)
	}
	link := filepath.Join(rt, machineLinkDirName)
	if _, err := os.Lstat(link); err != nil {
		t.Skipf("NOT RUN as uid %d: the runner made no %s: %v", uid, link, err)
	}
	t.Setenv("XDG_RUNTIME_DIR", rt)
	removeEmptyLinkDir()
	_, err := os.Lstat(link)
	t.Logf("RAN as uid %d against %s: after the cleanup, lstat aii-machine: %v", uid, rt, err)
	return err == nil
}

func TestTheCleanupKeepsTheLinkFolderInARealRuntimeFolderOfAnotherAccount(t *testing.T) {
	if !realCleanup(t, "AII_TEST_N36_FOREIGN_RT") {
		t.Errorf("as uid %d, the cleanup removed aii-machine in a runtime folder of another account; want it left", os.Geteuid())
	}
}

func TestTheCleanupRemovesTheEmptyLinkFolderInARealOwnRuntimeFolder(t *testing.T) {
	if realCleanup(t, "AII_TEST_N36_OWN_RT") {
		t.Errorf("as uid %d, the cleanup left aii-machine in the account's own runtime folder; want it removed", os.Geteuid())
	}
}

func TestTheCleanupKeepsTheLinkFolderInARuntimeFolderSpelledThroughAFolderOpenToAllWithoutSticky(t *testing.T) {
	if !realCleanup(t, "AII_TEST_N36_OPEN_RT") {
		t.Errorf("as uid %d, the cleanup removed aii-machine through a spelling another account can change; want it left", os.Geteuid())
	}
}
