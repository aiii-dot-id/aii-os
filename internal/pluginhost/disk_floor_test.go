//go:build (linux && !android) || (darwin && !ios) || windows

package pluginhost

import (
	"errors"
	"math"
	"strings"
	"testing"
)

// THE FLOOR IS THE LOWER OF A SHARE OF THE VOLUME AND A CAP: 15% and 2 GiB by default, so a volume under
// about 13.3 GiB keeps less than 2 GiB free and a larger one keeps 2 GiB.
func TestTheFloorIsTheLowerOfItsPercentAndItsCap(t *testing.T) {
	for _, c := range []struct {
		name  string
		floor DiskFloor
		total int64
		want  int64
	}{
		{"defaults, a 10 GiB volume: its share", DiskFloor{}, 10 * gib, 3 * gib / 2},
		{"defaults, a 100 GiB volume: the cap", DiskFloor{}, 100 * gib, 2 * gib},
		{"defaults, just under where the share passes the cap", DiskFloor{}, 13 * gib, 13 * gib * 15 / 100},
		{"defaults, just over it", DiskFloor{}, 14 * gib, 2 * gib},
		{"defaults, the largest volume an int64 holds", DiskFloor{}, math.MaxInt64, 2 * gib},
		{"defaults, a total not measured: the cap", DiskFloor{}, 0, 2 * gib},
		{"a share the operator set", DiskFloor{Percent: 5}, 10 * gib, gib / 2},
		{"a cap the operator set", DiskFloor{CapBytes: gib}, 100 * gib, gib},
		{"both set, the share the lower", DiskFloor{Percent: 1, CapBytes: 4 * gib}, 100 * gib, gib},
		{"a whole-volume share, held by its cap", DiskFloor{Percent: 100, CapBytes: math.MaxInt64}, math.MaxInt64, math.MaxInt64},
	} {
		if got := c.floor.Of(c.total); got != c.want {
			t.Errorf("%s: %d of %d is %d, want %d", c.name, c.floor.Percent, c.total, got, c.want)
		}
	}
}

// A small volume: 10 GiB in all, 2.25 GiB free. The compact set needs
// 750,000,000 bytes more. The fixed 2 GiB this host kept previously left it
// 0.25 GiB and passed the set over; the default floor on this volume is
// 1.5 GiB, which leaves 0.75 GiB, and the set fits.
func TestASmallVolumeAdmitsASetUnderTheOldFixedFloor(t *testing.T) {
	s := declaredShape(t)
	opts := judgeOpts(s, gpuHost(11*gib), 0)
	opts.FreeDisk = func(string) (int64, int64, error) { return 9 * gib / 4, 10 * gib, nil }
	sel, err := judge(t, s, opts)
	if err != nil || sel.VariantID != "compact" {
		t.Fatalf("a 10 GiB volume with 2.25 GiB free: %q, %v", sel.VariantID, err)
	}
	why := reasonsText(verdictOf(t, sel.Sets, "large"))
	if !strings.Contains(why, "keeps 1.50 GB of that free") {
		t.Fatalf("the large set's words name the floor in force: %s", why)
	}
	// The same volume held to a cap of 2 GiB by a share of 25%: the floor
	// is 2 GiB again, and the set is passed over.
	opts.DiskFloor = DiskFloor{Percent: 25, CapBytes: 2 * gib}
	_, err = judge(t, s, opts)
	var refused *VariantSelectionError
	if !errors.As(err, &refused) {
		t.Fatalf("a changed floor did not take effect: %v", err)
	}
}

// A large volume keeps the 2 GiB floor: one byte short of it is short.
func TestALargeVolumeKeepsTheTwoGiBFloor(t *testing.T) {
	s := declaredShape(t)
	opts := judgeOpts(s, gpuHost(11*gib), 0)
	opts.FreeDisk = func(string) (int64, int64, error) { return 2*gib + 750_000_000 - 1, 100 * gib, nil }
	_, err := judge(t, s, opts)
	var refused *VariantSelectionError
	if !errors.As(err, &refused) {
		t.Fatalf("one byte under the floor admitted a set: %v", err)
	}
	opts.FreeDisk = func(string) (int64, int64, error) { return 2*gib + 750_000_000, 100 * gib, nil }
	if sel, err := judge(t, s, opts); err != nil || sel.VariantID != "compact" {
		t.Fatalf("exactly the floor beside the need: %q, %v", sel.VariantID, err)
	}
}

// The store's writer judges by the same floor at write time: a small
// volume's share, not the cap, and its words say which.
func TestStoreRoomHoldsASmallVolumeToItsPercent(t *testing.T) {
	store := t.TempDir()
	work := StoreWork{Entry: "v/small", View: &ViewWork{Models: []ModelDecl{{Name: "m", SHA256: strings.Repeat("a", 64), Size: 100_000_000}}}}
	small := func(string) (int64, int64, error) { return 1800 << 20, 10 * gib, nil }
	if err := StoreRoom(store, work, nil, small, DiskFloor{}); err != nil {
		t.Fatalf("1.8 GiB free of 10 GiB, 100 MB to write: %v", err)
	}
	err := StoreRoom(store, work, nil, small, DiskFloor{Percent: 20})
	var wait *MaterialWait
	if !errors.As(err, &wait) || !strings.Contains(wait.Cause, "2.00 GB stays free") {
		t.Fatalf("a share of 20%% on 10 GiB keeps 2 GiB: %v", err)
	}
	large := func(string) (int64, int64, error) { return 2*gib + 100_000_000 - 1, 100 * gib, nil }
	if err := StoreRoom(store, work, nil, large, DiskFloor{}); !errors.As(err, &wait) {
		t.Fatalf("one byte under 2 GiB on a large volume: %v", err)
	}
	// Unmeasured is not refused at write time: the disk-full error ends
	// the download (diskFull), as before.
	broken := func(string) (int64, int64, error) { return 0, 0, errors.New("statfs: input/output error") }
	if err := StoreRoom(store, work, nil, broken, DiskFloor{}); err != nil {
		t.Fatalf("an unmeasured volume at write time: %v", err)
	}
}
