//go:build !windows && !(linux && !android) && !(darwin && !ios)

package pluginhost

import "testing"

// Where free disk is not measured it says so, and is never room: selection
// refuses a set with bytes still to write, and the store's write passes to
// the disk-full error.
func TestFreeDiskIsNotMeasuredHereAndSaysSo(t *testing.T) {
	if free, total, err := freeDiskAt(t.TempDir()); err == nil || free != 0 || total != 0 {
		t.Fatalf("free disk on this platform: %d of %d, %v", free, total, err)
	}
}
