//go:build unix

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/plugincatalog"
	"github.com/aiii-dot-id/aii-os/internal/pluginfacility"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestD6207NonRegularPackageEntryRefusedPromptlyWithoutStallingOtherSlots(t *testing.T) {
	role, roots := newD6207TestRole(t)
	const (
		heldPairID   = "org.example.fifopair"
		singleFifoID = "org.example.fifosingle"
		healthyID    = "org.example.fifohealthy"
		installID    = "org.example.fifoinstall"
	)
	rawV1 := signD6207NativePkg(t, role, heldPairID, "1.0.0", []string{"fs.private"}, "v1")
	rawV2 := signD6207NativePkg(t, role, heldPairID, "1.1.0", []string{"fs.private"}, "v2")
	rawHealthy := signD6207NativePkg(t, role, healthyID, "1.0.0", []string{"fs.private"}, "healthy")
	rawInstall := signD6207NativePkg(t, role, installID, "1.0.0", []string{"fs.private"}, "install")
	urlInstall, shaInstall := servePackage(t, rawInstall)

	wd := t.TempDir()
	t.Chdir(wd)

	pairSlot := filepath.Join("plugins", heldPairID)
	if err := os.MkdirAll(pairSlot, 0o750); err != nil {
		t.Fatal(err)
	}
	v1Tmp := filepath.Join(wd, "v1.tmp")
	_ = os.WriteFile(v1Tmp, rawV1, 0o640)
	shaV1, _ := archiveSHA256(v1Tmp)
	v2Path := filepath.Join(pairSlot, heldPairID+"-1.1.0.aiiospkg")
	if err := os.WriteFile(v2Path, rawV2, 0o640); err != nil {
		t.Fatal(err)
	}
	shaV2, _ := archiveSHA256(v2Path)
	unblockFifo := func(p string) {
		t.Cleanup(func() {
			if f, err := os.OpenFile(p, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
		})
	}
	pairFifo := filepath.Join(pairSlot, "stall.aiiospkg")
	if err := syscall.Mkfifo(pairFifo, 0o640); err != nil {
		t.Fatal(err)
	}
	unblockFifo(pairFifo)
	if _, _, _, err := writeHeldMarkFor(pairSlot, heldMarkRecord{
		Version: "1.1.0", SHA256: shaV2, RequireBound: true,
		Prior: &heldMarkTarget{Version: "1.0.0", SHA256: shaV1},
	}); err != nil {
		t.Fatal(err)
	}

	singleSlot := filepath.Join("plugins", singleFifoID)
	if err := os.MkdirAll(singleSlot, 0o750); err != nil {
		t.Fatal(err)
	}
	singleFifo := filepath.Join(singleSlot, singleFifoID+"-1.0.0.aiiospkg")
	if err := syscall.Mkfifo(singleFifo, 0o640); err != nil {
		t.Fatal(err)
	}
	unblockFifo(singleFifo)
	if _, _, _, err := writeHeldMarkFor(singleSlot, heldMarkRecord{
		Version: "1.0.0", SHA256: shaV1, RequireBound: true,
	}); err != nil {
		t.Fatal(err)
	}

	sibDir := filepath.Join("plugins", "fifo-sib")
	if err := os.MkdirAll(sibDir, 0o750); err != nil {
		t.Fatal(err)
	}
	realFifo := filepath.Join(wd, "target.fifo")
	if err := syscall.Mkfifo(realFifo, 0o640); err != nil {
		t.Fatal(err)
	}
	unblockFifo(realFifo)
	if err := os.Symlink(realFifo, filepath.Join(sibDir, "link.aiiospkg")); err != nil {
		t.Fatal(err)
	}

	healthySlot := filepath.Join("plugins", healthyID)
	if err := os.MkdirAll(healthySlot, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(healthySlot, healthyID+"-1.0.0.aiiospkg"), rawHealthy, 0o640); err != nil {
		t.Fatal(err)
	}

	catDir, _, root := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{{
			ID: installID, Version: "1.0.0", Tier: "T3",
			Packages: []plugincatalog.CatalogPackage{{
				Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(),
				URL: urlInstall, SHA256: shaInstall, Size: int64(len(rawInstall)),
			}},
		}},
	})

	a := New(defaultConfig())
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", root, nil)
	a.pkgFetch = loopbackFetcher()

	runBounded := func(label string, fn func()) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			fn()
		}()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatalf("%s stalled for >3s on non-regular FIFO entry", label)
		}
	}

	runBounded("packagefmt.VerifyFile(FIFO)", func() {
		_, err := packagefmt.VerifyFile(singleFifo, roots)
		var pkgErr *packagefmt.Error
		if !errors.As(err, &pkgErr) || pkgErr.Reason != packagefmt.ReasonEnvelopeMalformed {
			t.Errorf("VerifyFile(FIFO) = %v, want ENVELOPE_MALFORMED *packagefmt.Error", err)
		}
	})

	var disc pluginfacility.Discovery
	runBounded("discoverPlugins", func() {
		disc = a.discoverPlugins()
	})
	foundHealthy, ambigPair := false, false
	for _, f := range disc.Found {
		if f.Dir == healthySlot {
			foundHealthy = true
		}
	}
	for _, dir := range disc.Ambiguous {
		if dir == pairSlot {
			ambigPair = true
		}
	}
	if !ambigPair || !foundHealthy {
		t.Fatalf("discoverPlugins with FIFO unexpected: ambigPair=%v foundHealthy=%v disc=%+v", ambigPair, foundHealthy, disc)
	}

	runBounded("StartPluginBound(pairSlot)", func() {
		if err := a.StartPluginBound(heldPairID, "1.1.0", shaV2); err == nil {
			t.Error("StartPluginBound unexpectedly succeeded on slot with FIFO")
		}
	})
	runBounded("StartPluginBound(singleSlot)", func() {
		if err := a.StartPluginBound(singleFifoID, "1.0.0", shaV1); err == nil {
			t.Error("StartPluginBound unexpectedly succeeded on single-FIFO slot")
		}
	})
	if rec, exists, rerr := readHeldMark(pairSlot); rerr != nil || !exists || rec.SHA256 != shaV2 || rec.Prior == nil {
		t.Fatalf("pairSlot hold mark altered: rec=%+v exists=%v err=%v", rec, exists, rerr)
	}
	if rec, exists, rerr := readHeldMark(singleSlot); rerr != nil || !exists || rec.SHA256 != shaV1 {
		t.Fatalf("singleSlot hold mark altered: rec=%+v exists=%v err=%v", rec, exists, rerr)
	}

	runBounded("InstallFromCatalog(unrelated)", func() {
		if err := a.InstallFromCatalog(context.Background(), installID); err != nil {
			t.Errorf("unrelated catalog install stalled or failed beside FIFO sibling: %v", err)
		}
	})
	if gotSHA, err := singleSlotArchiveSHA256(filepath.Join("plugins", installID)); err != nil || gotSHA != shaInstall {
		t.Fatalf("unrelated install slot archive mismatch: sha=%s err=%v", gotSHA, err)
	}
}

func TestD6207SiblingDigestIndeterminateStatErrorFailsClosed(t *testing.T) {
	role, roots := newD6207TestRole(t)
	wd := t.TempDir()
	t.Chdir(wd)

	const (
		warmID   = "org.example.eloopwarm"
		targetID = "org.example.elooptarget"
	)
	rawWarm := signD6207NativePkg(t, role, warmID, "1.0.0", []string{"fs.private"}, "warm")
	rawTarget := signD6207NativePkg(t, role, targetID, "1.0.0", []string{"fs.private"}, "target")

	sibDir := filepath.Join("plugins", "custom-eloop")
	sibPath := filepath.Join(sibDir, "pkg.aiiospkg")
	if err := os.MkdirAll(sibDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sibPath, []byte("invalid-pkg-bytes"), 0o640); err != nil {
		t.Fatal(err)
	}

	uW, sW := servePackage(t, rawWarm)
	uT, sT := servePackage(t, rawTarget)
	catDir, _, catRoot := signedCatalogDir(t, wd, plugincatalog.Index{
		Version: 1,
		Plugins: []plugincatalog.CatalogEntry{
			{ID: warmID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uW, SHA256: sW, Size: int64(len(rawWarm))}}},
			{ID: targetID, Version: "1.0.0", Tier: "T3", Packages: []plugincatalog.CatalogPackage{{Platform: packagefmt.HostPlatform(), Arch: packagefmt.HostArch(), URL: uT, SHA256: sT, Size: int64(len(rawTarget))}}},
		},
	})

	a := New(defaultConfig())
	a.sweepPoke = make(chan struct{}, 4)
	a.pluginOpts = &pluginhost.Options{Roots: roots}
	a.catalog.Open(catDir, "", catRoot, nil)
	a.pkgFetch = loopbackFetcher()

	if err := a.InstallFromCatalog(context.Background(), warmID); err != nil {
		t.Fatalf("warm install failed: %v", err)
	}
	memo, ok := a.getSiblingMemo(sibPath)
	if !ok || memo.rawSHA256 == "" {
		t.Fatalf("expected warmed memo for %s", sibPath)
	}
	memo.verifiedAt = time.Unix(0, memo.stamp.ctimeNano)
	a.storeSiblingMemo(sibPath, memo)

	var injected atomic.Bool
	a.afterSiblingHashOpen = func(p string) {
		if filepath.Clean(p) == filepath.Clean(sibPath) && injected.CompareAndSwap(false, true) {
			_ = os.Remove(sibPath)
			_ = os.Symlink(filepath.Base(sibPath), sibPath)
		}
	}

	err := a.InstallFromCatalog(context.Background(), targetID)
	if !injected.Load() {
		t.Fatal("afterSiblingHashOpen did not inject ELOOP symlink")
	}
	var ref *CatalogInstallRefusal
	if !errors.As(err, &ref) || ref.Reason != "place" {
		t.Fatalf("expected place refusal on indeterminate ELOOP stat error after digest match, got %v", err)
	}
	if _, serr := os.Stat(filepath.Join("plugins", targetID)); !errors.Is(serr, os.ErrNotExist) {
		t.Fatalf("indeterminate stat error reused stale negative verdict and created plugins/%s", targetID)
	}
}
