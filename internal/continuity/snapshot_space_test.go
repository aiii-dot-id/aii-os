package continuity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

func testAlloc(logical, unit int64) int64 {
	if logical < 1 {
		logical = 1
	}
	return ((logical + unit - 1) / unit) * unit
}

func testDirAlloc(entries, unit int64) int64 {
	if entries < 0 {
		entries = 0
	}
	return testAlloc((entries+2)*256, unit)
}

func testAlign512(n int64) int64 {
	if n <= 0 {
		return 0
	}
	return ((n + 511) / 512) * 512
}

func testTarMember(name string, size int64) int64 {
	total := int64(512) + testAlign512(size)
	if len(name) > 100 || size >= 1<<33 {
		total += 512 + testAlign512(int64(len(name))+64)
	}
	return total
}

func testArchiveAlloc(names []string, sizes []int64, destUnit int64) int64 {
	tarTotal := int64(1024)
	for i := range names {
		tarTotal += testTarMember(names[i], sizes[i])
	}
	chunks := (tarTotal + (64 << 10) - 1) / (64 << 10)
	if chunks < 1 {
		chunks = 1
	}
	cipherLogical := int64(4096) + 16 + tarTotal + chunks*16
	return testAlloc(cipherLogical, destUnit)
}

func testShmBound(dbLogical int64) int64 {
	frames := (dbLogical + 4095) / 4096
	if frames < 1 {
		frames = 1
	}
	blocks := int64(1)
	if frames > 4062 {
		blocks += (frames - 4062 + 4095) / 4096
	}
	return blocks * (32 << 10)
}

func testProofScratch(dbLogical, rootUnit int64) int64 {
	walBase := 2 * dbLogical
	pages := (walBase + 4095) / 4096
	if pages < 1 {
		pages = 1
	}
	walLogical := walBase + 32 + pages*24
	return testDirAlloc(4, rootUnit) + testAlloc(dbLogical, rootUnit) + testAlloc(walLogical, rootUnit) + testAlloc(testShmBound(walBase), rootUnit)
}

func TestSnapshotSpaceTwoListManifestPeakOnSplitVolumes(t *testing.T) {

	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	backupsDir := filepath.Join(root, BackupsDirName)
	if err := os.MkdirAll(backupsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(root, "ledger.jsonl")
	dbPath := filepath.Join(root, "aii.db")
	if err := os.WriteFile(ledgerPath, make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, make([]byte, 16384), 0o600); err != nil {
		t.Fatal(err)
	}
	wkDir := filepath.Join(root, witness.WitnessKeysDirName)
	if err := os.MkdirAll(wkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const numKeys = 1000
	memberNames := []string{"ledger.jsonl", SnapshotDB}
	memberSizes := []int64{2048, 16384}
	for i := 0; i < numKeys; i++ {
		name := fmt.Sprintf("key-%04d.json", i)
		if err := os.WriteFile(filepath.Join(wkDir, name), make([]byte, 120), 0o600); err != nil {
			t.Fatal(err)
		}
		memberNames = append(memberNames, witness.WitnessKeysDirName+"/"+name)
		memberSizes = append(memberSizes, 120)
	}

	if vs, err := volumeSpaceAt(wkDir); err == nil {
		if fi, serr := os.Stat(wkDir); serr == nil {
			actualDirBytes := allocatedFSBytes(fi, vs.allocUnit)
			boundDirBytes := dirAllocBytes(numKeys, vs.allocUnit)
			t.Logf("MEASURED %d-entry dir actualAllocBytes=%d dirAllocBound=%d allocUnit=%d", numKeys, actualDirBytes, boundDirBytes, vs.allocUnit)
			if boundDirBytes < actualDirBytes {
				t.Fatalf("dirAllocBytes(%d, %d) = %d < actual allocated directory bytes %d", numKeys, vs.allocUnit, boundDirBytes, actualDirBytes)
			}
		}
	}

	const rootUnit int64 = 4096
	const destUnit int64 = 4096
	const reserve int64 = 1 << 20

	workSet := testDirAlloc(3+5, rootUnit) + testDirAlloc(numKeys, rootUnit)
	var unsignedSums int64
	for i, sz := range memberSizes {
		workSet += testAlloc(sz, rootUnit)
		unsignedSums += 64 + 2 + int64(len(memberNames[i])) + 1
	}
	unsignedSums += 64 + 2 + int64(len(snapshotReceiptName)) + 1
	signedSums := unsignedSums + 64 + 2 + int64(len(SnapshotSumsSig)) + 1

	receiptAlloc := testAlloc(4096, rootUnit)
	sigAlloc := testAlloc(8192, rootUnit)
	oneListMeta := receiptAlloc + sigAlloc + testAlloc(signedSums, rootUnit)
	twoListMeta := receiptAlloc + sigAlloc + testAlloc(unsignedSums, rootUnit) + testAlloc(signedSums, rootUnit)
	proofScratch := testProofScratch(16384, rootUnit)
	if !(proofScratch < oneListMeta && oneListMeta < twoListMeta) {
		t.Fatalf("fixture did not isolate two-list peak: proof=%d oneList=%d twoList=%d", proofScratch, oneListMeta, twoListMeta)
	}

	tarNames := append(append([]string{}, memberNames...), snapshotReceiptName, SnapshotSums, escrow.SumsSigName)
	tarSizes := append(append([]int64{}, memberSizes...), 4096, signedSums, 8192)
	wantDestPeak := testArchiveAlloc(tarNames, tarSizes, destUnit)

	oneListNeedRoot := workSet + oneListMeta + reserve
	twoListNeedRoot := workSet + twoListMeta + reserve
	wantNeedDest := wantDestPeak + reserve

	res := reserve
	var rootFree, destFree int64
	rt := New(Wires{
		Active: func(id Identity) Identity { return id },
	})
	rt.SnapshotSpaceReserve = &res
	rt.VolumeSpace = func(path string) (int64, int64, string, error) {
		if path == backupsDir {
			return destFree, destUnit, "vol-dest", nil
		}
		return rootFree, rootUnit, "vol-root", nil
	}
	cfg := Settings{
		PrivateDataDir: root,
		Identity:       Identity{LedgerPath: ledgerPath, DBPath: dbPath},
	}

	rootFree = oneListNeedRoot + 4096
	if rootFree >= twoListNeedRoot {
		t.Fatalf("bad midpoint: rootFree=%d twoListNeedRoot=%d", rootFree, twoListNeedRoot)
	}
	destFree = wantNeedDest + (100 << 20)
	err := rt.ensureCaptureSnapshotSpace(cfg, root, backupsDir)
	if !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("between one-list and two-list: got err=%v, want ErrInsufficientSnapshotSpace", err)
	}
	var ise *InsufficientSnapshotSpaceError
	if !errors.As(err, &ise) || ise.Volume != root || ise.RequiredBytes != twoListNeedRoot {
		t.Fatalf("InsufficientSnapshotSpaceError = %+v, want Volume=%q Required=%d", ise, root, twoListNeedRoot)
	}

	rootFree = twoListNeedRoot
	if err := rt.ensureCaptureSnapshotSpace(cfg, root, backupsDir); err != nil {
		t.Fatalf("at exact two-list root bound: unexpected err=%v", err)
	}

	rootFree = twoListNeedRoot + (100 << 20)
	destFree = wantNeedDest - 1
	err = rt.ensureCaptureSnapshotSpace(cfg, root, backupsDir)
	if !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("1 byte below dest bound: got err=%v, want ErrInsufficientSnapshotSpace", err)
	}
	if !errors.As(err, &ise) || ise.Volume != backupsDir || ise.RequiredBytes != wantNeedDest {
		t.Fatalf("dest InsufficientSnapshotSpaceError = %+v, want Volume=%q Required=%d", ise, backupsDir, wantNeedDest)
	}

	destFree = wantNeedDest
	if err := rt.ensureCaptureSnapshotSpace(cfg, root, backupsDir); err != nil {
		t.Fatalf("at exact dest bound: unexpected err=%v", err)
	}
}

func TestSnapshotSpaceDBHeavyProofPeakOnSplitVolumes(t *testing.T) {

	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	backupsDir := filepath.Join(root, BackupsDirName)
	if err := os.MkdirAll(backupsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ledgerPath := filepath.Join(root, "ledger.jsonl")
	dbPath := filepath.Join(root, "aii.db")
	const ledgerLen int64 = 4096
	const dbLen int64 = 4 << 20
	const walLen int64 = 1 << 20
	if err := os.WriteFile(ledgerPath, make([]byte, ledgerLen), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, make([]byte, dbLen), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+"-wal", make([]byte, walLen), 0o600); err != nil {
		t.Fatal(err)
	}

	const unit int64 = 4096
	const reserve int64 = 2 << 20
	dbCopy := dbLen + walLen
	workSet := testDirAlloc(2+5, unit) + testAlloc(ledgerLen, unit) + testAlloc(dbCopy, unit)
	wantNeedRoot := workSet + testProofScratch(dbCopy, unit) + reserve

	res := reserve
	var rootFree int64
	rt := New(Wires{Active: func(id Identity) Identity { return id }})
	rt.SnapshotSpaceReserve = &res
	rt.VolumeSpace = func(path string) (int64, int64, string, error) {
		if path == backupsDir {
			return 1 << 30, unit, "vol-dest", nil
		}
		return rootFree, unit, "vol-root", nil
	}
	cfg := Settings{
		PrivateDataDir: root,
		Identity:       Identity{LedgerPath: ledgerPath, DBPath: dbPath},
	}

	rootFree = wantNeedRoot - 1
	if err := rt.ensureCaptureSnapshotSpace(cfg, root, backupsDir); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("1 byte below DB-heavy proof peak: got %v, want ErrInsufficientSnapshotSpace", err)
	}
	rootFree = wantNeedRoot
	if err := rt.ensureCaptureSnapshotSpace(cfg, root, backupsDir); err != nil {
		t.Fatalf("at exact DB-heavy proof peak: unexpected err=%v", err)
	}
}

func independentSharedBoundFromSizes(ledgerSize, dbLogical, unit, reserve int64) int64 {
	names := []string{"ledger.jsonl", SnapshotDB}
	sizes := []int64{ledgerSize, dbLogical}
	workSet := testDirAlloc(2+5, unit) + testAlloc(ledgerSize, unit) + testAlloc(dbLogical, unit)
	var unsignedSums int64
	for _, n := range names {
		unsignedSums += 64 + 2 + int64(len(n)) + 1
	}
	unsignedSums += 64 + 2 + int64(len(snapshotReceiptName)) + 1
	signedSums := unsignedSums + 64 + 2 + int64(len(SnapshotSumsSig)) + 1
	receiptAlloc := testAlloc(4096, unit)
	sigAlloc := testAlloc(8192, unit)
	signMeta := receiptAlloc + sigAlloc + testAlloc(unsignedSums, unit) + testAlloc(signedSums, unit)
	finalMeta := receiptAlloc + sigAlloc + testAlloc(signedSums, unit)
	proofPeak := workSet + testProofScratch(dbLogical, unit)
	signPeak := workSet + signMeta
	tarNames := append(append([]string{}, names...), snapshotReceiptName, SnapshotSums, escrow.SumsSigName)
	tarSizes := append(append([]int64{}, sizes...), 4096, signedSums, 8192)
	encryptPeak := workSet + finalMeta + testArchiveAlloc(tarNames, tarSizes, unit)
	return max(proofPeak, max(signPeak, encryptPeak)) + reserve
}

func independentSharedBound(t *testing.T, st *store.Store, ledgerPath, dbPath string, unit, reserve int64) int64 {
	t.Helper()
	lInfo, err := os.Stat(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	dInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	baseDB := dInfo.Size()
	if st != nil {
		logical, err := st.UncompressedSizeBytes()
		if err != nil {
			t.Fatal(err)
		}
		if logical > baseDB {
			baseDB = logical
		}
	}
	dbLogical := baseDB
	for _, suf := range []string{"-wal", "-journal"} {
		if fi, err := os.Stat(dbPath + suf); err == nil {
			dbLogical += fi.Size()
		}
	}
	return independentSharedBoundFromSizes(lInfo.Size(), dbLogical, unit, reserve)
}

func TestSnapshotSpaceEndToEndCaptureBoundariesAndDebrisReclaim(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "space_test_evt_1")
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)
	root := cfg.PrivateDataDir

	first, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("baseline snapshot failed: %v", err)
	}
	protectedReplaced := filepath.Join(dir, ".snapshot-replaced-77777.tmp")
	if err := os.WriteFile(protectedReplaced, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}

	origCapture := a.continuity.w.Capture
	var captureCalls atomic.Int32
	a.continuity.w.Capture = func(ctx context.Context, dst string) (ledger.Capture, *store.Pin, error) {
		captureCalls.Add(1)
		return origCapture(ctx, dst)
	}

	active := a.continuity.w.Active(cfg.Identity)
	reserve := int64(1 << 20)
	needShared := independentSharedBound(t, a.store, active.LedgerPath, active.DBPath, 4096, reserve)
	a.continuity.SnapshotSpaceReserve = &reserve

	a.continuity.VolumeSpace = func(path string) (int64, int64, string, error) {
		return 0, 0, "", errors.New("injected statfs EIO")
	}
	if _, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false); err == nil {
		t.Fatal("statfs error must fail closed")
	}
	if captureCalls.Load() != 0 {
		t.Fatalf("Capture was called %d times on statfs failure, want 0", captureCalls.Load())
	}

	a.continuity.VolumeSpace = func(path string) (int64, int64, string, error) {
		return needShared - 1, 4096, "vol-shared", nil
	}
	if _, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("1 byte below shared bound: got %v, want ErrInsufficientSnapshotSpace", err)
	}
	if captureCalls.Load() != 0 {
		t.Fatalf("Capture was called %d times on insufficient space, want 0", captureCalls.Load())
	}
	if matches, _ := filepath.Glob(filepath.Join(root, privateWorkPrefix+"*")); len(matches) != 0 {
		t.Fatalf("refused snapshot created private workspace dirs: %v", matches)
	}

	privateDebris := filepath.Join(root, ".aii-snapshot-clear-12345.tmp")
	if err := os.MkdirAll(privateDebris, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(privateDebris, "stale"), make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}
	destWorkDebris := filepath.Join(dir, ".snapshot-99999.tmp")
	if err := os.MkdirAll(destWorkDebris, 0o700); err != nil {
		t.Fatal(err)
	}
	destCipherDebris := filepath.Join(dir, ".snapshot-99999"+escrow.SnapshotSuffix+".tmp")
	if err := os.WriteFile(destCipherDebris, make([]byte, 4096), 0o600); err != nil {
		t.Fatal(err)
	}

	a.continuity.VolumeSpace = func(path string) (int64, int64, string, error) {
		debrisPresent := false
		for _, p := range []string{privateDebris, destWorkDebris, destCipherDebris} {
			if _, serr := os.Stat(p); serr == nil {
				debrisPresent = true
				break
			}
		}
		if debrisPresent {
			return needShared - 8192, 4096, "vol-shared", nil
		}
		return needShared, 4096, "vol-shared", nil
	}

	nextSecond()
	second, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("snapshot after proven-debris reclaim failed: %v", err)
	}
	if captureCalls.Load() != 1 {
		t.Fatalf("expected Capture once after reclaim, got %d", captureCalls.Load())
	}
	if second.Name == "" || second.Name == first.Name {
		t.Fatalf("expected new published snapshot, got %+v (first=%+v)", second, first)
	}
	for _, p := range []string{privateDebris, destWorkDebris, destCipherDebris} {
		if _, serr := os.Stat(p); !errors.Is(serr, os.ErrNotExist) {
			t.Errorf("proven debris %s was not reclaimed (stat err=%v)", p, serr)
		}
	}
	if _, serr := os.Stat(protectedReplaced); serr != nil {
		t.Fatalf("protected %s was removed: %v", protectedReplaced, serr)
	}
	if _, serr := os.Stat(filepath.Join(dir, first.Name)); serr != nil {
		t.Fatalf("prior verified snapshot %s was removed: %v", first.Name, serr)
	}
}

func TestSnapshotSpaceCompressedLiveDatabaseUsesExpandedSize(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "compressed_evt_1")

	payload := strings.Repeat("compressible-snapshot-preflight-payload-", 1000)
	for i := 0; i < 90; i++ {
		if _, err := a.store.RecordInbound(fmt.Sprintf("in_comp_%03d", i), "test", "alice", payload); err != nil {
			t.Fatalf("RecordInbound %d: %v", i, err)
		}
	}

	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)
	active := a.continuity.w.Active(cfg.Identity)
	dbPath := active.DBPath

	if err := a.store.Close(); err != nil {
		t.Fatalf("close plain store: %v", err)
	}
	compPath := filepath.Join(t.TempDir(), "compressed.db")
	if _, err := store.ConvertDatabase(t.Context(), dbPath, compPath, true); err != nil {
		t.Fatalf("ConvertDatabase compressed: %v", err)
	}
	for _, p := range []string{dbPath, dbPath + "-wal", dbPath + "-shm", dbPath + "-journal"} {
		_ = os.Remove(p)
	}
	compBytes, err := os.ReadFile(compPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, compBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.New(dbPath)
	if err != nil {
		t.Fatalf("reopen compressed store: %v", err)
	}
	a.store = reopened
	a.door.st = reopened

	physInfo, err := os.Stat(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	logicalBytes, err := reopened.UncompressedSizeBytes()
	if err != nil {
		t.Fatalf("UncompressedSizeBytes: %v", err)
	}
	t.Logf("MEASURED compressed live DB physicalBytes=%d logicalUncompressedBytes=%d", physInfo.Size(), logicalBytes)
	if logicalBytes < physInfo.Size()*3 {
		t.Fatalf("fixture DB did not compress strongly enough: physical=%d logical=%d", physInfo.Size(), logicalBytes)
	}

	lInfo, err := os.Stat(active.LedgerPath)
	if err != nil {
		t.Fatal(err)
	}
	var walExtra int64
	for _, suf := range []string{"-wal", "-journal"} {
		if fi, serr := os.Stat(dbPath + suf); serr == nil {
			walExtra += fi.Size()
		}
	}
	const unit int64 = 4096
	reserve := int64(1 << 20)
	physBound := independentSharedBoundFromSizes(lInfo.Size(), physInfo.Size()+walExtra, unit, reserve)
	expandedBound := independentSharedBoundFromSizes(lInfo.Size(), logicalBytes+walExtra, unit, reserve)
	if !(physBound < expandedBound) {
		t.Fatalf("expected expandedBound > physBound: phys=%d expanded=%d", physBound, expandedBound)
	}

	origCapture := a.continuity.w.Capture
	var captureCalls atomic.Int32
	a.continuity.w.Capture = func(ctx context.Context, dst string) (ledger.Capture, *store.Pin, error) {
		captureCalls.Add(1)
		return origCapture(ctx, dst)
	}
	a.continuity.SnapshotSpaceReserve = &reserve

	midpoint := physBound + (expandedBound-physBound)/2
	a.continuity.VolumeSpace = func(path string) (int64, int64, string, error) {
		return midpoint, unit, "vol-shared", nil
	}
	if _, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("compressed DB between physical (%d) and expanded (%d) at %d: got err=%v, want ErrInsufficientSnapshotSpace",
			physBound, expandedBound, midpoint, err)
	}
	if captureCalls.Load() != 0 {
		t.Fatalf("Capture was called %d times when compressed DB lacked expanded space, want 0", captureCalls.Load())
	}

	a.continuity.VolumeSpace = func(path string) (int64, int64, string, error) {
		return expandedBound, unit, "vol-shared", nil
	}
	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("compressed DB at expanded bound (%d) failed: %v", expandedBound, err)
	}
	if captureCalls.Load() != 1 || made.Name == "" {
		t.Fatalf("expected 1 capture and published snapshot, got calls=%d made=%+v", captureCalls.Load(), made)
	}
}

func testEncryptedMembersAlloc(members []escrow.SnapshotMemberInfo, unit int64) (unpacked, dbSize, sumsSize int64) {
	seenDirs := map[string]bool{".": true}
	dirCounts := map[string]int{".": 0}
	for _, m := range members {
		clean := path.Clean(m.Name)
		parent := path.Dir(clean)
		dirCounts[parent]++
		for cur := parent; cur != "." && !seenDirs[cur]; cur = path.Dir(cur) {
			seenDirs[cur] = true
			dirCounts[path.Dir(cur)]++
		}
		unpacked += testAlloc(m.Size, unit)
		if clean == SnapshotDB {
			dbSize = m.Size
		}
		if clean == SnapshotSums {
			sumsSize = m.Size
		}
	}
	unpacked += testDirAlloc(2, unit)
	for _, n := range dirCounts {
		unpacked += testDirAlloc(int64(n), unit)
	}
	return unpacked, dbSize, sumsSize
}

func TestSnapshotSpaceSplitVolumeProveKeptAndAdopt(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "split_prove_evt_1")
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)

	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("seed encrypted snapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	snapKey, err := os.ReadFile(a.continuity.snapshotKeyPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	kSummary, err := escrow.InspectSnapshot(filepath.Join(dir, k.Name), snapKey)
	if err != nil {
		t.Fatalf("InspectSnapshot(k): %v", err)
	}

	const unit int64 = 4096
	reserve := int64(1 << 20)
	a.continuity.SnapshotSpaceReserve = &reserve

	var rootFree, destFree int64
	a.continuity.VolumeSpace = func(path string) (int64, int64, string, error) {
		if path == dir {
			return destFree, unit, "vol-dest", nil
		}
		return rootFree, unit, "vol-root", nil
	}

	rootFree = 64 << 20
	destFree = 0
	if _, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("capture with full backup dir: got err=%v, want ErrInsufficientSnapshotSpace", err)
	}
	if err := a.continuity.proveKept(t.Context(), cfg, dir, k); err != nil {
		t.Fatalf("proveKept on split volume with full backup dir failed: %v", err)
	}

	kUnpacked, kDBSize, _ := testEncryptedMembersAlloc(kSummary.Members, unit)
	wantProveRoot := kUnpacked + testProofScratch(kDBSize, unit) + reserve
	rootFree = wantProveRoot - 1
	if err := a.continuity.proveKept(t.Context(), cfg, dir, k); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("proveKept 1 byte below per-member retained-archive root bound: got %v, want ErrInsufficientSnapshotSpace", err)
	}
	rootFree = wantProveRoot
	if err := a.continuity.proveKept(t.Context(), cfg, dir, k); err != nil {
		t.Fatalf("proveKept at exact per-member retained-archive root bound failed: %v", err)
	}

	asBeforeSigning(t, a, dir, k)
	uInfo, err := os.Stat(filepath.Join(dir, k.Name))
	if err != nil {
		t.Fatal(err)
	}
	uSummary, err := escrow.InspectSnapshot(filepath.Join(dir, k.Name), snapKey)
	if err != nil {
		t.Fatalf("InspectSnapshot(unsigned): %v", err)
	}
	uUnpacked, uDBSize, uSumsSize := testEncryptedMembersAlloc(uSummary.Members, unit)
	uSignedSums := uSumsSize + 64 + 2 + int64(len(SnapshotSumsSig)) + 1
	wantAdoptDest := testDirAlloc(2, unit) + testAlloc(uInfo.Size()+8192+4*512+16, unit) + reserve
	wantAdoptRoot := uUnpacked + max(testProofScratch(uDBSize, unit), testAlloc(8192, unit)+testAlloc(uSignedSums, unit)) + reserve

	rootFree = wantAdoptRoot + (10 << 20)
	destFree = wantAdoptDest - 1
	heads := map[uint64]string{k.Record: a.ledger.LastHash()}
	if err := a.continuity.signOne(t.Context(), cfg, dir, k, a.door.kp, heads); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("signOne 1 byte below retained-archive dest bound: got %v, want ErrInsufficientSnapshotSpace", err)
	}

	rootFree = wantAdoptRoot
	destFree = wantAdoptDest
	if err := a.continuity.signOne(t.Context(), cfg, dir, k, a.door.kp, heads); err != nil {
		t.Fatalf("signOne at exact per-member retained-archive root+dest bounds failed: %v", err)
	}
}

func TestSnapshotSpaceMemberRichEncryptedArchiveAndLocalWriteFault(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "member_rich_evt_1")
	cfg := a.configSnapshot()
	root := filepath.Dir(a.continuity.w.Active(cfg.Identity).LedgerPath)
	dir := a.backupsDir(cfg)

	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("seed encrypted snapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	archivePath := filepath.Join(dir, k.Name)
	snapKey, err := os.ReadFile(a.continuity.snapshotKeyPath(cfg))
	if err != nil {
		t.Fatal(err)
	}

	repackDir := filepath.Join(t.TempDir(), "repack")
	baseNames, err := escrow.OpenSnapshot(archivePath, snapKey, repackDir)
	if err != nil {
		t.Fatalf("OpenSnapshot for repack: %v", err)
	}
	var wantReceipt snapshotReceipt
	rawRec, err := os.ReadFile(filepath.Join(repackDir, snapshotReceiptName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawRec, &wantReceipt); err != nil {
		t.Fatal(err)
	}

	_ = os.Remove(filepath.Join(repackDir, SnapshotSums))
	_ = os.Remove(filepath.Join(repackDir, SnapshotSumsSig))
	var members []string
	for _, n := range baseNames {
		if n != SnapshotSums && n != SnapshotSumsSig {
			members = append(members, n)
		}
	}
	const numMembers = 2048
	abandonedDir := filepath.Join(repackDir, "witness-abandoned")
	if err := os.MkdirAll(abandonedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	payload2K := []byte(`{"pad":"` + strings.Repeat("k", 2048-10) + `"}`)
	for i := 0; i < numMembers; i++ {
		rel := fmt.Sprintf("witness-abandoned/%064x.json", i)
		if err := os.WriteFile(filepath.Join(repackDir, filepath.FromSlash(rel)), payload2K, 0o600); err != nil {
			t.Fatal(err)
		}
		members = append(members, rel)
	}
	var sumsBuf strings.Builder
	for _, n := range members {
		h, err := fileSHA256(filepath.Join(repackDir, filepath.FromSlash(n)))
		if err != nil {
			t.Fatal(err)
		}
		sumsBuf.WriteString(h + "  " + n + "\n")
	}
	if err := os.WriteFile(filepath.Join(repackDir, SnapshotSums), []byte(sumsBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := signSums(repackDir, a.door.kp, wantReceipt); err != nil {
		t.Fatalf("signSums(repack): %v", err)
	}
	members = append(members, SnapshotSums, SnapshotSumsSig)
	recipient, err := escrow.SnapshotRecipient(snapKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(archivePath); err != nil {
		t.Fatal(err)
	}
	if err := escrow.EncryptSnapshot(repackDir, members, recipient, archivePath); err != nil {
		t.Fatalf("EncryptSnapshot(member-rich): %v", err)
	}

	kInfo, err := os.Stat(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if kInfo.Size() >= 8<<20 {
		t.Fatalf("expected member-rich ciphertext < 8 MiB to match cluster-amplification geometry, got %d bytes", kInfo.Size())
	}
	summary, err := escrow.InspectSnapshot(archivePath, snapKey)
	if err != nil {
		t.Fatalf("InspectSnapshot: %v", err)
	}

	const cluster64K int64 = 64 << 10
	unpacked, dbSize, _ := testEncryptedMembersAlloc(summary.Members, cluster64K)
	wantProveRoot := unpacked + testProofScratch(dbSize, cluster64K) + defaultSnapshotSpaceReserve
	t.Logf("MEASURED member-rich archive members=%d cipherBytes=%d cluster64KUnpacked=%d dbMemberBytes=%d wantProveRoot=%d",
		len(summary.Members), kInfo.Size(), unpacked, dbSize, wantProveRoot)
	if wantProveRoot <= 192<<20 {
		t.Fatalf("expected 2,048 2 KiB members on 64 KiB clusters + 64 MiB reserve to exceed 192 MiB, got %d", wantProveRoot)
	}

	var rootFree int64
	a.continuity.VolumeSpace = func(p string) (int64, int64, string, error) {
		return rootFree, cluster64K, "vol-64k", nil
	}

	rootFree = 100 << 20
	if err := a.continuity.proveKept(t.Context(), cfg, dir, k); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("proveKept at 100 MiB on 64 KiB cluster member-rich archive: got %v, want ErrInsufficientSnapshotSpace", err)
	}

	rootFree = wantProveRoot - 1
	if err := a.continuity.proveKept(t.Context(), cfg, dir, k); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("proveKept at wantProveRoot-1: got %v, want ErrInsufficientSnapshotSpace", err)
	}

	rootFree = wantProveRoot
	if err := a.continuity.proveKept(t.Context(), cfg, dir, k); err != nil {
		t.Fatalf("proveKept at exact per-member bound %d failed: %v", wantProveRoot, err)
	}

	beforeHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	a.continuity.OpenSnapshot = func(src string, key []byte, outDir string) ([]string, error) {
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(outDir, "partial.tmp"), []byte("partial"), 0o600); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("open snapshot: %w", &escrow.LocalWriteError{
			Path: filepath.Join(outDir, SnapshotDB),
			Err:  errors.New("no space left on device"),
		})
	}
	defer func() { a.continuity.OpenSnapshot = nil }()

	_, err = a.continuity.verifyKept(t.Context(), k.Name, false, time.Now())
	if err == nil {
		t.Fatal("verifyKept unexpectedly succeeded on injected local write error")
	}
	if !operatorWasTold(t, a, "snapshot-proof-fault") {
		t.Fatalf("expected snapshot-proof-fault alert on local extraction write failure, err=%v", err)
	}
	if operatorWasTold(t, a, "snapshot-rot") {
		t.Fatalf("local extraction write failure falsely raised snapshot-rot alert, err=%v", err)
	}
	afterHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if afterHash != beforeHash {
		t.Fatalf("kept archive changed on local write failure: before=%s after=%s", beforeHash, afterHash)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), privateWorkPrefix) {
			t.Fatalf("interrupted proof workspace was not cleaned after local write failure: %s", e.Name())
		}
	}
}

func TestSnapshotSpaceAlreadySignedAdoptionWithFullBackupVolume(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "adopt_signed_evt_1")
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)

	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("seed signed encrypted snapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	archivePath := filepath.Join(dir, k.Name)
	signedHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}

	if err := a.store.SetContinuityStatus(store.ContinuityStatus{
		At:       time.Now().UTC().Format(time.RFC3339),
		Snapshot: k.Name,
		Record:   k.Record,
		Signed:   false,
	}); err != nil {
		t.Fatal(err)
	}

	const unit int64 = 4096
	reserve := int64(1 << 20)
	a.continuity.SnapshotSpaceReserve = &reserve
	a.continuity.VolumeSpace = func(p string) (int64, int64, string, error) {
		if p == dir {
			return 0, unit, "vol-dest-full", nil
		}
		return 64 << 20, unit, "vol-root-ample", nil
	}

	signed, notSigned := a.continuity.signKeptAtStart(t.Context(), cfg)
	if len(signed) != 0 || len(notSigned) != 0 {
		t.Fatalf("already-signed kept archive with destFree=0: signed=%v notSigned=%v, want both empty", signed, notSigned)
	}
	st, ok, err := a.store.ContinuityStatus()
	if err != nil || !ok || !st.Signed {
		t.Fatalf("ContinuityStatus after already-signed start: st=%+v ok=%v err=%v, want Signed=true", st, ok, err)
	}
	keptAfter, _ := keptSnapshots(dir)
	if len(keptAfter) != 1 || keptAfter[0].Name != k.Name {
		t.Fatalf("expected no new capture on already-signed reconciliation, kept=%+v", keptAfter)
	}
	afterSignedHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if afterSignedHash != signedHash {
		t.Fatalf("already-signed archive bytes changed: before=%s after=%s", signedHash, afterSignedHash)
	}

	asBeforeSigning(t, a, dir, k)
	unsignedHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	heads := map[uint64]string{k.Record: a.ledger.LastHash()}
	if err := a.continuity.signOne(t.Context(), cfg, dir, k, a.door.kp, heads); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf("unsigned archive adoption with destFree=0: got err=%v, want ErrInsufficientSnapshotSpace", err)
	}
	afterUnsignedHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if afterUnsignedHash != unsignedHash {
		t.Fatalf("unsigned archive bytes changed on refused adoption: before=%s after=%s", unsignedHash, afterUnsignedHash)
	}

	aPlain, _, keyPathPlain := maintAppWithRecovery(t)
	appendFixtureEvent(t, aPlain, keyPathPlain, "adopt_signed_plain_evt_1")
	cfgPlain := aPlain.configSnapshot()
	dirPlain := aPlain.backupsDir(cfgPlain)
	madePlainEnc, err := aPlain.continuity.takeSnapshot(t.Context(), cfgPlain, dirPlain, false)
	if err != nil {
		t.Fatalf("seed signed snapshot for plaintext unpack: %v", err)
	}
	kPlainEnc := keptAt(t, dirPlain, madePlainEnc.Record, true)
	plainKey, err := os.ReadFile(aPlain.continuity.snapshotKeyPath(cfgPlain))
	if err != nil {
		t.Fatal(err)
	}
	plainName := strings.TrimSuffix(kPlainEnc.Name, escrow.SnapshotSuffix)
	if _, err := escrow.OpenSnapshot(filepath.Join(dirPlain, kPlainEnc.Name), plainKey, filepath.Join(dirPlain, plainName)); err != nil {
		t.Fatalf("unpack plaintext kept snapshot: %v", err)
	}
	if err := os.Remove(filepath.Join(dirPlain, kPlainEnc.Name)); err != nil {
		t.Fatal(err)
	}
	kPlain := keptAt(t, dirPlain, madePlainEnc.Record, false)
	if err := aPlain.store.SetContinuityStatus(store.ContinuityStatus{
		At:       time.Now().UTC().Format(time.RFC3339),
		Snapshot: kPlain.Name,
		Record:   kPlain.Record,
		Signed:   false,
	}); err != nil {
		t.Fatal(err)
	}
	aPlain.continuity.VolumeSpace = func(p string) (int64, int64, string, error) {
		return 0, unit, "vol-full", nil
	}
	signedP, notSignedP := aPlain.continuity.signKeptAtStart(t.Context(), cfgPlain)
	if len(signedP) != 0 || len(notSignedP) != 0 {
		t.Fatalf("already-signed plaintext snapshot with zero free space: signed=%v notSigned=%v, want empty", signedP, notSignedP)
	}
	stP, okP, err := aPlain.store.ContinuityStatus()
	if err != nil || !okP || !stP.Signed {
		t.Fatalf("plaintext ContinuityStatus after already-signed start: st=%+v ok=%v err=%v, want Signed=true", stP, okP, err)
	}
	keptPlainAfter, _ := keptSnapshots(dirPlain)
	if len(keptPlainAfter) != 1 || keptPlainAfter[0].Name != kPlain.Name {
		t.Fatalf("expected no new capture on plaintext already-signed reconciliation, kept=%+v", keptPlainAfter)
	}
}

func TestSnapshotSpaceInvalidLayoutRefusedBeforeInspectionAndSigning(t *testing.T) {

	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "invalid_layout_evt_1")
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)
	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("seed encrypted snapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	if err := a.store.SetContinuityStatus(store.ContinuityStatus{
		At: time.Now().UTC().Format(time.RFC3339), Snapshot: k.Name, Record: k.Record, Signed: false,
	}); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(a.continuity.snapshotKeyPath(cfg)); err != nil {
		t.Fatal(err)
	}

	splitDir := t.TempDir()
	splitLedger := filepath.Join(splitDir, "ledger.jsonl")
	rawLedger, err := os.ReadFile(cfg.Identity.LedgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(splitLedger, rawLedger, 0o600); err != nil {
		t.Fatal(err)
	}
	origActive := a.continuity.w.Active
	a.continuity.w.Active = func(id Identity) Identity {
		got := origActive(id)
		got.LedgerPath = splitLedger
		return got
	}
	var ledgerStreamCalls int
	a.continuity.recordHashes = func(ledgerPath string, seqs []uint64) (map[uint64]string, error) {
		ledgerStreamCalls++
		return recordHashesAt(ledgerPath, seqs)
	}
	var captureCalls int
	origCapture := a.continuity.w.Capture
	a.continuity.w.Capture = func(ctx context.Context, dst string) (ledger.Capture, *store.Pin, error) {
		captureCalls++
		return origCapture(ctx, dst)
	}
	badCfg := cfg
	badCfg.Identity.LedgerPath = splitLedger
	a.cfg = badCfg

	if _, err := a.continuity.takeSnapshot(t.Context(), badCfg, dir, false); err == nil || strings.Contains(err.Error(), "snapshot key") || strings.Contains(err.Error(), "no new snapshot") {
		t.Fatalf("takeSnapshot on invalid layout must fail at snapshotLayout before snapshotEncryption, got %v", err)
	}

	err = a.continuity.proveKept(t.Context(), badCfg, dir, k)
	var hf *HostFault
	if !errors.As(err, &hf) || hf.What != "working set" {
		t.Fatalf("proveKept on invalid layout: got err=%v (HostFault=%+v), want HostFault{What: working set} before key read", err, hf)
	}
	signed, notSigned := a.continuity.signKeptAtStart(t.Context(), badCfg)
	if ledgerStreamCalls != 0 {
		t.Fatalf("signKeptAtStart on invalid layout called recordHashesAt %d times, want 0 (layout check must precede ledger stream)", ledgerStreamCalls)
	}
	if captureCalls != 0 {
		t.Fatalf("signKeptAtStart on invalid layout attempted %d fallback captures, want 0", captureCalls)
	}
	if len(signed) != 0 || notSigned[k.Name] == "" || !strings.Contains(notSigned[k.Name], "working set") {
		t.Fatalf("signKeptAtStart on invalid layout: signed=%v notSigned=%v, want working-set layout refusal", signed, notSigned)
	}

	st, ok, err := a.store.ContinuityStatus()
	if err != nil || !ok || st.Signed || st.Snapshot != k.Name || st.Record != k.Record || st.Outcome == store.ContinuityFailed {
		t.Fatalf("ContinuityStatus MUST preserve prior statement untouched on invalid layout: st=%+v ok=%v err=%v want Snapshot=%q Record=%d Signed=false", st, ok, err, k.Name, k.Record)
	}

	a.continuity.recordHashes = nil
	if err := os.Remove(splitLedger); err != nil {
		t.Fatal(err)
	}
	signed2, notSigned2 := a.continuity.signKeptAtStart(t.Context(), badCfg)
	if captureCalls != 0 {
		t.Fatalf("signKeptAtStart on invalid layout (missing ledger) attempted %d fallback captures, want 0", captureCalls)
	}
	if len(signed2) != 0 || notSigned2[k.Name] == "" || !strings.Contains(notSigned2[k.Name], "working set") {
		t.Fatalf("signKeptAtStart on invalid layout with missing ledger: signed=%v notSigned=%v, want working-set layout refusal", signed2, notSigned2)
	}
	st2, ok2, err := a.store.ContinuityStatus()
	if err != nil || !ok2 || st2.Signed || st2.Snapshot != k.Name || st2.Record != k.Record || st2.Outcome == store.ContinuityFailed {
		t.Fatalf("ContinuityStatus MUST preserve prior statement untouched on invalid layout (missing ledger): st=%+v ok=%v err=%v", st2, ok2, err)
	}

	origDoorKey := a.continuity.w.DoorKey
	a.continuity.w.DoorKey = func() *crypto.KeyPair { return nil }
	signedNoKey, notSignedNoKey := a.continuity.signKeptAtStart(t.Context(), badCfg)
	a.continuity.w.DoorKey = origDoorKey
	if captureCalls != 0 || len(signedNoKey) != 0 || !strings.Contains(notSignedNoKey[k.Name], "working set") {
		t.Fatalf("signKeptAtStart invalid layout + nil DoorKey: captures=%d signed=%v notSigned=%v", captureCalls, signedNoKey, notSignedNoKey)
	}
	stNoKey, okNoKey, err := a.store.ContinuityStatus()
	if err != nil || !okNoKey || stNoKey.Signed || stNoKey.Snapshot != k.Name || stNoKey.Record != k.Record || stNoKey.Outcome == store.ContinuityFailed {
		t.Fatalf("ContinuityStatus MUST preserve prior statement on invalid layout + nil DoorKey: st=%+v ok=%v err=%v", stNoKey, okNoKey, err)
	}
	if err := os.Remove(filepath.Join(dir, k.Name)); err != nil {
		t.Fatal(err)
	}
	signedEmpty, notSignedEmpty := a.continuity.signKeptAtStart(t.Context(), badCfg)
	if captureCalls != 0 || len(signedEmpty) != 0 || len(notSignedEmpty) != 0 {
		t.Fatalf("signKeptAtStart invalid layout + empty kept listing: captures=%d signed=%v notSigned=%v", captureCalls, signedEmpty, notSignedEmpty)
	}
	stEmpty, okEmpty, err := a.store.ContinuityStatus()
	if err != nil || !okEmpty || stEmpty.Signed || stEmpty.Snapshot != k.Name || stEmpty.Record != k.Record || stEmpty.Outcome == store.ContinuityFailed {
		t.Fatalf("ContinuityStatus MUST preserve prior statement on invalid layout + empty kept listing: st=%+v ok=%v err=%v", stEmpty, okEmpty, err)
	}

	aPlain, _, keyPathPlain := maintAppWithRecovery(t)
	appendFixtureEvent(t, aPlain, keyPathPlain, "invalid_plain_evt_1")
	cfgPlain := aPlain.configSnapshot()
	dirPlain := aPlain.backupsDir(cfgPlain)
	madePlain, err := aPlain.continuity.takeSnapshot(t.Context(), cfgPlain, dirPlain, false)
	if err != nil {
		t.Fatalf("seed signed snapshot for plaintext symlink test: %v", err)
	}
	kEnc := keptAt(t, dirPlain, madePlain.Record, true)
	plainKey, err := os.ReadFile(aPlain.continuity.snapshotKeyPath(cfgPlain))
	if err != nil {
		t.Fatal(err)
	}
	plainName := strings.TrimSuffix(kEnc.Name, escrow.SnapshotSuffix)
	plainDir := filepath.Join(dirPlain, plainName)
	if _, err := escrow.OpenSnapshot(filepath.Join(dirPlain, kEnc.Name), plainKey, plainDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dirPlain, kEnc.Name)); err != nil {
		t.Fatal(err)
	}

	outsideFile := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(plainDir, "stray-link")); err != nil {
		t.Fatal(err)
	}
	if err := aPlain.store.SetContinuityStatus(store.ContinuityStatus{
		At: time.Now().UTC().Format(time.RFC3339), Snapshot: plainName, Record: madePlain.Record, Signed: false,
	}); err != nil {
		t.Fatal(err)
	}

	aPlain.continuity.VolumeSpace = func(p string) (int64, int64, string, error) {
		if p == dirPlain {
			return 0, 4096, "vol-dest-full", nil
		}
		return 64 << 20, 4096, "vol-root", nil
	}
	signedP, notSignedP := aPlain.continuity.signKeptAtStart(t.Context(), cfgPlain)
	if len(signedP) != 0 || notSignedP[plainName] == "" || !strings.Contains(notSignedP[plainName], "not a regular file") {
		t.Fatalf("plaintext snapshot with symlink: signed=%v notSigned=%v, want regular-file refusal", signedP, notSignedP)
	}
	stP, okP, err := aPlain.store.ContinuityStatus()
	if err != nil || !okP || stP.Signed {
		t.Fatalf("ContinuityStatus MUST remain Signed=false for plaintext dir with symlink: st=%+v ok=%v err=%v", stP, okP, err)
	}
}

func TestSnapshotSpaceLargeManifestOver16MiBAdoptionWithZeroDestSpace(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "large_sums_evt_1")
	cfg := a.configSnapshot()
	dir := a.backupsDir(cfg)

	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("seed encrypted snapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	archivePath := filepath.Join(dir, k.Name)
	snapKey, err := os.ReadFile(a.continuity.snapshotKeyPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	recipient, err := escrow.SnapshotRecipient(snapKey)
	if err != nil {
		t.Fatal(err)
	}

	repackDir := filepath.Join(t.TempDir(), "repack-17m")
	baseNames, err := escrow.OpenSnapshot(archivePath, snapKey, repackDir)
	if err != nil {
		t.Fatal(err)
	}

	padLine := strings.Repeat("c", 64) + "  witness-abandoned/0000000000000000000000000000000000000000000000000000000000000000.json\n"
	reps := (17<<20)/len(padLine) + 1
	bigUnsigned := strings.Repeat(padLine, reps)
	if len(bigUnsigned) <= 16<<20 {
		t.Fatalf("expected >16 MiB manifest, got %d bytes", len(bigUnsigned))
	}
	sigLine := strings.Repeat("d", 64) + "  " + SnapshotSumsSig + "\n"
	bigSigned := bigUnsigned + sigLine

	writeRepacked := func(sumsContent string) string {
		if err := os.WriteFile(filepath.Join(repackDir, SnapshotSums), []byte(sumsContent), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(archivePath); err != nil {
			t.Fatal(err)
		}
		if err := escrow.EncryptSnapshot(repackDir, baseNames, recipient, archivePath); err != nil {
			t.Fatalf("EncryptSnapshot(>16MiB): %v", err)
		}
		h, err := fileSHA256(archivePath)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	const unit int64 = 4096
	reserve := int64(1 << 20)
	a.continuity.SnapshotSpaceReserve = &reserve
	a.continuity.VolumeSpace = func(p string) (int64, int64, string, error) {
		if p == dir {
			return 0, unit, "vol-dest-full", nil
		}
		return 128 << 20, unit, "vol-root-ample", nil
	}

	signedHash := writeRepacked(bigSigned)
	if err := a.store.SetContinuityStatus(store.ContinuityStatus{
		At: time.Now().UTC().Format(time.RFC3339), Snapshot: k.Name, Record: k.Record, Signed: false,
	}); err != nil {
		t.Fatal(err)
	}
	signed, notSigned := a.continuity.signKeptAtStart(t.Context(), cfg)
	if len(signed) != 0 || len(notSigned) != 0 {
		t.Fatalf(">16 MiB signed archive with destFree=0: signed=%v notSigned=%v, want empty", signed, notSigned)
	}
	st, ok, err := a.store.ContinuityStatus()
	if err != nil || !ok || !st.Signed {
		t.Fatalf(">16 MiB signed archive ContinuityStatus: st=%+v ok=%v err=%v, want Signed=true", st, ok, err)
	}
	keptAfter, _ := keptSnapshots(dir)
	if len(keptAfter) != 1 || keptAfter[0].Name != k.Name {
		t.Fatalf(">16 MiB signed archive triggered unexpected capture: kept=%+v", keptAfter)
	}
	afterSignedHash, err := fileSHA256(archivePath)
	if err != nil || afterSignedHash != signedHash {
		t.Fatalf(">16 MiB signed archive hash changed: before=%s after=%s err=%v", signedHash, afterSignedHash, err)
	}

	unsignedHash := writeRepacked(bigUnsigned)
	heads := map[uint64]string{k.Record: a.ledger.LastHash()}
	if err := a.continuity.signOne(t.Context(), cfg, dir, k, a.door.kp, heads); !errors.Is(err, ErrInsufficientSnapshotSpace) {
		t.Fatalf(">16 MiB unsigned archive with destFree=0: got err=%v, want ErrInsufficientSnapshotSpace", err)
	}
	afterUnsignedHash, err := fileSHA256(archivePath)
	if err != nil || afterUnsignedHash != unsignedHash {
		t.Fatalf(">16 MiB unsigned archive hash changed: before=%s after=%s err=%v", unsignedHash, afterUnsignedHash, err)
	}
}

func TestProveRestoreScratchAllocationScaling(t *testing.T) {

	for _, tc := range []struct {
		name        string
		events      int
		payloadSize int
		wantShmMin  int64
	}{
		{name: "small_5_events", events: 5, payloadSize: 32, wantShmMin: 32 << 10},
		{name: "medium_250_events", events: 250, payloadSize: 32, wantShmMin: 32 << 10},
		{name: "large_wal_index_over_4062_pages", events: 360, payloadSize: 28000, wantShmMin: 64 << 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _ := maintAppWithRecovery(t)
			filler := strings.Repeat("x", tc.payloadSize)
			for i := 0; i < tc.events; i++ {
				id := fmt.Sprintf("proof_scale_%04d", i)
				if _, err := a.door.Append(ledger.EventExperienceCreate, 3,
					map[string]any{
						"id": id, "content": id + " " + filler, "category": "observation", "provenance": "self",
					}, ""); err != nil {
					t.Fatalf("append %d: %v", i, err)
				}
			}
			workDir := t.TempDir()
			ledgerCopy := filepath.Join(workDir, "ledger.jsonl")
			dbCopy := filepath.Join(workDir, SnapshotDB)
			at, pin, err := a.continuity.w.Capture(t.Context(), ledgerCopy)
			if err != nil {
				t.Fatalf("Capture: %v", err)
			}
			if err := pin.BackupTo(t.Context(), dbCopy); err != nil {
				pin.Release()
				t.Fatalf("BackupTo: %v", err)
			}
			pin.Release()

			dbInfo, err := os.Stat(dbCopy)
			if err != nil {
				t.Fatal(err)
			}
			vs, err := volumeSpaceAt(workDir)
			if err != nil {
				t.Fatalf("volumeSpaceAt: %v", err)
			}

			scratchDir := filepath.Join(workDir, ".restore-proof")
			var peakAlloc atomic.Int64
			var peakShm atomic.Int64
			stopPoll := make(chan struct{})
			pollDone := make(chan struct{})
			go func() {
				defer close(pollDone)
				ticker := time.NewTicker(500 * time.Microsecond)
				defer ticker.Stop()
				for {
					var cur int64
					var shmSize int64
					_ = filepath.Walk(scratchDir, func(p string, info os.FileInfo, werr error) error {
						if werr != nil || info == nil {
							return nil
						}
						cur += allocatedFSBytes(info, vs.allocUnit)
						if strings.HasSuffix(p, "-shm") {
							shmSize = info.Size()
						}
						return nil
					})
					for {
						prev := peakAlloc.Load()
						if cur <= prev || peakAlloc.CompareAndSwap(prev, cur) {
							break
						}
					}
					for {
						prev := peakShm.Load()
						if shmSize <= prev || peakShm.CompareAndSwap(prev, shmSize) {
							break
						}
					}
					select {
					case <-stopPoll:
						return
					case <-ticker.C:
					}
				}
			}()

			var stopOnce sync.Once
			stopSampler := func() {
				stopOnce.Do(func() {
					close(stopPoll)
					<-pollDone
				})
			}
			defer stopSampler()

			var stoppedBeforeCleanup atomic.Bool
			verified := store.MirrorHead{Seq: at.LastSeq, Hash: at.LastHash}
			proveCtx := store.WithScratchSeams(t.Context(), store.ScratchSeams{
				BeforeRemoveScratch: func(d string) {
					stopSampler()
					if d == scratchDir {
						stoppedBeforeCleanup.Store(true)
					}
				},
			})
			head, _, err := store.ProveRestore(proveCtx, dbCopy, ledgerCopy, scratchDir, verified)
			if err != nil {
				t.Fatalf("ProveRestore: %v", err)
			}
			if !stoppedBeforeCleanup.Load() {
				t.Fatalf("sampler was not joined by BeforeRemoveScratch(%q) before ProveRestore cleanup", scratchDir)
			}
			if head.Seq != at.LastSeq {
				t.Fatalf("ProveRestore head seq=%d, want %d", head.Seq, at.LastSeq)
			}
			baseShmBound := sqliteShmBound(dbInfo.Size())
			prodShmBound := sqliteShmBound(2 * dbInfo.Size())
			bound := proofScratchAlloc(dbInfo.Size(), vs.allocUnit)
			obs := peakAlloc.Load()
			obsShm := peakShm.Load()
			t.Logf("MEASURED ProveRestore workload=%s events=%d dbCopy=%d allocUnit=%d observedPeakFSBlocksBytes=%d observedPeakShm=%d wantShmMin=%d baseShmBound=%d prodShmBound=%d proofScratchBound=%d",
				tc.name, tc.events, dbInfo.Size(), vs.allocUnit, obs, obsShm, tc.wantShmMin, baseShmBound, prodShmBound, bound)
			if baseShmBound < tc.wantShmMin {
				t.Fatalf("sqliteShmBound(%d) = %d, want >= %d", dbInfo.Size(), baseShmBound, tc.wantShmMin)
			}
			if obsShm < tc.wantShmMin {
				t.Fatalf("observed peak -shm = %d, want >= %d (sampler missed expected WAL-index growth)", obsShm, tc.wantShmMin)
			}
			if obsShm > prodShmBound {
				t.Fatalf("observed peak -shm = %d > production WAL-index allowance sqliteShmBound(2*dbSize) = %d", obsShm, prodShmBound)
			}
			if bound < obs {
				t.Fatalf("proofScratchAlloc(%d, %d) = %d < observed peak FS block bytes %d", dbInfo.Size(), vs.allocUnit, bound, obs)
			}
			if _, err := os.Stat(scratchDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("scratchDir still exists after ProveRestore: %v", err)
			}
		})
	}
}

func repackSignedEncryptedArchive(t *testing.T, a *testApp, cfg Settings, archivePath string, mutate func(repackDir string)) {
	t.Helper()
	snapKey, err := os.ReadFile(a.continuity.snapshotKeyPath(cfg))
	if err != nil {
		t.Fatal(err)
	}
	repackDir := filepath.Join(t.TempDir(), "repack")
	baseNames, err := escrow.OpenSnapshot(archivePath, snapKey, repackDir)
	if err != nil {
		t.Fatalf("OpenSnapshot for repack: %v", err)
	}
	var wantReceipt snapshotReceipt
	rawRec, err := os.ReadFile(filepath.Join(repackDir, snapshotReceiptName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawRec, &wantReceipt); err != nil {
		t.Fatal(err)
	}
	mutate(repackDir)
	_ = os.Remove(filepath.Join(repackDir, SnapshotSums))
	_ = os.Remove(filepath.Join(repackDir, SnapshotSumsSig))
	var members []string
	for _, n := range baseNames {
		if n != SnapshotSums && n != SnapshotSumsSig {
			members = append(members, n)
		}
	}
	var sumsBuf strings.Builder
	for _, n := range members {
		h, err := fileSHA256(filepath.Join(repackDir, filepath.FromSlash(n)))
		if err != nil {
			t.Fatal(err)
		}
		sumsBuf.WriteString(h + "  " + n + "\n")
	}
	if err := os.WriteFile(filepath.Join(repackDir, SnapshotSums), []byte(sumsBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := signSums(repackDir, a.door.kp, wantReceipt); err != nil {
		t.Fatalf("signSums(repack): %v", err)
	}
	members = append(members, SnapshotSums, SnapshotSumsSig)
	recipient, err := escrow.SnapshotRecipient(snapKey)
	if err != nil {
		t.Fatal(err)
	}
	tmpOut := archivePath + ".repack"
	if err := escrow.EncryptSnapshot(repackDir, members, recipient, tmpOut); err != nil {
		t.Fatalf("EncryptSnapshot(repack): %v", err)
	}
	if err := os.Rename(tmpOut, archivePath); err != nil {
		t.Fatal(err)
	}
}

func assertNoPrivateWorkLeftovers(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), privateWorkPrefix) {
			t.Fatalf("interrupted proof workspace was not cleaned: %s", e.Name())
		}
	}
}

func TestSnapshotVerifyKeptIntegrityScratchWriteFaultAndCorruptControl(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "integrity_scratch_evt_1")
	cfg := a.configSnapshot()
	root := cfg.PrivateDataDir
	dir := a.backupsDir(cfg)

	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("takeSnapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	archivePath := filepath.Join(dir, k.Name)
	beforeHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}

	var writeHits atomic.Int32
	faultCtx := store.WithScratchSeams(t.Context(), store.ScratchSeams{
		WriteDest: func(f *os.File, p []byte) (int, error) {
			if strings.Contains(filepath.Base(f.Name()), ".integrity-") {
				writeHits.Add(1)
				return 0, errors.New("no space left on device")
			}
			return f.Write(p)
		},
	})
	if _, err := a.continuity.verifyKept(faultCtx, k.Name, false, time.Now()); err == nil {
		t.Fatal("verifyKept unexpectedly succeeded on integrity scratch write fault")
	}
	if writeHits.Load() < 1 {
		t.Fatal("integrity scratch WriteDest seam was never reached")
	}
	if !operatorWasTold(t, a, "snapshot-proof-fault") {
		t.Fatal("expected snapshot-proof-fault alert on integrity scratch write failure")
	}
	if operatorWasTold(t, a, "snapshot-rot") {
		t.Fatal("integrity scratch write failure falsely raised snapshot-rot")
	}
	afterHash, err := fileSHA256(archivePath)
	if err != nil || afterHash != beforeHash {
		t.Fatalf("kept archive changed on integrity scratch write fault: before=%s after=%s err=%v", beforeHash, afterHash, err)
	}
	assertNoPrivateWorkLeftovers(t, root)

	if _, err := a.continuity.verifyKept(t.Context(), k.Name, false, time.Now()); err != nil {
		t.Fatalf("clean retry after integrity scratch fault failed: %v", err)
	}

	repackSignedEncryptedArchive(t, a, cfg, archivePath, func(repackDir string) {
		dbFile := filepath.Join(repackDir, SnapshotDB)
		raw, err := os.ReadFile(dbFile)
		if err != nil {
			t.Fatal(err)
		}
		for i := 4096; i < len(raw) && i < 8192; i++ {
			raw[i] ^= 0xff
		}
		if err := os.WriteFile(dbFile, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	proofErr := a.continuity.proveKept(t.Context(), cfg, dir, k)
	var pf *ProofFailure
	var hf *HostFault
	if errors.As(proofErr, &hf) || !errors.As(proofErr, &pf) || pf.Proof != "database" {
		t.Fatalf("corrupted database copy: got err=%v (HostFault=%v ProofFailure=%+v), want ProofFailure{Proof: database}", proofErr, hf != nil, pf)
	}
	if _, err := a.continuity.verifyKept(t.Context(), k.Name, false, time.Now()); err == nil {
		t.Fatal("verifyKept unexpectedly succeeded on corrupted database copy")
	}
	if !operatorWasTold(t, a, "snapshot-rot") {
		t.Fatal("corrupted database copy did not raise snapshot-rot")
	}
}

func TestSnapshotVerifyKeptRestoreScratchSyncFaultAndReplayMismatchControl(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	cfg := a.configSnapshot()
	root := cfg.PrivateDataDir
	dir := a.backupsDir(cfg)

	forkDir := t.TempDir()
	replaceFile(t, cfg.Identity.LedgerPath, filepath.Join(forkDir, "ledger.jsonl"))
	kp, err := crypto.LoadKeyPair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	fork, err := ledger.New(filepath.Join(forkDir, "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fork.Append(ledger.EventExperienceCreate, 3,
		map[string]any{"id": "exp_forked_history", "content": "other branch", "category": "observation", "provenance": "self"}, kp); err != nil {
		t.Fatal(err)
	}
	if err := fork.Close(); err != nil {
		t.Fatal(err)
	}

	appendFixtureEvent(t, a, keyPath, "restore_scratch_evt_1")
	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("takeSnapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	archivePath := filepath.Join(dir, k.Name)
	beforeHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}

	var inspectHits, syncHits atomic.Int32
	faultCtx := store.WithScratchSeams(t.Context(), store.ScratchSeams{
		CreateTemp: func(d, pattern string) (*os.File, error) {
			inspectHits.Add(1)
			return os.CreateTemp(d, pattern)
		},
		SyncDest: func(f *os.File) error {
			if filepath.Base(f.Name()) == SnapshotDB {
				syncHits.Add(1)
				return errors.New("no space left on device")
			}
			return f.Sync()
		},
	})
	if _, err := a.continuity.verifyKept(faultCtx, k.Name, false, time.Now()); err == nil {
		t.Fatal("verifyKept unexpectedly succeeded on restore scratch sync fault")
	}
	if inspectHits.Load() < 1 || syncHits.Load() < 1 {
		t.Fatalf("expected InspectCopy then ProveRestore SyncDest fault: inspectHits=%d syncHits=%d", inspectHits.Load(), syncHits.Load())
	}
	if !operatorWasTold(t, a, "snapshot-proof-fault") {
		t.Fatal("expected snapshot-proof-fault alert on restore scratch sync failure")
	}
	if operatorWasTold(t, a, "snapshot-rot") {
		t.Fatal("restore scratch sync failure falsely raised snapshot-rot")
	}
	afterHash, err := fileSHA256(archivePath)
	if err != nil || afterHash != beforeHash {
		t.Fatalf("kept archive changed on restore scratch sync fault: before=%s after=%s err=%v", beforeHash, afterHash, err)
	}
	assertNoPrivateWorkLeftovers(t, root)

	if _, err := a.continuity.verifyKept(t.Context(), k.Name, false, time.Now()); err != nil {
		t.Fatalf("clean retry after restore scratch sync fault failed: %v", err)
	}

	repackSignedEncryptedArchive(t, a, cfg, archivePath, func(repackDir string) {
		replaceFile(t, filepath.Join(forkDir, "ledger.jsonl"), filepath.Join(repackDir, "ledger.jsonl"))
	})
	proofErr := a.continuity.proveKept(t.Context(), cfg, dir, k)
	var pf *ProofFailure
	var hf *HostFault
	if errors.As(proofErr, &hf) || !errors.As(proofErr, &pf) || pf.Proof != "restore" {
		t.Fatalf("replay mismatch: got err=%v (HostFault=%v ProofFailure=%+v), want ProofFailure{Proof: restore}", proofErr, hf != nil, pf)
	}
	if _, err := a.continuity.verifyKept(t.Context(), k.Name, false, time.Now()); err == nil {
		t.Fatal("verifyKept unexpectedly succeeded on replay mismatch")
	}
	if !operatorWasTold(t, a, "snapshot-rot") {
		t.Fatal("replay mismatch did not raise snapshot-rot")
	}
}

func TestSnapshotVerifyKeptCancelledAndDeadlinePreserveArchiveAndRetry(t *testing.T) {
	a, _, keyPath := maintAppWithRecovery(t)
	appendFixtureEvent(t, a, keyPath, "cancel_verify_evt_1")
	cfg := a.configSnapshot()
	root := cfg.PrivateDataDir
	dir := a.backupsDir(cfg)

	made, err := a.continuity.takeSnapshot(t.Context(), cfg, dir, false)
	if err != nil {
		t.Fatalf("takeSnapshot: %v", err)
	}
	k := keptAt(t, dir, made.Record, true)
	archivePath := filepath.Join(dir, k.Name)
	beforeHash, err := fileSHA256(archivePath)
	if err != nil {
		t.Fatal(err)
	}

	assertInterrupted := func(t *testing.T, label string, err error, wantErr error) {
		t.Helper()
		if !errors.Is(err, wantErr) {
			t.Fatalf("%s: got err=%v, want errors.Is(_, %v)", label, err, wantErr)
		}
		var pf *ProofFailure
		if errors.As(err, &pf) {
			t.Fatalf("%s: cancellation wrapped as ProofFailure: %+v", label, pf)
		}
		if operatorWasTold(t, a, "snapshot-rot") {
			t.Fatalf("%s: interrupted verification falsely raised snapshot-rot", label)
		}
		if operatorWasTold(t, a, "snapshot-proof-fault") {
			t.Fatalf("%s: pure interruption unexpectedly raised snapshot-proof-fault", label)
		}
		afterHash, herr := fileSHA256(archivePath)
		if herr != nil || afterHash != beforeHash {
			t.Fatalf("%s: archive hash changed: before=%s after=%s err=%v", label, beforeHash, afterHash, herr)
		}
		assertNoPrivateWorkLeftovers(t, root)
	}

	insCtx, insCancel := context.WithCancel(t.Context())
	insCtx = store.WithScratchSeams(insCtx, store.ScratchSeams{
		ReadSrc: func(f *os.File, p []byte) (int, error) {
			insCancel()
			if len(p) > 64 {
				p = p[:64]
			}
			return f.Read(p)
		},
	})
	_, err = a.continuity.verifyKept(insCtx, k.Name, true, time.Now())
	assertInterrupted(t, "inspect_mid_cancel", err, context.Canceled)

	resCtx, resCancel := context.WithCancel(t.Context())
	var passedInspect atomic.Bool
	resCtx = store.WithScratchSeams(resCtx, store.ScratchSeams{
		OpenDest: func(name string, flag int, perm os.FileMode) (*os.File, error) {
			if filepath.Base(name) == SnapshotDB {
				passedInspect.Store(true)
			}
			return os.OpenFile(name, flag, perm)
		},
		ReadSrc: func(f *os.File, p []byte) (int, error) {
			if passedInspect.Load() {
				resCancel()
			}
			if len(p) > 64 {
				p = p[:64]
			}
			return f.Read(p)
		},
	})
	_, err = a.continuity.verifyKept(resCtx, k.Name, true, time.Now())
	if !passedInspect.Load() {
		t.Fatal("ProveRestore OpenDest was not reached after InspectCopy")
	}
	assertInterrupted(t, "restore_mid_cancel", err, context.Canceled)

	dlCtx, dlCancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer dlCancel()
	_, err = a.continuity.verifyKept(dlCtx, k.Name, true, time.Now())
	assertInterrupted(t, "deadline_exceeded", err, context.DeadlineExceeded)

	if _, err := a.continuity.verifyKept(t.Context(), k.Name, true, time.Now()); err != nil {
		t.Fatalf("immediate clean retry after interruption failed: %v", err)
	}

	repackSignedEncryptedArchive(t, a, cfg, archivePath, func(repackDir string) {
		dbFile := filepath.Join(repackDir, SnapshotDB)
		raw, rerr := os.ReadFile(dbFile)
		if rerr != nil {
			t.Fatal(rerr)
		}
		for i := 4096; i < len(raw) && i < 8192; i++ {
			raw[i] ^= 0xff
		}
		if werr := os.WriteFile(dbFile, raw, 0o600); werr != nil {
			t.Fatal(werr)
		}
	})
	if _, err := a.continuity.verifyKept(t.Context(), k.Name, false, time.Now()); err == nil {
		t.Fatal("verifyKept unexpectedly succeeded on corrupted archive")
	}
	if !operatorWasTold(t, a, "snapshot-rot") {
		t.Fatal("corrupted archive did not raise snapshot-rot")
	}
}
