//go:build linux && !android

package machine

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLinkPathThroughALinkTargetRouteOpenToAllIsPlacedOnlyInTheCheckedFolder(t *testing.T) {
	uid := os.Geteuid()
	rt, scratch := os.Getenv("AII_TEST_N36_ROUTE_RT"), os.Getenv("AII_TEST_N36_SCRATCH")
	if !filepath.IsAbs(rt) || !filepath.IsAbs(scratch) || !strings.HasPrefix(filepath.Clean(rt), filepath.Clean(scratch)+string(filepath.Separator)) {
		t.Skipf("NOT RUN as uid %d: AII_TEST_N36_ROUTE_RT (%q) names no folder under AII_TEST_N36_SCRATCH (%q)", uid, rt, scratch)
	}
	if st, err := os.Lstat(rt); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Skipf("NOT RUN as uid %d: %s is not the runner's link: %v", uid, rt, err)
	}
	resolved, rerr := filepath.EvalSymlinks(rt)
	if rerr != nil {
		t.Skipf("NOT RUN as uid %d: %s does not resolve: %v", uid, rt, rerr)
	}
	got, err := linkUnder(t, rt)
	exposed := fmt.Sprintf("XDG_RUNTIME_DIR names %s, and a folder above it can be changed by another account, so the machine service's link has no place here. XDG_RUNTIME_DIR must name this account's own runtime folder, as a login session of this account sets it.", rt)
	answer, at := "Own", "NONE"
	switch {
	case err == nil:
		at = filepath.Dir(got)
	case err.Error() == exposed:
		answer = "Exposed"
	default:
		answer = "OtherRefusal"
	}
	if row := os.Getenv("AII_TEST_N36_ROW"); filepath.IsAbs(row) {
		if werr := os.WriteFile(row, []byte(fmt.Sprintf("answer=%s link_at=%s\n", answer, at)), 0o644); werr != nil {
			t.Logf("the row file %s was not written: %v", row, werr)
		}
	}
	t.Logf("RAN as uid %d against %s (resolves to %s): LinkPath answers %q, %v", uid, rt, resolved, got, err)
	switch {
	case err == nil && filepath.Dir(filepath.Dir(got)) == resolved:
	case err != nil && err.Error() == exposed:
	default:
		t.Fatalf("as uid %d, LinkPath under %s (a link whose target route passes a folder open to all without sticky) answers %q, %v; want the link only in the checked folder %s, or no path and\n%q", uid, rt, got, err, resolved, exposed)
	}
}
