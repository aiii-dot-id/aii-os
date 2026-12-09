package continuity

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/escrow"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

const (
	defaultSnapshotSpaceReserve int64 = 64 << 20

	minVolumeAllocUnit int64 = 4096

	dirEntryAllocBytes int64 = 256

	receiptLogicalBound int64 = 4096
	sumsSigLogicalBound int64 = 8192

	sqliteShmBlockBytes   int64 = 32 << 10
	sqliteShmFirstFrames  int64 = 4062
	sqliteShmNextFrames   int64 = 4096
	sqliteDefaultPageSize int64 = 4096

	ageHeaderBound    int64 = 4096
	ageStreamNonce    int64 = 16
	ageChunkSize      int64 = 64 << 10
	ageChunkTag       int64 = 16
	tarBlockSize      int64 = 512
	tarEOFTrailerSize int64 = 1024

	compressVFSMagic = "AII-SQLZSTD-001\x00"
)

var ErrInsufficientSnapshotSpace = errors.New("insufficient disk space for snapshot")

type InsufficientSnapshotSpaceError struct {
	Volume        string
	FreeBytes     int64
	RequiredBytes int64
	ReserveBytes  int64
}

func (e *InsufficientSnapshotSpaceError) Error() string {
	return fmt.Sprintf("%s on %s: %d bytes available, need at least %d bytes (including %d bytes live reserve)",
		ErrInsufficientSnapshotSpace, e.Volume, e.FreeBytes, e.RequiredBytes, e.ReserveBytes)
}

func (e *InsufficientSnapshotSpaceError) Unwrap() error { return ErrInsufficientSnapshotSpace }

type snapshotMemberSize struct {
	name string
	size int64
}

type snapshotSpaceEstimate struct {
	dbCopyLogical       int64
	workSetAlloc        int64
	proofScratchAlloc   int64
	signMetaAlloc       int64
	finalMetaAlloc      int64
	destPeak            int64
	needRoot            int64
	needDest            int64
	unsignedSumsLogical int64
	signedSumsLogical   int64
}

func allocBytes(logical, unit int64) int64 {
	if unit < minVolumeAllocUnit {
		unit = minVolumeAllocUnit
	}
	if logical < 1 {
		logical = 1
	}
	return ((logical + unit - 1) / unit) * unit
}

func dirAllocBytes(entries, unit int64) int64 {
	if entries < 0 {
		entries = 0
	}
	return allocBytes((entries+2)*dirEntryAllocBytes, unit)
}

func alignUp(n, align int64) int64 {
	if n <= 0 {
		return 0
	}
	return ((n + align - 1) / align) * align
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func tarMemberBytes(name string, size int64) int64 {
	if size < 0 {
		size = 0
	}
	total := tarBlockSize + alignUp(size, tarBlockSize)
	if len(name) > 100 || size >= 1<<33 || !isASCIIString(name) {

		total += tarBlockSize + alignUp(int64(len(name))+64, tarBlockSize)
	}
	return total
}

func encryptedArchiveAlloc(members []snapshotMemberSize, destAllocUnit int64) int64 {
	tarBytes := tarEOFTrailerSize
	for _, m := range members {
		tarBytes += tarMemberBytes(m.name, m.size)
	}
	chunks := (tarBytes + ageChunkSize - 1) / ageChunkSize
	if chunks < 1 {
		chunks = 1
	}
	cipherLogical := ageHeaderBound + ageStreamNonce + tarBytes + chunks*ageChunkTag
	return allocBytes(cipherLogical, destAllocUnit)
}

func dbWalFrameOverhead(dbBytes int64) int64 {
	pages := (dbBytes + sqliteDefaultPageSize - 1) / sqliteDefaultPageSize
	if pages < 1 {
		pages = 1
	}
	return 32 + pages*24
}

func sqliteShmBound(dbBytes int64) int64 {
	frames := (dbBytes + sqliteDefaultPageSize - 1) / sqliteDefaultPageSize
	if frames < 1 {
		frames = 1
	}
	blocks := int64(1)
	if frames > sqliteShmFirstFrames {
		blocks += (frames - sqliteShmFirstFrames + sqliteShmNextFrames - 1) / sqliteShmNextFrames
	}
	return blocks * sqliteShmBlockBytes
}

func proofScratchAlloc(dbCopyLogical, rootAlloc int64) int64 {
	walLogical := 2 * dbCopyLogical
	return dirAllocBytes(4, rootAlloc) +
		allocBytes(dbCopyLogical, rootAlloc) +
		allocBytes(walLogical+dbWalFrameOverhead(walLogical), rootAlloc) +
		allocBytes(sqliteShmBound(walLogical), rootAlloc)
}

func (r *Runtime) queryVolumeSpace(path string) (volumeSpace, error) {
	if r.VolumeSpace != nil {
		free, unit, volID, err := r.VolumeSpace(path)
		if err != nil {
			return volumeSpace{}, err
		}
		if unit < minVolumeAllocUnit {
			unit = minVolumeAllocUnit
		}
		return volumeSpace{freeBytes: free, allocUnit: unit, volID: volID}, nil
	}
	return volumeSpaceAt(path)
}

func (r *Runtime) snapshotReserveBytes() int64 {
	if r.SnapshotSpaceReserve != nil {
		if *r.SnapshotSpaceReserve < 0 {
			return 0
		}
		return *r.SnapshotSpaceReserve
	}
	return defaultSnapshotSpaceReserve
}

func fileSizeIfPresent(path string) (int64, bool, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return fi.Size(), true, nil
}

func isCompressedDBOnDisk(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var hdr [len(compressVFSMagic)]byte
	n, err := io.ReadFull(f, hdr[:])
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return n == len(compressVFSMagic) && bytes.Equal(hdr[:], []byte(compressVFSMagic)), nil
}

func liveDatabaseCopyLogical(st *store.Store, dbPath string) (int64, error) {
	dbSize, ok, err := fileSizeIfPresent(dbPath)
	if err != nil || !ok {
		return 0, fmt.Errorf("stat live database %s: %w", dbPath, err)
	}
	baseDB := dbSize
	if st != nil {

		logicalDB, err := st.UncompressedSizeBytes()
		if err != nil {
			return 0, fmt.Errorf("measure uncompressed live database %s: %w", dbPath, err)
		}
		if logicalDB > baseDB {
			baseDB = logicalDB
		}
	} else {
		compressed, err := isCompressedDBOnDisk(dbPath)
		if err != nil {
			return 0, fmt.Errorf("inspect live database format %s: %w", dbPath, err)
		}
		if compressed {
			return 0, fmt.Errorf("cannot size compressed database %s without an open store", dbPath)
		}
	}

	dbCopyLogical := baseDB
	for _, suffix := range []string{"-wal", "-journal"} {
		if extra, present, err := fileSizeIfPresent(dbPath + suffix); err != nil {
			return 0, fmt.Errorf("stat live database recovery file %s: %w", dbPath+suffix, err)
		} else if present {
			dbCopyLogical += extra
		}
	}
	return dbCopyLogical, nil
}

func estimateCaptureSnapshotSpace(st *store.Store, ledgerPath, dbPath string, rootAlloc, destAlloc int64, sharedVol bool, reserve int64) (snapshotSpaceEstimate, error) {
	srcDir := filepath.Dir(ledgerPath)
	ledgerSize, ok, err := fileSizeIfPresent(ledgerPath)
	if err != nil || !ok {
		return snapshotSpaceEstimate{}, fmt.Errorf("stat live ledger %s: %w", ledgerPath, err)
	}
	dbCopyLogical, err := liveDatabaseCopyLogical(st, dbPath)
	if err != nil {
		return snapshotSpaceEstimate{}, err
	}

	members := []snapshotMemberSize{
		{name: "ledger.jsonl", size: ledgerSize},
		{name: SnapshotDB, size: dbCopyLogical},
	}
	topEntries := int64(2)

	segs, err := ledger.SegmentNames(srcDir)
	if err != nil {
		return snapshotSpaceEstimate{}, fmt.Errorf("list sealed segments in %s: %w", srcDir, err)
	}
	for _, seg := range segs {
		sz, present, err := fileSizeIfPresent(filepath.Join(srcDir, seg))
		if err != nil {
			return snapshotSpaceEstimate{}, fmt.Errorf("stat segment %s: %w", seg, err)
		}
		if present {
			members = append(members, snapshotMemberSize{name: seg, size: sz})
			topEntries++
		}
	}

	var dirAlloc int64
	if keys, err := os.ReadDir(witness.WitnessKeysDir(srcDir)); err == nil {
		topEntries++
		var keyCount int64
		for _, e := range keys {
			n := e.Name()
			if e.IsDir() || strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".json") {
				continue
			}
			sz, present, err := fileSizeIfPresent(filepath.Join(srcDir, witness.WitnessKeysDirName, n))
			if err != nil {
				return snapshotSpaceEstimate{}, fmt.Errorf("stat witness key %s: %w", n, err)
			}
			if present {
				members = append(members, snapshotMemberSize{name: witness.WitnessKeysDirName + "/" + n, size: sz})
				keyCount++
			}
		}
		dirAlloc += dirAllocBytes(keyCount, rootAlloc)
	} else if !errors.Is(err, os.ErrNotExist) {
		return snapshotSpaceEstimate{}, fmt.Errorf("list witness keys in %s: %w", srcDir, err)
	}

	if sz, present, err := fileSizeIfPresent(witness.TailPath(srcDir)); err != nil {
		return snapshotSpaceEstimate{}, fmt.Errorf("stat witness tail: %w", err)
	} else if present {
		members = append(members, snapshotMemberSize{name: witness.TailFileName, size: sz})
		topEntries++
	}

	for _, n := range witness.CapturedFileNames() {
		sz, present, err := fileSizeIfPresent(filepath.Join(srcDir, n))
		if err != nil {
			return snapshotSpaceEstimate{}, fmt.Errorf("stat witness file %s: %w", n, err)
		}
		if present {
			members = append(members, snapshotMemberSize{name: n, size: sz})
			topEntries++
		}
	}

	if archives, err := os.ReadDir(filepath.Join(srcDir, witness.AbandonedDirName)); err == nil {
		var archCount int64
		for _, e := range archives {
			if e.IsDir() {
				continue
			}
			sz, present, err := fileSizeIfPresent(filepath.Join(srcDir, witness.AbandonedDirName, e.Name()))
			if err != nil {
				return snapshotSpaceEstimate{}, fmt.Errorf("stat abandoned witness archive %s: %w", e.Name(), err)
			}
			if present {
				members = append(members, snapshotMemberSize{name: witness.AbandonedDirName + "/" + e.Name(), size: sz})
				archCount++
			}
		}
		if archCount > 0 {
			topEntries++
			dirAlloc += dirAllocBytes(archCount, rootAlloc)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return snapshotSpaceEstimate{}, fmt.Errorf("list abandoned witness archives in %s: %w", srcDir, err)
	}

	dirAlloc += dirAllocBytes(topEntries+5, rootAlloc)

	workSetAlloc := dirAlloc
	var unsignedSumsLogical int64
	for _, m := range members {
		workSetAlloc += allocBytes(m.size, rootAlloc)

		unsignedSumsLogical += 64 + 2 + int64(len(m.name)) + 1
	}

	unsignedSumsLogical += 64 + 2 + int64(len(snapshotReceiptName)) + 1

	signedSumsLogical := unsignedSumsLogical + 64 + 2 + int64(len(SnapshotSumsSig)) + 1

	receiptAlloc := allocBytes(receiptLogicalBound, rootAlloc)
	sigAlloc := allocBytes(sumsSigLogicalBound, rootAlloc)
	unsignedSumsAlloc := allocBytes(unsignedSumsLogical, rootAlloc)
	signedSumsAlloc := allocBytes(signedSumsLogical, rootAlloc)

	signMetaAlloc := receiptAlloc + sigAlloc + unsignedSumsAlloc + signedSumsAlloc
	finalMetaAlloc := receiptAlloc + sigAlloc + signedSumsAlloc
	proofAlloc := proofScratchAlloc(dbCopyLogical, rootAlloc)

	tarMembers := make([]snapshotMemberSize, 0, len(members)+3)
	tarMembers = append(tarMembers, members...)
	tarMembers = append(tarMembers,
		snapshotMemberSize{name: snapshotReceiptName, size: receiptLogicalBound},
		snapshotMemberSize{name: SnapshotSums, size: signedSumsLogical},
		snapshotMemberSize{name: escrow.SumsSigName, size: sumsSigLogicalBound},
	)
	destPeak := encryptedArchiveAlloc(tarMembers, destAlloc)

	proofPeak := workSetAlloc + proofAlloc
	signPeak := workSetAlloc + signMetaAlloc

	var needRoot, needDest int64
	if sharedVol {
		encryptPeak := workSetAlloc + finalMetaAlloc + destPeak
		needRoot = max(proofPeak, max(signPeak, encryptPeak)) + reserve
		needDest = needRoot
	} else {
		needRoot = max(proofPeak, signPeak) + reserve
		needDest = destPeak + reserve
	}

	return snapshotSpaceEstimate{
		dbCopyLogical:       dbCopyLogical,
		workSetAlloc:        workSetAlloc,
		proofScratchAlloc:   proofAlloc,
		signMetaAlloc:       signMetaAlloc,
		finalMetaAlloc:      finalMetaAlloc,
		destPeak:            destPeak,
		needRoot:            needRoot,
		needDest:            needDest,
		unsignedSumsLogical: unsignedSumsLogical,
		signedSumsLogical:   signedSumsLogical,
	}, nil
}

func probeDestAncestor(dir string) string {
	destProbe := dir
	for {
		if _, statErr := os.Stat(destProbe); !errors.Is(statErr, os.ErrNotExist) {
			break
		}
		parent := filepath.Dir(destProbe)
		if parent == destProbe {
			break
		}
		destProbe = parent
	}
	return destProbe
}

func (r *Runtime) probeCaptureVolumes(root, dir string) (rootVol, destVol volumeSpace, shared bool, err error) {
	rootVol, err = r.queryVolumeSpace(root)
	if err != nil {
		return volumeSpace{}, volumeSpace{}, false, fmt.Errorf("cannot verify free space for snapshot workspace %s: %w", root, err)
	}
	destVol, err = r.queryVolumeSpace(probeDestAncestor(dir))
	if err != nil {
		return volumeSpace{}, volumeSpace{}, false, fmt.Errorf("cannot verify free space for backup directory %s: %w", dir, err)
	}
	return rootVol, destVol, rootVol.volID == destVol.volID, nil
}

func (r *Runtime) reclaimInterruptedDebris(root, dir string, includeDir bool) {
	r.sweepPrivateSnapshotWork(root)
	if includeDir {
		if removed, serr := sweepSnapshotDebris(dir); serr != nil {
			logsink.Warn("maintenance.error", "could not sweep interrupted snapshot debris in %s during space preflight: %v", dir, serr)
		} else if removed > 0 {
			logsink.Warn("maintenance.decision", "reclaimed %d interrupted snapshot working entries in %s before space re-check", removed, dir)
		}
	}
}

func (r *Runtime) ensureCaptureSnapshotSpace(cfg Settings, root, dir string) error {
	active := r.w.Active(cfg.Identity)
	reserve := r.snapshotReserveBytes()
	var st *store.Store
	if r.w.Store != nil {
		st = r.w.Store()
	}

	check := func() (rootVol, destVol volumeSpace, shared bool, est snapshotSpaceEstimate, ok bool, err error) {
		rootVol, destVol, shared, err = r.probeCaptureVolumes(root, dir)
		if err != nil {
			return rootVol, destVol, shared, est, false, err
		}
		est, err = estimateCaptureSnapshotSpace(st, active.LedgerPath, active.DBPath, rootVol.allocUnit, destVol.allocUnit, shared, reserve)
		if err != nil {
			return rootVol, destVol, shared, est, false, err
		}
		if rootVol.freeBytes >= est.needRoot && (shared || destVol.freeBytes >= est.needDest) {
			return rootVol, destVol, shared, est, true, nil
		}
		return rootVol, destVol, shared, est, false, nil
	}

	_, _, _, _, ok, err := check()
	if err != nil {
		return err
	}
	if ok {
		return nil
	}

	r.reclaimInterruptedDebris(root, dir, true)

	rootVol, destVol, _, est, ok, err := check()
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	if rootVol.freeBytes < est.needRoot {
		return &InsufficientSnapshotSpaceError{
			Volume:        root,
			FreeBytes:     rootVol.freeBytes,
			RequiredBytes: est.needRoot,
			ReserveBytes:  reserve,
		}
	}
	return &InsufficientSnapshotSpaceError{
		Volume:        dir,
		FreeBytes:     destVol.freeBytes,
		RequiredBytes: est.needDest,
		ReserveBytes:  reserve,
	}
}

func retainedEncryptedMembersAlloc(members []escrow.SnapshotMemberInfo, allocUnit int64) (unpackedAlloc, dbLogical, sumsSize int64) {
	seenDirs := map[string]bool{".": true}
	dirEntries := map[string]int{".": 0}
	for _, m := range members {
		clean := path.Clean(m.Name)
		parent := path.Dir(clean)
		dirEntries[parent]++
		for cur := parent; cur != "." && !seenDirs[cur]; cur = path.Dir(cur) {
			seenDirs[cur] = true
			dirEntries[path.Dir(cur)]++
		}
		unpackedAlloc += allocBytes(m.Size, allocUnit)
		if clean == SnapshotDB {
			dbLogical = m.Size
		}
		if clean == SnapshotSums {
			sumsSize = m.Size
		}
	}

	unpackedAlloc += dirAllocBytes(2, allocUnit)
	for _, count := range dirEntries {
		unpackedAlloc += dirAllocBytes(int64(count), allocUnit)
	}
	return unpackedAlloc, dbLogical, sumsSize
}

func retainedSnapshotWorkEstimate(dir string, k keptSnapshot, summary *escrow.SnapshotSummary, rootAlloc, destAlloc int64, forAdopt bool, sharedVol bool, reserve int64) (needRoot, needDest int64, err error) {
	keptPath := filepath.Join(dir, k.Name)
	if !k.Encrypted {
		dbSize, ok, serr := fileSizeIfPresent(filepath.Join(keptPath, SnapshotDB))
		if serr != nil {
			return 0, 0, fmt.Errorf("stat retained snapshot database %s: %w", k.Name, serr)
		}
		if !ok {

			dbSize = 0
		}

		proofNeed := dirAllocBytes(2, rootAlloc) + proofScratchAlloc(dbSize, rootAlloc)
		if !forAdopt {
			return proofNeed + reserve, 0, nil
		}

		sumsSize, _, serr := fileSizeIfPresent(filepath.Join(keptPath, SnapshotSums))
		if serr != nil {
			return 0, 0, fmt.Errorf("stat retained snapshot checksums %s: %w", k.Name, serr)
		}
		signedSums := sumsSize + 64 + 2 + int64(len(SnapshotSumsSig)) + 1
		adoptDest := allocBytes(sumsSigLogicalBound, destAlloc) + allocBytes(signedSums, destAlloc)
		if sharedVol {
			total := proofNeed + adoptDest + reserve
			return total, total, nil
		}
		return proofNeed + reserve, adoptDest + reserve, nil
	}

	if summary == nil {
		return 0, 0, fmt.Errorf("encrypted retained snapshot %s requires member inspection before workspace allocation", k.Name)
	}
	cipherSize, ok, serr := fileSizeIfPresent(keptPath)
	if serr != nil || !ok {
		return 0, 0, fmt.Errorf("stat retained encrypted snapshot %s: %w", k.Name, serr)
	}
	unpackedWork, dbLogical, sumsSize := retainedEncryptedMembersAlloc(summary.Members, rootAlloc)
	proofAlloc := proofScratchAlloc(dbLogical, rootAlloc)
	if !forAdopt {

		return unpackedWork + proofAlloc + reserve, 0, nil
	}

	signedSums := sumsSize + 64 + 2 + int64(len(SnapshotSumsSig)) + 1
	signMeta := allocBytes(sumsSigLogicalBound, rootAlloc) + allocBytes(signedSums, rootAlloc)
	rootPeak := unpackedWork + max(proofAlloc, signMeta)

	reEncryptDest := dirAllocBytes(2, destAlloc) +
		allocBytes(cipherSize+sumsSigLogicalBound+4*tarBlockSize+ageChunkTag, destAlloc)
	if sharedVol {
		encryptPeak := unpackedWork + allocBytes(sumsSigLogicalBound, rootAlloc) + reEncryptDest
		total := max(rootPeak, encryptPeak) + reserve
		return total, total, nil
	}
	return rootPeak + reserve, reEncryptDest + reserve, nil
}

func (r *Runtime) ensureProveSnapshotSpace(root, dir string, k keptSnapshot, summary *escrow.SnapshotSummary) error {
	reserve := r.snapshotReserveBytes()
	check := func() (rootVol volumeSpace, needRoot int64, ok bool, err error) {
		rootVol, err = r.queryVolumeSpace(root)
		if err != nil {
			return volumeSpace{}, 0, false, fmt.Errorf("cannot verify free space for snapshot proof workspace %s: %w", root, err)
		}
		needRoot, _, err = retainedSnapshotWorkEstimate(dir, k, summary, rootVol.allocUnit, rootVol.allocUnit, false, false, reserve)
		if err != nil {
			return rootVol, 0, false, err
		}
		return rootVol, needRoot, rootVol.freeBytes >= needRoot, nil
	}

	_, _, ok, err := check()
	if err != nil {
		return err
	}
	if ok {
		return nil
	}

	includeDir := false
	if rootVol, rerr := r.queryVolumeSpace(root); rerr == nil {
		if destVol, derr := r.queryVolumeSpace(probeDestAncestor(dir)); derr == nil {
			includeDir = rootVol.volID == destVol.volID
		}
	}
	r.reclaimInterruptedDebris(root, dir, includeDir)

	rootVol, needRoot, ok, err := check()
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	return &InsufficientSnapshotSpaceError{
		Volume:        root,
		FreeBytes:     rootVol.freeBytes,
		RequiredBytes: needRoot,
		ReserveBytes:  reserve,
	}
}

func (r *Runtime) ensureAdoptSnapshotSpace(root, dir string, k keptSnapshot, summary *escrow.SnapshotSummary) error {
	reserve := r.snapshotReserveBytes()
	check := func() (rootVol, destVol volumeSpace, shared bool, needRoot, needDest int64, ok bool, err error) {
		rootVol, destVol, shared, err = r.probeCaptureVolumes(root, dir)
		if err != nil {
			return rootVol, destVol, shared, 0, 0, false, err
		}
		needRoot, needDest, err = retainedSnapshotWorkEstimate(dir, k, summary, rootVol.allocUnit, destVol.allocUnit, true, shared, reserve)
		if err != nil {
			return rootVol, destVol, shared, 0, 0, false, err
		}
		if rootVol.freeBytes >= needRoot && (shared || destVol.freeBytes >= needDest) {
			return rootVol, destVol, shared, needRoot, needDest, true, nil
		}
		return rootVol, destVol, shared, needRoot, needDest, false, nil
	}

	_, _, _, _, _, ok, err := check()
	if err != nil {
		return err
	}
	if ok {
		return nil
	}

	r.reclaimInterruptedDebris(root, dir, true)

	rootVol, destVol, _, needRoot, needDest, ok, err := check()
	if err != nil {
		return err
	}
	if ok {
		return nil
	}
	if rootVol.freeBytes < needRoot {
		return &InsufficientSnapshotSpaceError{
			Volume:        root,
			FreeBytes:     rootVol.freeBytes,
			RequiredBytes: needRoot,
			ReserveBytes:  reserve,
		}
	}
	return &InsufficientSnapshotSpaceError{
		Volume:        dir,
		FreeBytes:     destVol.freeBytes,
		RequiredBytes: needDest,
		ReserveBytes:  reserve,
	}
}
