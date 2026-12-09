//go:build linux && !android

package machine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func linkUnder(t *testing.T, rt string) (string, error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SUDO_USER", "")
	t.Setenv("XDG_RUNTIME_DIR", rt)
	return LinkPath(filepath.Join(t.TempDir(), "machine"))
}

func TestLinkPathRefusesARealRuntimeDirectoryOfAnotherAccount(t *testing.T) {
	uid := os.Geteuid()
	rt := os.Getenv("AII_TEST_ROOT_OWNED_DIR")
	if !filepath.IsAbs(rt) {
		t.Skipf("NOT RUN as uid %d: AII_TEST_ROOT_OWNED_DIR names no directory of another account", uid)
	}
	st, err := os.Stat(rt)
	if err != nil {
		t.Skipf("NOT RUN as uid %d: %s cannot be asked whose it is: %v", uid, rt, err)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || int(sys.Uid) == uid {
		t.Skipf("NOT RUN as uid %d: %s is this account's own, so it is not another's", uid, rt)
	}
	got, err := linkUnder(t, rt)
	if got != "" || err == nil {
		t.Fatalf("as uid %d, LinkPath under %s (owner %d) answers %q, %v; want no path and a refusal", uid, rt, sys.Uid, got, err)
	}
	var typed *AnothersRuntimeDirError
	if !errors.As(err, &typed) || typed.Dir != rt || !errors.Is(err, ErrAnothersRuntimeDir) || errors.Is(err, ErrNoRuntimeDir) {
		t.Fatalf("as uid %d, LinkPath under %s (owner %d) refuses with %v; want an AnothersRuntimeDirError naming it, and not ErrNoRuntimeDir", uid, rt, sys.Uid, err)
	}
	t.Logf("RAN as uid %d against %s (owner %d): %v", uid, rt, sys.Uid, err)
}

func TestLinkPathLiesInTheAccountsOwnRuntimeDirectoryListableOrNot(t *testing.T) {
	for _, mode := range []os.FileMode{0o700, 0o000} {
		rt := filepath.Join(t.TempDir(), "run")
		if err := os.Mkdir(rt, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(rt, 0o700) })
		got, err := linkUnder(t, rt)
		if err != nil || !strings.HasPrefix(got, rt+string(filepath.Separator)+"aii-machine") || filepath.Base(got) != linkFileName {
			t.Errorf("as uid %d, LinkPath under the account's own %s (mode %o) answers %q, %v; want the link under it", os.Geteuid(), rt, mode, got, err)
		}
	}
}

func TestLinkPathUnderARuntimeDirectoryWhoseOwnerCannotBeLookedUpPlacesNoLink(t *testing.T) {
	rt := filepath.Join(t.TempDir(), "not-made")
	_, statErr := os.Stat(rt)
	got, err := linkUnder(t, rt)
	if got != "" || err == nil {
		t.Fatalf("LinkPath under %s, which is not made, answers %q, %v; want no path and a refusal", rt, got, err)
	}
	want := fmt.Sprintf("XDG_RUNTIME_DIR names %s, and who owns it could not be looked up: %v, so the machine service's link is not placed there. XDG_RUNTIME_DIR must name this account's own runtime folder, as a login session of this account sets it.", rt, statErr)
	if err.Error() != want || errors.Is(err, ErrAnothersRuntimeDir) || errors.Is(err, ErrNoRuntimeDir) {
		t.Errorf("LinkPath under %s refuses with\n%q\nwant\n%q, neither another's nor ErrNoRuntimeDir", rt, err.Error(), want)
	}
}

func ancestryCase(t *testing.T, which string) string {
	t.Helper()
	uid := os.Geteuid()
	base, scratch := os.Getenv("AII_TEST_N36_ANCESTRY"), os.Getenv("AII_TEST_N36_SCRATCH")
	if !filepath.IsAbs(base) || !filepath.IsAbs(scratch) || !strings.HasPrefix(filepath.Clean(base), filepath.Clean(scratch)+string(filepath.Separator)) {
		t.Skipf("NOT RUN as uid %d: AII_TEST_N36_ANCESTRY (%q) names no folder under AII_TEST_N36_SCRATCH (%q)", uid, base, scratch)
	}
	rt := filepath.Join(base, which, strconv.Itoa(uid))
	st, err := os.Stat(rt)
	if err != nil {
		t.Skipf("NOT RUN as uid %d: %s: %v", uid, rt, err)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || int(sys.Uid) != uid {
		t.Skipf("NOT RUN as uid %d: %s is not this account's own", uid, rt)
	}
	return rt
}

func ancestryRefused(t *testing.T, which string) {
	rt := ancestryCase(t, which)
	got, err := linkUnder(t, rt)
	want := fmt.Sprintf("XDG_RUNTIME_DIR names %s, and a folder above it can be changed by another account, so the machine service's link has no place here. XDG_RUNTIME_DIR must name this account's own runtime folder, as a login session of this account sets it.", rt)
	if got != "" || err == nil || err.Error() != want {
		t.Fatalf("as uid %d, LinkPath under %s answers %q, %v; want no path and\n%q", os.Geteuid(), rt, got, err, want)
	}
	t.Logf("RAN as uid %d against %s: %v", os.Geteuid(), rt, err)
}

func ancestryAdmitted(t *testing.T, which string) {
	rt := ancestryCase(t, which)
	got, err := linkUnder(t, rt)
	if err != nil || !strings.HasPrefix(got, rt+string(filepath.Separator)+"aii-machine") {
		t.Fatalf("as uid %d, LinkPath under %s answers %q, %v; want the link under it", os.Geteuid(), rt, got, err)
	}
	t.Logf("RAN as uid %d against %s: %s", os.Geteuid(), rt, got)
}

func TestLinkPathRefusesARuntimeDirectoryUnderAFolderOfAnotherAccount(t *testing.T) {
	ancestryRefused(t, "foreign")
}

func TestLinkPathRefusesARuntimeDirectoryUnderAFolderOpenToAllWithoutSticky(t *testing.T) {
	ancestryRefused(t, "open")
}

func TestLinkPathTakesARuntimeDirectoryUnderAStickyFolderOpenToAll(t *testing.T) {
	ancestryAdmitted(t, "sticky")
}

func TestLinkPathTakesARuntimeDirectoryInTheStockRunUserLayout(t *testing.T) {
	ancestryAdmitted(t, filepath.Join("run", "user"))
}

func TestASuccessorCheckRefusedForItsRuntimeDirectorySaysSoAndClaimsNoWait(t *testing.T) {
	logs := logsink.CaptureForTest(t)
	root := shortDir(t)
	dir := filepath.Join(root, "m")
	slot := slotDir(t, root, "identity-0")
	prog := programFile(t, root)
	notMade := filepath.Join(root, "not-made")
	t.Setenv("XDG_RUNTIME_DIR", os.Getenv("XDG_RUNTIME_DIR"))
	successor := func() error { return os.Setenv("XDG_RUNTIME_DIR", notMade) }
	r := serve(t, Options{Dir: dir, Program: prog, StartupSlots: startupSlots(slot), Successor: successor, watchEvery: 20 * time.Millisecond})
	replaceProgram(t, prog)
	if err := r.waitEnd(t, successorWait+20*time.Second); !errors.Is(err, ErrHandover) {
		t.Fatalf("the old service must hand over: %v", err)
	}
	said := "whether the newer program took the link could not be checked: XDG_RUNTIME_DIR names " + notMade + ", and who owns it could not be looked up: "
	if !logs.Contains(said) || !logs.Contains("This one exits regardless.") || logs.Contains("did not take the link within") {
		t.Errorf("the log does not say %q... alone:\n%s", said, logs.String())
	}
}

func TestLinkPathWithNoRuntimeDirectoryIsStillErrNoRuntimeDir(t *testing.T) {
	for _, rt := range []string{"", "run/user/1000"} {
		if got, err := linkUnder(t, rt); got != "" || !errors.Is(err, ErrNoRuntimeDir) || errors.Is(err, ErrAnothersRuntimeDir) {
			t.Errorf("XDG_RUNTIME_DIR=%q: LinkPath answers %q, %v; want no path and ErrNoRuntimeDir", rt, got, err)
		}
	}
}
