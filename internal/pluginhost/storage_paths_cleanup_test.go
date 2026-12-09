package pluginhost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
)

func TestPluginDataUsageDiscoverAndRemovePreservesForeignAliases(t *testing.T) {
	base := t.TempDir()
	targetID := "org.example.alpha"
	otherID := "org.example.beta"

	targetDir := pluginStorageDir(base, targetID)
	otherDir := pluginStorageDir(base, otherID)
	if err := os.MkdirAll(filepath.Join(targetDir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "state.json"), []byte("1234567890"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(targetDir, "sub", "cache.bin"), []byte("abcd"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "keep.json"), []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := atomicfile.LinkDir(targetDir, filepath.Join(base, sanitizeToken(targetID))); err != nil {
		t.Fatal(err)
	}
	if err := atomicfile.LinkDir(otherDir, filepath.Join(base, sanitizeToken(otherID))); err != nil {
		t.Fatal(err)
	}

	scan, err := ScanPluginData(base)
	if err != nil {
		t.Fatalf("ScanPluginData: %v", err)
	}
	foundTarget, foundOther := false, false
	for _, id := range scan.IDs {
		if id == targetID {
			foundTarget = true
		}
		if id == otherID {
			foundOther = true
		}
	}
	if !foundTarget || !foundOther {
		t.Fatalf("ScanPluginData.IDs = %v, want both %s and %s", scan.IDs, targetID, otherID)
	}

	files, bytes, err := PluginDataUsage(base, targetID)
	if err != nil {
		t.Fatalf("PluginDataUsage: %v", err)
	}
	if files != 2 || bytes != 14 {
		t.Fatalf("PluginDataUsage = (%d, %d), want (2, 14)", files, bytes)
	}

	rm, err := RemovePluginData(context.Background(), base, targetID)
	if err != nil {
		t.Fatalf("RemovePluginData: %v", err)
	}
	if !rm.DataRemoved || rm.Files != 2 || rm.Bytes != 14 {
		t.Fatalf("RemovePluginData = %+v, want DataRemoved=true Files=2 Bytes=14", rm)
	}
	if _, err := os.Lstat(targetDir); !os.IsNotExist(err) {
		t.Fatalf("expected target data dir removed, err=%v", err)
	}
	if _, err := os.Lstat(filepath.Join(base, sanitizeToken(targetID))); !os.IsNotExist(err) {
		t.Fatalf("expected target compatibility link removed, err=%v", err)
	}

	got, err := os.ReadFile(filepath.Join(otherDir, "keep.json"))
	if err != nil || string(got) != "keep-me" {
		t.Fatalf("other plugin data damaged: got=%q err=%v", string(got), err)
	}
	if _, err := os.Lstat(filepath.Join(base, sanitizeToken(otherID))); err != nil {
		t.Fatalf("other plugin compatibility link removed: %v", err)
	}

	if _, err := RemovePluginData(context.Background(), base, "../escape"); err == nil {
		t.Fatal("expected traversal plugin ID to be refused")
	}
}

func TestPluginDataContainmentRejectsRedirectedParentAndPreservesLeafLink(t *testing.T) {
	t.Run("redirected_by_id_parent_refused", func(t *testing.T) {
		base := t.TempDir()
		outside := t.TempDir()
		id := "org.example.victim"
		outsideLeaf := filepath.Join(outside, PluginStorageLeaf(id))
		if err := os.MkdirAll(outsideLeaf, 0o700); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(outsideLeaf, "precious.txt")
		if err := os.WriteFile(sentinel, []byte("do-not-delete"), 0o600); err != nil {
			t.Fatal(err)
		}

		if err := os.Symlink(outside, filepath.Join(base, ".by-id")); err != nil {
			t.Fatal(err)
		}

		if _, _, err := PluginDataUsage(base, id); err == nil {
			t.Fatal("PluginDataUsage followed redirected .by-id parent symlink")
		}
		if _, err := ScanPluginData(base); err == nil {
			t.Fatal("ScanPluginData followed redirected .by-id parent symlink")
		}
		if _, err := RemovePluginData(context.Background(), base, id); err == nil {
			t.Fatal("RemovePluginData followed redirected .by-id parent symlink")
		}
		raw, err := os.ReadFile(sentinel)
		if err != nil || string(raw) != "do-not-delete" {
			t.Fatalf("external sentinel damaged through redirected .by-id: raw=%q err=%v", string(raw), err)
		}
	})

	t.Run("supported_operator_leaf_link_preserved", func(t *testing.T) {
		base := t.TempDir()
		externalTarget := t.TempDir()
		externalFile := filepath.Join(externalTarget, "operator-owned.dat")
		if err := os.WriteFile(externalFile, []byte("keep-external-tree"), 0o600); err != nil {
			t.Fatal(err)
		}
		id := "org.example.linked"
		nsDir := filepath.Join(base, ".by-id")
		if err := os.MkdirAll(nsDir, 0o700); err != nil {
			t.Fatal(err)
		}
		leafPath := pluginStorageDir(base, id)
		if err := os.Symlink(externalTarget, leafPath); err != nil {
			t.Fatal(err)
		}

		files, bytes, err := PluginDataUsage(base, id)
		if err != nil || files != 1 || bytes != 0 {
			t.Fatalf("PluginDataUsage on leaf symlink = (%d, %d, %v), want (1, 0, nil)", files, bytes, err)
		}
		rm, err := RemovePluginData(context.Background(), base, id)
		if err != nil || !rm.DataRemoved || rm.Files != 1 || rm.Bytes != 0 {
			t.Fatalf("RemovePluginData on leaf symlink = (%+v, %v), want DataRemoved=true Files=1 Bytes=0", rm, err)
		}
		if _, err := os.Lstat(leafPath); !os.IsNotExist(err) {
			t.Fatalf("leaf symlink was not removed: err=%v", err)
		}
		raw, err := os.ReadFile(externalFile)
		if err != nil || string(raw) != "keep-external-tree" {
			t.Fatalf("external target tree behind leaf link was damaged: raw=%q err=%v", string(raw), err)
		}
	})
}

func TestPluginDataDiscoveryCollidingPairLongDottedIDAndUnreadableBase(t *testing.T) {
	base := t.TempDir()
	incumbent := "org.example.a"
	newcomer := "org.example_a"
	longDotted := "a.b.c.d.e.f.g.h.i.j.k.l.m.n.o"

	dirA, err := upgradePluginDir(context.Background(), base, incumbent, func(context.Context) ([]string, error) {
		return []string{incumbent}, nil
	})
	if err != nil {
		t.Fatalf("upgradePluginDir(%s): %v", incumbent, err)
	}
	dirB, err := upgradePluginDir(context.Background(), base, newcomer, func(context.Context) ([]string, error) {
		return []string{incumbent, newcomer}, nil
	})
	if err != nil {
		t.Fatalf("upgradePluginDir(%s): %v", newcomer, err)
	}
	dirLong, err := upgradePluginDir(context.Background(), base, longDotted, nil)
	if err != nil {
		t.Fatalf("upgradePluginDir(%s): %v", longDotted, err)
	}
	for _, d := range []string{dirA, dirB, dirLong} {
		if err := os.WriteFile(filepath.Join(d, "data.bin"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	orphanID := "org.example.already.removed.before.markers"
	orphanLeaf := PluginStorageLeaf(orphanID)
	orphanDir := filepath.Join(base, ".by-id", orphanLeaf)
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "retained.dat"), []byte("orphan-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	badMarkerID := "org.example.bad.marker"
	badMarkerLeaf := PluginStorageLeaf(badMarkerID)
	badMarkerDir := filepath.Join(base, ".by-id", badMarkerLeaf)
	if err := os.MkdirAll(badMarkerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(badMarkerDir+".id", 0o700); err != nil {
		t.Fatal(err)
	}

	if target, err := os.Readlink(filepath.Join(base, sanitizeToken(incumbent))); err != nil || filepath.Base(target) != PluginStorageLeaf(incumbent) {
		t.Fatalf("expected incumbent alias preserved, got target=%q err=%v", target, err)
	}

	scan, err := ScanPluginData(base)
	if err != nil {
		t.Fatalf("ScanPluginData: %v", err)
	}
	gotSet := map[string]bool{}
	for _, id := range scan.IDs {
		gotSet[id] = true
	}
	for _, want := range []string{incumbent, newcomer, longDotted} {
		if !gotSet[want] {
			t.Fatalf("ScanPluginData.IDs = %v, missing %q", scan.IDs, want)
		}
	}
	leafSet := map[string]bool{}
	for _, leaf := range scan.Leaves {
		leafSet[leaf] = true
	}
	if !leafSet[orphanLeaf] || !leafSet[badMarkerLeaf] {
		t.Fatalf("ScanPluginData.Leaves = %v, missing orphan/bad-marker leaves", scan.Leaves)
	}
	if len(scan.MarkerErrors) != 1 {
		t.Fatalf("ScanPluginData.MarkerErrors = %v, want 1 unreadable marker error", scan.MarkerErrors)
	}
	ofiles, obytes, err := PluginDataLeafUsage(base, orphanLeaf)
	if err != nil || ofiles != 1 || obytes != int64(len("orphan-bytes")) {
		t.Fatalf("PluginDataLeafUsage(orphan) = (%d, %d, %v), want (1, %d, nil)", ofiles, obytes, err, len("orphan-bytes"))
	}

	if rm, err := RemovePluginData(context.Background(), base, newcomer); err != nil || !rm.DataRemoved || !rm.MarkerRemoved {
		t.Fatalf("RemovePluginData(%s) = (%+v, %v)", newcomer, rm, err)
	}
	if _, err := os.Lstat(dirB + ".id"); !os.IsNotExist(err) {
		t.Fatalf("expected newcomer .id marker removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dirA, "data.bin")); err != nil {
		t.Fatalf("incumbent data harmed by newcomer removal: %v", err)
	}

	notADir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notADir, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ScanPluginData(notADir); err == nil {
		t.Fatal("ScanPluginData on non-directory base returned nil error, want refusal")
	}
}

func TestPluginDataPartialMarkerFailureRetryAndSyncErrors(t *testing.T) {
	t.Run("marker_unlink_failure_then_retry", func(t *testing.T) {
		base := t.TempDir()
		const id = "org.example.marker.retry"
		dir, err := upgradePluginDir(context.Background(), base, id, nil)
		if err != nil {
			t.Fatalf("upgradePluginDir: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.bin"), []byte("1234567890"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "b.bin"), []byte("abcd"), 0o600); err != nil {
			t.Fatal(err)
		}
		markerPath := dir + ".id"

		origMarker := removePluginDataOwnerMarker
		removePluginDataOwnerMarker = func(*os.Root, string) error { return errors.New("injected marker EIO") }
		t.Cleanup(func() { removePluginDataOwnerMarker = origMarker })

		rm1, err := RemovePluginData(context.Background(), base, id)
		if err == nil || !strings.Contains(err.Error(), "injected marker EIO") {
			t.Fatalf("first RemovePluginData: got err=%v, want injected marker EIO", err)
		}
		if !rm1.DataRemoved || rm1.MarkerRemoved || rm1.Files != 2 || rm1.Bytes != 14 {
			t.Fatalf("first RemovePluginData = %+v, want DataRemoved=true MarkerRemoved=false Files=2 Bytes=14", rm1)
		}
		if _, serr := os.Lstat(dir); !os.IsNotExist(serr) {
			t.Fatalf("expected data dir deleted before marker failure, err=%v", serr)
		}
		if _, serr := os.Lstat(markerPath); serr != nil {
			t.Fatalf("expected owner marker still present after failed unlink, err=%v", serr)
		}

		scanAfterPartial, serr := ScanPluginData(base)
		if serr != nil {
			t.Fatalf("ScanPluginData after partial marker failure: %v", serr)
		}
		foundPending := false
		for _, sid := range scanAfterPartial.IDs {
			if sid == id {
				foundPending = true
			}
		}
		if !foundPending {
			t.Fatalf("ScanPluginData.IDs = %v, missing %q for verified remaining owner marker", scanAfterPartial.IDs, id)
		}
		if len(scanAfterPartial.OrphanMarkerIDs) != 1 || scanAfterPartial.OrphanMarkerIDs[0] != id {
			t.Fatalf("ScanPluginData.OrphanMarkerIDs = %v, want [%s]", scanAfterPartial.OrphanMarkerIDs, id)
		}

		removePluginDataOwnerMarker = origMarker
		rm2, err := RemovePluginData(context.Background(), base, id)
		if err != nil {
			t.Fatalf("retry RemovePluginData: %v", err)
		}
		if rm2.DataRemoved || !rm2.MarkerRemoved || rm2.Files != 0 || rm2.Bytes != 0 {
			t.Fatalf("retry RemovePluginData = %+v, want DataRemoved=false MarkerRemoved=true Files=0 Bytes=0", rm2)
		}
		if _, serr := os.Lstat(markerPath); !os.IsNotExist(serr) {
			t.Fatalf("expected owner marker removed on retry, err=%v", serr)
		}
		scanAfterRetry, serr := ScanPluginData(base)
		if serr != nil || len(scanAfterRetry.IDs) != 0 || len(scanAfterRetry.OrphanMarkerIDs) != 0 {
			t.Fatalf("ScanPluginData after marker retry = (%+v, %v), want empty", scanAfterRetry, serr)
		}
	})

	t.Run("sync_dir_failure_surfaced", func(t *testing.T) {
		for _, target := range []string{".by-id", "base"} {
			t.Run(target, func(t *testing.T) {
				base := t.TempDir()
				const id = "org.example.sync.fail"
				dir, err := upgradePluginDir(context.Background(), base, id, nil)
				if err != nil {
					t.Fatalf("upgradePluginDir: %v", err)
				}
				if err := os.WriteFile(filepath.Join(dir, "a.bin"), []byte("xyz"), 0o600); err != nil {
					t.Fatal(err)
				}
				wantPath := base
				if target == ".by-id" {
					wantPath = filepath.Join(base, ".by-id")
				}
				wantInfo, err := os.Stat(wantPath)
				if err != nil {
					t.Fatal(err)
				}
				origSync := syncPluginDataRoot
				syncPluginDataRoot = func(r *os.Root) error {
					d, oerr := r.Open(".")
					if oerr == nil {
						fi, serr := d.Stat()
						d.Close()
						if serr == nil && os.SameFile(fi, wantInfo) {
							return errors.New("injected sync EIO")
						}
					}
					return origSync(r)
				}
				t.Cleanup(func() { syncPluginDataRoot = origSync })

				rm, err := RemovePluginData(context.Background(), base, id)
				if err == nil || !strings.Contains(err.Error(), "injected sync EIO") {
					t.Fatalf("RemovePluginData with %s sync failure: got err=%v, want injected sync EIO", target, err)
				}
				if !rm.DataRemoved || !rm.MarkerRemoved || !rm.SyncFailed || rm.Synced || rm.Files != 1 || rm.Bytes != 3 {
					t.Fatalf("RemovePluginData with %s sync failure = %+v, want DataRemoved=true MarkerRemoved=true SyncFailed=true Synced=false Files=1 Bytes=3", target, rm)
				}

				rm2, err := RemovePluginData(context.Background(), base, id)
				if err == nil || !strings.Contains(err.Error(), "injected sync EIO") || !rm2.SyncFailed || rm2.Synced {
					t.Fatalf("retry RemovePluginData with persistent %s sync failure = (%+v, %v), want SyncFailed + injected sync EIO", target, rm2, err)
				}

				syncPluginDataRoot = origSync
				if rm3, err := RemovePluginData(context.Background(), base, id); err != nil || rm3.SyncFailed || !rm3.Synced {
					t.Fatalf("retry RemovePluginData after %s sync recovery = (%+v, %v), want nil with Synced=true", target, rm3, err)
				}
			})
		}
	})

	t.Run("partial_removeall_one_child_removed_one_retained", func(t *testing.T) {
		base := t.TempDir()
		const id = "org.example.partial.tree"
		dir, err := upgradePluginDir(context.Background(), base, id, nil)
		if err != nil {
			t.Fatalf("upgradePluginDir: %v", err)
		}
		gonePath := filepath.Join(dir, "gone.txt")
		keptPath := filepath.Join(dir, "kept.txt")
		if err := os.WriteFile(gonePath, []byte("delete"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keptPath, []byte("keep-data"), 0o600); err != nil {
			t.Fatal(err)
		}
		origTree := removePluginDataTree
		removePluginDataTree = func(nsRoot *os.Root, leaf string) error {
			if err := nsRoot.Remove(filepath.Join(leaf, "gone.txt")); err != nil {
				return err
			}
			return errors.New("injected partial RemoveAll EPERM on kept.txt")
		}
		t.Cleanup(func() { removePluginDataTree = origTree })

		rm, err := RemovePluginData(context.Background(), base, id)
		if err == nil || !strings.Contains(err.Error(), "incomplete") {
			t.Fatalf("partial RemoveAll: got err=%v, want incomplete error", err)
		}
		if !rm.PartialDataRemoval || rm.DataRemoved || rm.Files != 1 || rm.Bytes != 6 || rm.RemainingFiles != 1 || rm.RemainingBytes != 9 {
			t.Fatalf("partial RemoveAll result = %+v, want PartialDataRemoval=true Files=1 Bytes=6 RemainingFiles=1 RemainingBytes=9", rm)
		}
		if _, serr := os.Lstat(gonePath); !os.IsNotExist(serr) {
			t.Fatalf("expected gone.txt removed on disk, err=%v", serr)
		}
		raw, rerr := os.ReadFile(keptPath)
		if rerr != nil || string(raw) != "keep-data" {
			t.Fatalf("expected kept.txt retained on disk, got raw=%q err=%v", string(raw), rerr)
		}
	})

	t.Run("marker_only_refuses_returned_leaf_and_succeeds_when_absent", func(t *testing.T) {
		base := t.TempDir()
		const id = "org.example.marker.only"
		dir, err := upgradePluginDir(context.Background(), base, id, nil)
		if err != nil {
			t.Fatalf("upgradePluginDir: %v", err)
		}
		filePath := filepath.Join(dir, "keep.txt")
		if err := os.WriteFile(filePath, []byte("precious"), 0o600); err != nil {
			t.Fatal(err)
		}
		markerPath := dir + ".id"

		rm, err := RemovePluginDataMarkerOnly(context.Background(), base, id)
		if err == nil || !strings.Contains(err.Error(), "has returned on disk") {
			t.Fatalf("RemovePluginDataMarkerOnly with present leaf: got (%+v, %v), want refusal", rm, err)
		}
		if rm.DataRemoved || rm.MarkerRemoved {
			t.Fatalf("refused RemovePluginDataMarkerOnly reported mutation: %+v", rm)
		}
		if raw, rerr := os.ReadFile(filePath); rerr != nil || string(raw) != "precious" {
			t.Fatalf("data file damaged by refused marker-only removal: raw=%q err=%v", string(raw), rerr)
		}
		if _, serr := os.Lstat(markerPath); serr != nil {
			t.Fatalf("marker damaged by refused marker-only removal: err=%v", serr)
		}

		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(markerPath, []byte("org.example.other\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if rmBad, err := RemovePluginDataMarkerOnly(context.Background(), base, id); err == nil || rmBad.MarkerRemoved {
			t.Fatalf("RemovePluginDataMarkerOnly accepted mismatched marker: (%+v, %v)", rmBad, err)
		}
		if raw, rerr := os.ReadFile(markerPath); rerr != nil || string(raw) != "org.example.other\n" {
			t.Fatalf("mismatched marker damaged: raw=%q err=%v", string(raw), rerr)
		}
		if err := os.WriteFile(markerPath, []byte(id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		rm2, err := RemovePluginDataMarkerOnly(context.Background(), base, id)
		if err != nil || rm2.DataRemoved || !rm2.MarkerRemoved {
			t.Fatalf("RemovePluginDataMarkerOnly with absent leaf = (%+v, %v), want MarkerRemoved=true", rm2, err)
		}
		if _, serr := os.Lstat(markerPath); !os.IsNotExist(serr) {
			t.Fatalf("expected marker removed when leaf absent, err=%v", serr)
		}

		if err := SyncPluginDataDir(base); err != nil {
			t.Fatalf("SyncPluginDataDir: %v", err)
		}
		origSync := syncPluginDataRoot
		syncPluginDataRoot = func(*os.Root) error { return errors.New("injected sync-only EIO") }
		t.Cleanup(func() { syncPluginDataRoot = origSync })
		if err := SyncPluginDataDir(base); err == nil || !strings.Contains(err.Error(), "injected sync-only EIO") {
			t.Fatalf("SyncPluginDataDir with failure: got %v, want injected sync-only EIO", err)
		}
	})

	t.Run("sync_dir_refuses_missing_base_or_namespace", func(t *testing.T) {
		missingBase := filepath.Join(t.TempDir(), "absent-plugins-data")
		if err := SyncPluginDataDir(missingBase); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("SyncPluginDataDir on missing base: got %v, want fs.ErrNotExist", err)
		}
		emptyBase := t.TempDir()
		if err := SyncPluginDataDir(emptyBase); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("SyncPluginDataDir on base without .by-id: got %v, want fs.ErrNotExist", err)
		}
	})

	t.Run("sync_dir_uses_validated_handle_across_rename", func(t *testing.T) {
		parent := t.TempDir()
		base := filepath.Join(parent, "plugins-data")
		if _, err := upgradePluginDir(context.Background(), base, "org.example.handle.sync", nil); err != nil {
			t.Fatalf("upgradePluginDir: %v", err)
		}
		origBaseInfo, err := os.Stat(base)
		if err != nil {
			t.Fatal(err)
		}
		origNSInfo, err := os.Stat(filepath.Join(base, ".by-id"))
		if err != nil {
			t.Fatal(err)
		}
		movedBase := filepath.Join(parent, "plugins-data.moved")
		var decoyBaseInfo os.FileInfo
		origSync := syncPluginDataRoot
		calls := 0
		pinned := false
		syncPluginDataRoot = func(r *os.Root) error {
			calls++
			d, err := r.Open(".")
			if err != nil {
				return err
			}
			fi, err := d.Stat()
			d.Close()
			if err != nil {
				return err
			}
			switch calls {
			case 1:
				if !os.SameFile(fi, origNSInfo) {
					t.Errorf("call 1 synced unexpected directory (not validated .by-id)")
				}
				if err := origSync(r); err != nil {
					return err
				}
				rerr := os.Rename(base, movedBase)
				if renameRefusedBySharingViolation(rerr) {
					pinned = true
					cur, err := os.Stat(base)
					if err != nil {
						return err
					}
					if !os.SameFile(cur, origBaseInfo) {
						t.Errorf("base is no longer the validated directory after a refused rename")
					}
					return nil
				}
				if rerr != nil {
					t.Errorf("rename base aside while its validated handles are open: %v", rerr)
					return rerr
				}
				if err := os.MkdirAll(filepath.Join(base, ".by-id"), 0o700); err != nil {
					return err
				}
				decoyBaseInfo, err = os.Stat(base)
				return err
			case 2:
				if !os.SameFile(fi, origBaseInfo) {
					t.Errorf("call 2 did not sync the validated base handle across rename")
				}
				if decoyBaseInfo != nil && os.SameFile(fi, decoyBaseInfo) {
					t.Errorf("call 2 synced the decoy directory at the renamed pathname instead of the validated handle")
				}
				return origSync(r)
			default:
				t.Errorf("unexpected extra sync call %d", calls)
				return origSync(r)
			}
		}
		t.Cleanup(func() { syncPluginDataRoot = origSync })

		if err := SyncPluginDataDir(base); err != nil {
			t.Fatalf("SyncPluginDataDir across rename: %v", err)
		}
		if calls != 2 {
			t.Fatalf("expected 2 validated-handle sync calls (.by-id + base), got %d", calls)
		}
		if pinned {

			if err := os.Rename(base, movedBase); err != nil {
				t.Fatalf("rename of base once the validated handles are released: %v", err)
			}
			if err := os.Rename(movedBase, base); err != nil {
				t.Fatalf("rename base back: %v", err)
			}
		}
	})

	t.Run("sync_dir_for_target_refuses_replacement_base_or_namespace", func(t *testing.T) {
		parent := t.TempDir()
		base := filepath.Join(parent, "plugins-data")
		if _, err := upgradePluginDir(context.Background(), base, "org.example.target.bound", nil); err != nil {
			t.Fatalf("upgradePluginDir: %v", err)
		}
		origTarget, err := PluginDataSyncTargetFor(base)
		if err != nil {
			t.Fatalf("PluginDataSyncTargetFor: %v", err)
		}
		movedBase := filepath.Join(parent, "plugins-data.orig")
		if err := os.Rename(base, movedBase); err != nil {
			t.Fatal(err)
		}

		if err := os.MkdirAll(filepath.Join(base, ".by-id"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := SyncPluginDataDirForTarget(base, origTarget); err == nil || !strings.Contains(err.Error(), "replaced") {
			t.Fatalf("SyncPluginDataDirForTarget on complete replacement base: got %v, want replaced refusal", err)
		}
		if err := os.RemoveAll(base); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(movedBase, base); err != nil {
			t.Fatal(err)
		}

		movedNS := filepath.Join(parent, "by-id.orig")
		if err := os.Rename(filepath.Join(base, ".by-id"), movedNS); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(base, ".by-id"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := SyncPluginDataDirForTarget(base, origTarget); err == nil || !strings.Contains(err.Error(), "replaced") {
			t.Fatalf("SyncPluginDataDirForTarget on replaced .by-id: got %v, want replaced refusal", err)
		}
		if err := os.RemoveAll(filepath.Join(base, ".by-id")); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(movedNS, filepath.Join(base, ".by-id")); err != nil {
			t.Fatal(err)
		}

		if err := SyncPluginDataDirForTarget(base, origTarget); err != nil {
			t.Fatalf("SyncPluginDataDirForTarget after restore: %v", err)
		}
	})
}
