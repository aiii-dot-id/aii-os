package genesis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/filelock"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

const (
	Ring5ObservedFileName = "ring5-observed.json"

	ring5ObservedLockName    = ".ring5-observed.lock"
	ring5ObservedSchemaV1    = 1
	maxRing5ObservedEntries  = 256
	maxRing5ObservedBytes    = 2 << 20
	ring5ObservedLockTimeout = 5 * time.Second
)

var ErrRing5Observed = errors.New("Ring 5 observed retirement sidecar")

func wrapRing5ObservedErr(err error) error {
	if err == nil ||
		errors.Is(err, ErrRing5Observed) ||
		errors.Is(err, ErrRing5KeyRevoked) ||
		errors.Is(err, ErrRing5Superseded) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var tooOld *RuntimeTooOld
	if errors.As(err, &tooOld) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrRing5Observed, err)
}

var openRing5ObservedFile = func(path string) (io.ReadCloser, error) {
	return atomicfile.Open(path)
}

var writeRing5ObservedFile = func(path string, data []byte, perm os.FileMode) (bool, error) {
	return atomicfile.WriteReplace(path, data, perm)
}

var (
	ring5ObservedDirMu    sync.Mutex
	ring5ObservedDirLocks = map[string]*sync.Mutex{}
)

func ring5ObservedMutexFor(dir string) *sync.Mutex {
	key := filepath.Clean(dir)
	ring5ObservedDirMu.Lock()
	defer ring5ObservedDirMu.Unlock()
	mu := ring5ObservedDirLocks[key]
	if mu == nil {
		mu = &sync.Mutex{}
		ring5ObservedDirLocks[key] = mu
	}
	return mu
}

type ring5ObservedDoc struct {
	SchemaVersion int                   `json:"schema_version"`
	Observations  []ring5ObservedRecord `json:"observations"`
}

type ring5ObservedRecord struct {
	PubkeyBundle   string `json:"pubkey_bundle"`
	ManifestBundle string `json:"manifest_bundle"`
}

type ring5ObservedFloor struct {
	records       map[string]ring5ObservedRecord
	retiredHashes map[string]struct{}
	revokedKeys   map[string]struct{}
}

func newRing5ObservedFloor() *ring5ObservedFloor {
	return &ring5ObservedFloor{
		records:       make(map[string]ring5ObservedRecord),
		retiredHashes: make(map[string]struct{}),
		revokedKeys:   make(map[string]struct{}),
	}
}

func (f *ring5ObservedFloor) hasRevokedKey(keyID string) bool {
	if f == nil {
		return false
	}
	_, ok := f.revokedKeys[keyID]
	return ok
}

func (f *ring5ObservedFloor) hasRetiredHash(hash string) bool {
	if f == nil {
		return false
	}
	_, ok := f.retiredHashes[hash]
	return ok
}

func (f *ring5ObservedFloor) coversRetirements(ret Ring5ManifestRetirement) bool {
	for _, h := range ret.SupersedesArtifactHashes {
		if !isShippedRetiredRing5Hash(h) && !f.hasRetiredHash(h) {
			return false
		}
	}
	for _, h := range ret.RevokedArtifactHashes {
		if !isShippedRetiredRing5Hash(h) && !f.hasRetiredHash(h) {
			return false
		}
	}
	for _, k := range ret.RevokedKeyIDs {
		if !isShippedRevokedRing5Key(k) && !f.hasRevokedKey(k) {
			return false
		}
	}
	return true
}

func (r Ring5ManifestRetirement) hasPostCutRetirements() bool {
	for _, h := range r.SupersedesArtifactHashes {
		if !isShippedRetiredRing5Hash(h) {
			return true
		}
	}
	for _, h := range r.RevokedArtifactHashes {
		if !isShippedRetiredRing5Hash(h) {
			return true
		}
	}
	for _, k := range r.RevokedKeyIDs {
		if !isShippedRevokedRing5Key(k) {
			return true
		}
	}
	return false
}

func isShippedRetiredRing5Hash(hash string) bool {
	_, ok := shippedRing5Retired()[hash]
	return ok
}

func isShippedRevokedRing5Key(keyID string) bool {
	_, ok := shippedRing5RevokedKeys()[keyID]
	return ok
}

func ring5ObservedStatRefusal(path string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		if fi, perr := os.Lstat(filepath.Dir(path)); perr == nil && !fi.IsDir() {
			return fmt.Errorf("stat %s: parent %s is not a directory", path, filepath.Dir(path))
		}
		return nil
	}
	return err
}

func readRing5ObservedBounded(path string) ([]byte, error) {
	rc, err := openRing5ObservedFile(path)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxRing5ObservedBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxRing5ObservedBytes {
		return nil, fmt.Errorf("%s exceeds maximum size (> %d bytes)", Ring5ObservedFileName, maxRing5ObservedBytes)
	}
	return raw, nil
}

func loadRing5Observed(dir string, root *publicKeyEnvelope) (*ring5ObservedFloor, error) {
	path := filepath.Join(dir, Ring5ObservedFileName)
	raw, err := readRing5ObservedBounded(path)
	if err != nil {
		if refusal := ring5ObservedStatRefusal(path, err); refusal != nil {
			return nil, fmt.Errorf("read %s: %w", Ring5ObservedFileName, refusal)
		}
		return newRing5ObservedFloor(), nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var doc ring5ObservedDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", Ring5ObservedFileName, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse %s: unexpected trailing content", Ring5ObservedFileName)
	}
	if doc.SchemaVersion != ring5ObservedSchemaV1 {
		return nil, fmt.Errorf("%s: unsupported schema_version %d", Ring5ObservedFileName, doc.SchemaVersion)
	}
	if doc.Observations == nil {
		return nil, fmt.Errorf("%s: observations array is required", Ring5ObservedFileName)
	}
	if len(doc.Observations) > maxRing5ObservedEntries {
		return nil, fmt.Errorf("%s: %d observations exceed cap %d", Ring5ObservedFileName, len(doc.Observations), maxRing5ObservedEntries)
	}

	floor := newRing5ObservedFloor()
	for i, rec := range doc.Observations {
		if strings.TrimSpace(rec.PubkeyBundle) == "" || strings.TrimSpace(rec.ManifestBundle) == "" {
			return nil, fmt.Errorf("%s: observation %d missing bundle bytes", Ring5ObservedFileName, i)
		}
		chainBytes, err := base64.StdEncoding.DecodeString(rec.PubkeyBundle)
		if err != nil || len(chainBytes) == 0 || len(chainBytes) > maxBundleBytes {
			return nil, fmt.Errorf("%s: observation %d invalid pubkey_bundle", Ring5ObservedFileName, i)
		}
		manifestBytes, err := base64.StdEncoding.DecodeString(rec.ManifestBundle)
		if err != nil || len(manifestBytes) == 0 || len(manifestBytes) > maxBundleBytes {
			return nil, fmt.Errorf("%s: observation %d invalid manifest_bundle", Ring5ObservedFileName, i)
		}
		sum := sha256.Sum256(manifestBytes)
		digest := hex.EncodeToString(sum[:])
		if _, dup := floor.records[digest]; dup {
			return nil, fmt.Errorf("%s: duplicate observation manifest %s", Ring5ObservedFileName, digest)
		}
		ret, err := verifyHistoricalRing5Observation(chainBytes, manifestBytes, root)
		if err != nil {
			return nil, fmt.Errorf("%s: observation %d verification failed: %w", Ring5ObservedFileName, i, err)
		}
		if len(ret.SupersedesArtifactHashes) == 0 && len(ret.RevokedArtifactHashes) == 0 && len(ret.RevokedKeyIDs) == 0 {
			return nil, fmt.Errorf("%s: observation %d carries no retirements or key revocations", Ring5ObservedFileName, i)
		}
		floor.records[digest] = rec
		for _, h := range ret.SupersedesArtifactHashes {
			floor.retiredHashes[h] = struct{}{}
		}
		for _, h := range ret.RevokedArtifactHashes {
			floor.retiredHashes[h] = struct{}{}
		}
		for _, k := range ret.RevokedKeyIDs {
			floor.revokedKeys[k] = struct{}{}
		}
	}
	return floor, nil
}

func verifyHistoricalRing5Observation(chainBytes, manifestBytes []byte, root *publicKeyEnvelope) (Ring5ManifestRetirement, error) {
	pubkey, err := historicalDomainKeyFrom(chainBytes, "ring5.pubkey", root)
	if err != nil {
		return Ring5ManifestRetirement{}, err
	}
	manifestPayload, err := verifyBundlePayload(manifestBytes, pubkey, "ring5.manifest")
	if err != nil {
		return Ring5ManifestRetirement{}, fmt.Errorf("manifest signature verification failed: %w", err)
	}
	m, err := parseAndValidateRing5ManifestHistorical(manifestPayload, pubkey)
	if err != nil {
		return Ring5ManifestRetirement{}, fmt.Errorf("manifest invalid: %w", err)
	}
	sum := sha256.Sum256(manifestBytes)
	return Ring5ManifestRetirement{
		ManifestSHA256:           hex.EncodeToString(sum[:]),
		ArtifactVersion:          m.ArtifactVersion,
		ArtifactHash:             m.ArtifactHash,
		KeyID:                    m.KeyID,
		SupersedesArtifactHashes: slices.Clone(m.SupersedesArtifactHashes),
		RevokedArtifactHashes:    slices.Clone(m.RevokedArtifactHashes),
		RevokedKeyIDs:            slices.Clone(m.RevokedKeyIDs),
	}, nil
}

func parseAndValidateRing5ManifestHistorical(payload json.RawMessage, key *publicKeyEnvelope) (*ring5Manifest, error) {
	m, notBefore, expires, err := parseAndValidateRing5ManifestCore(payload, key)
	if err != nil {
		return nil, err
	}
	if !notBefore.IsZero() && !notBefore.Before(expires) {
		return nil, fmt.Errorf("not_before must be before expires_at")
	}
	if err := validateSHA256Prefixed(m.ArtifactHash); err != nil {
		return nil, fmt.Errorf("artifact_hash: %w", err)
	}
	for _, h := range m.SupersedesArtifactHashes {
		if err := validateSHA256Prefixed(h); err != nil {
			return nil, fmt.Errorf("supersedes_artifact_hashes: %w", err)
		}
	}
	for _, h := range m.RevokedArtifactHashes {
		if err := validateSHA256Prefixed(h); err != nil {
			return nil, fmt.Errorf("revoked_artifact_hashes: %w", err)
		}
	}
	for _, k := range m.RevokedKeyIDs {
		if err := validateRing5KeyID(k); err != nil {
			return nil, fmt.Errorf("revoked_key_ids: %w", err)
		}
	}
	if strings.TrimSpace(m.MinRuntimeVersion) != "" && !version.Valid(m.MinRuntimeVersion) {
		return nil, fmt.Errorf("min_runtime_version %q is not a version", m.MinRuntimeVersion)
	}
	return m, nil
}

func validateLiveRetirementsForStorage(ret Ring5ManifestRetirement) error {
	if err := validateSHA256Prefixed(ret.ArtifactHash); err != nil {
		return fmt.Errorf("artifact_hash: %w", err)
	}
	for _, h := range ret.SupersedesArtifactHashes {
		if err := validateSHA256Prefixed(h); err != nil {
			return fmt.Errorf("supersedes_artifact_hashes: %w", err)
		}
	}
	for _, h := range ret.RevokedArtifactHashes {
		if err := validateSHA256Prefixed(h); err != nil {
			return fmt.Errorf("revoked_artifact_hashes: %w", err)
		}
	}
	for _, k := range ret.RevokedKeyIDs {
		if err := validateRing5KeyID(k); err != nil {
			return fmt.Errorf("revoked_key_ids: %w", err)
		}
	}
	return nil
}

func persistRing5Observed(dir string, floor *ring5ObservedFloor) error {
	if len(floor.records) > maxRing5ObservedEntries {
		return fmt.Errorf("%s: %d observations exceed cap %d", Ring5ObservedFileName, len(floor.records), maxRing5ObservedEntries)
	}
	digests := make([]string, 0, len(floor.records))
	for d := range floor.records {
		digests = append(digests, d)
	}
	slices.Sort(digests)
	obs := make([]ring5ObservedRecord, 0, len(digests))
	for _, d := range digests {
		obs = append(obs, floor.records[d])
	}
	raw, err := json.MarshalIndent(ring5ObservedDoc{
		SchemaVersion: ring5ObservedSchemaV1,
		Observations:  obs,
	}, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal %s: %w", Ring5ObservedFileName, err)
	}
	raw = append(raw, '\n')
	if len(raw) > maxRing5ObservedBytes {
		return fmt.Errorf("%s exceeds maximum size (%d > %d bytes)", Ring5ObservedFileName, len(raw), maxRing5ObservedBytes)
	}
	path := filepath.Join(dir, Ring5ObservedFileName)
	published, err := writeRing5ObservedFile(path, raw, 0o600)
	if err != nil {

		return fmt.Errorf("record observed Ring 5 retirements (published=%t): %w", published, err)
	}
	return nil
}

func withRing5ObservedReadLock(ctx context.Context, dir string, fn func() error) error {
	mu := ring5ObservedMutexFor(dir)
	mu.Lock()
	defer mu.Unlock()

	lockPath := filepath.Join(dir, ring5ObservedLockName)
	f, err := os.Open(lockPath)
	if err != nil {
		if refusal := ring5ObservedStatRefusal(lockPath, err); refusal != nil {
			return fmt.Errorf("open %s: %w", ring5ObservedLockName, refusal)
		}

		return fn()
	}
	defer f.Close()
	if err := acquireFileLockBounded(ctx, f, filelock.RLock, ring5ObservedLockTimeout); err != nil {
		return fmt.Errorf("lock %s for read: %w", ring5ObservedLockName, err)
	}
	return fn()
}

func withRing5ObservedWriteLock(ctx context.Context, dir string, fn func() error) error {
	mu := ring5ObservedMutexFor(dir)
	mu.Lock()
	defer mu.Unlock()

	lockPath := filepath.Join(dir, ring5ObservedLockName)
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open %s: %w", ring5ObservedLockName, err)
	}
	defer f.Close()
	if err := acquireFileLockBounded(ctx, f, filelock.Lock, ring5ObservedLockTimeout); err != nil {
		return fmt.Errorf("lock %s for write: %w", ring5ObservedLockName, err)
	}
	return fn()
}

func acquireFileLockBounded(ctx context.Context, f *os.File, take func(*os.File) error, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	wait := 10 * time.Millisecond
	for {
		err := take(f)
		if err == nil {
			return nil
		}
		if !errors.Is(err, filelock.ErrHeld) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for lock: %w", err)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		if wait < 50*time.Millisecond {
			wait *= 2
			if wait > 50*time.Millisecond {
				wait = 50 * time.Millisecond
			}
		}
	}
}

func (c *GenesisClient) verifyAndRecordRing5Observed(chainBytes, bundleBytes, manifestBytes []byte, root *publicKeyEnvelope, running string) (string, Ring5ManifestRetirement, error) {

	content, ret, err := verifyRing5Full(chainBytes, bundleBytes, manifestBytes, root, c.now(), running, nil)
	if err != nil {
		return "", Ring5ManifestRetirement{}, err
	}

	dir := c.ring5ObservedDir
	needRecord := ret.hasPostCutRetirements()

	alreadyCovered := false
	var liveErr error
	if err := withRing5ObservedReadLock(c.lifetime(), dir, func() error {
		floor, lerr := loadRing5Observed(dir, root)
		if lerr != nil {
			return wrapRing5ObservedErr(lerr)
		}
		if floor.hasRevokedKey(ret.KeyID) {
			liveErr = fmt.Errorf("Ring 5 key %s: %w", ret.KeyID, ErrRing5KeyRevoked)
			return nil
		}
		if floor.hasRetiredHash(ret.ArtifactHash) {
			liveErr = fmt.Errorf("Ring 5 bundle %s: %w", ret.ArtifactHash, ErrRing5Superseded)
			return nil
		}
		if !needRecord || floor.coversRetirements(ret) {
			alreadyCovered = true

			content, ret, liveErr = verifyRing5Full(chainBytes, bundleBytes, manifestBytes, root, c.now(), running, floor)
		}
		return nil
	}); err != nil {
		return "", Ring5ManifestRetirement{}, wrapRing5ObservedErr(err)
	}
	if liveErr != nil {
		return "", Ring5ManifestRetirement{}, liveErr
	}
	if !needRecord || alreadyCovered {
		return content, ret, nil
	}

	if err := validateLiveRetirementsForStorage(ret); err != nil {
		return "", Ring5ManifestRetirement{}, fmt.Errorf("Ring 5 manifest retirement invalid: %w", err)
	}

	if c.beforeObservedLock != nil {
		c.beforeObservedLock()
	}

	if err := withRing5ObservedWriteLock(c.lifetime(), dir, func() error {
		floor, lerr := loadRing5Observed(dir, root)
		if lerr != nil {
			return wrapRing5ObservedErr(lerr)
		}
		content, ret, liveErr = verifyRing5Full(chainBytes, bundleBytes, manifestBytes, root, c.now(), running, floor)
		if liveErr != nil {
			return nil
		}
		if floor.coversRetirements(ret) {
			return nil
		}
		if _, exists := floor.records[ret.ManifestSHA256]; exists {
			return nil
		}
		floor.records[ret.ManifestSHA256] = ring5ObservedRecord{
			PubkeyBundle:   base64.StdEncoding.EncodeToString(chainBytes),
			ManifestBundle: base64.StdEncoding.EncodeToString(manifestBytes),
		}
		return wrapRing5ObservedErr(persistRing5Observed(dir, floor))
	}); err != nil {
		return "", Ring5ManifestRetirement{}, wrapRing5ObservedErr(err)
	}
	if liveErr != nil {
		return "", Ring5ManifestRetirement{}, liveErr
	}
	return content, ret, nil
}
