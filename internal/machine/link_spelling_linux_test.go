//go:build linux && !android

package machine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkPathRefusesARuntimeFolderSpelledThroughAFolderOpenToAllWithoutSticky(t *testing.T) {
	uid := os.Geteuid()
	rt, scratch := os.Getenv("AII_TEST_N36_OPEN_RT"), os.Getenv("AII_TEST_N36_SCRATCH")
	if !filepath.IsAbs(rt) || !filepath.IsAbs(scratch) || !strings.HasPrefix(filepath.Clean(rt), filepath.Clean(scratch)+string(filepath.Separator)) {
		t.Skipf("NOT RUN as uid %d: AII_TEST_N36_OPEN_RT (%q) names no folder under AII_TEST_N36_SCRATCH (%q)", uid, rt, scratch)
	}
	if st, err := os.Lstat(rt); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Skipf("NOT RUN as uid %d: %s is not the runner's link: %v", uid, rt, err)
	}
	got, err := linkUnder(t, rt)
	want := fmt.Sprintf("XDG_RUNTIME_DIR names %s, and a folder above it can be changed by another account, so the machine service's link has no place here. XDG_RUNTIME_DIR must name this account's own runtime folder, as a login session of this account sets it.", rt)
	answer, at := "Own", got
	switch {
	case err != nil && err.Error() == want:
		answer, at = "Exposed", "NONE"
	case err != nil:
		answer, at = "OtherRefusal", "NONE"
	}
	if row := os.Getenv("AII_TEST_N36_ROW"); filepath.IsAbs(row) {
		if werr := os.WriteFile(row, []byte(fmt.Sprintf("answer=%s link_at=%s\n", answer, at)), 0o644); werr != nil {
			t.Logf("the row file %s was not written: %v", row, werr)
		}
	}
	t.Logf("RAN as uid %d against %s: LinkPath answers %q, %v", uid, rt, got, err)
	if got != "" || err == nil || err.Error() != want {
		t.Fatalf("as uid %d, LinkPath under %s (a link in a 0777 folder without sticky) answers %q, %v; want no path and\n%q", uid, rt, got, err, want)
	}
}
