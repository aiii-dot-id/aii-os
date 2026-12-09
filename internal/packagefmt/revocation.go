package packagefmt

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

const ArtifactKindRevocationStatus = "plugin.revocation_status"

type RevocationDomain struct {
	RootKeyType   string
	FileName      string
	ArtifactKinds []string
}

var revocationDomains = []RevocationDomain{
	{keyTypePublisherCertifier, "aiii_plugin_publisher_certifier_status.json",
		[]string{artifactKindPublisherCert, artifactKindManifestSig}},
	{keyTypeReviewer, "aiii_plugin_reviewer_status.json",
		[]string{artifactKindAttestation}},

	{keyTypePlatformRelease, "aiii_platform_release_status.json",
		[]string{artifactKindPlatformSig, ArtifactKindHostRelease, ArtifactKindReleaseEvidence, ArtifactKindReleaseSignerCert}},
}

func RevocationDomains() []RevocationDomain {
	out := make([]RevocationDomain, len(revocationDomains))
	for i, d := range revocationDomains {
		kinds := make([]string, len(d.ArtifactKinds))
		copy(kinds, d.ArtifactKinds)
		out[i] = RevocationDomain{RootKeyType: d.RootKeyType, FileName: d.FileName, ArtifactKinds: kinds}
	}
	return out
}

type RevokedEntry struct {
	ArtifactKind  string `json:"artifact_kind"`
	PayloadSHA256 string `json:"payload_sha256"`
}

type revocationPayload struct {
	SchemaVersion *int            `json:"schema_version"`
	TrustEpoch    *int64          `json:"trust_epoch"`
	Revoked       *[]RevokedEntry `json:"revoked"`
}

type EpochGuard interface {
	TrustEpochHighWater(mark string) (epoch int64, payloadSHA256 string, ok bool, err error)

	AcceptTrustEpoch(mark string, epoch int64, payloadSHA256 string) error
}

func EpochMark(root *sigenvelope.PublicKeyEnvelope) string {
	if root == nil {
		return ""
	}
	key, ok := root.FindPublicKey(crypto.SigAlg)
	if !ok || key.PublicKeyFingerprint == "" {
		return ""
	}
	return root.KeyType + ":" + key.PublicKeyFingerprint
}

type rootSnapshot struct {
	domain        RevocationDomain
	trustEpoch    int64
	payloadSHA256 string
	signer        *sigenvelope.PublicKeyEnvelope
	revoked       map[string]bool
	err           error
}

type RevocationStatusSet struct {
	byRoot map[string]*rootSnapshot
}

func (s *RevocationStatusSet) lookup(rootKeyType string) *rootSnapshot {
	if s == nil {
		return nil
	}
	return s.byRoot[rootKeyType]
}

func (s *RevocationStatusSet) Epoch(rootKeyType string) (int64, bool) {
	snap := s.lookup(rootKeyType)
	if snap == nil || snap.err != nil {
		return 0, false
	}
	return snap.trustEpoch, true
}

func (s *RevocationStatusSet) Describe() []string {
	var out []string
	for _, d := range revocationDomains {
		snap := s.lookup(d.RootKeyType)
		switch {
		case snap == nil:
			out = append(out, fmt.Sprintf("revocation %s: ABSENT (no status set loaded)", d.RootKeyType))
		case snap.err != nil:
			out = append(out, fmt.Sprintf("revocation %s: ABSENT (%v)", d.RootKeyType, snap.err))
		default:
			out = append(out, fmt.Sprintf("revocation %s: epoch %d, %d revoked", d.RootKeyType, snap.trustEpoch, len(snap.revoked)))
		}
	}
	return out
}

func LoadRevocationStatus(dir string, roots TrustRoots, guard EpochGuard) *RevocationStatusSet {
	return LoadRevocationStatusAt(dir, roots, guard, time.Now())
}

func LoadRevocationStatusAt(dir string, roots TrustRoots, guard EpochGuard, at time.Time) *RevocationStatusSet {
	set := &RevocationStatusSet{byRoot: make(map[string]*rootSnapshot, len(revocationDomains))}
	for _, d := range revocationDomains {
		set.byRoot[d.RootKeyType] = loadRootSnapshotAt(dir, d, roots, guard, at)
	}
	return set
}

func platformReleaseListOf(roots TrustRoots) *rootlist.List {
	return roots.PlatformReleaseList
}

func resolveStatusSignerAt(raw []byte, d RevocationDomain, roots TrustRoots, at time.Time) (*sigenvelope.PublicKeyEnvelope, error) {
	if d.RootKeyType == keyTypePlatformRelease {
		if list := platformReleaseListOf(roots); list != nil {
			statusRoot, ok := list.Signer(raw)
			if !ok {
				return nil, fmt.Errorf("is not signed by any listed %s root", d.RootKeyType)
			}
			if !statusRoot.Covers(at) {
				return nil, fmt.Errorf("status signer %s does not cover status time %s (retired or outside validity window)", statusRoot.Env.KeyID, at.UTC().Format(time.RFC3339))
			}
			return statusRoot.Env, nil
		}
	}
	root := rootForDomain(roots, d.RootKeyType)
	if root == nil {
		return nil, fmt.Errorf("no %s root pinned — snapshot unverifiable", d.RootKeyType)
	}
	return root, nil
}

func rootForDomain(roots TrustRoots, keyType string) *sigenvelope.PublicKeyEnvelope {
	switch keyType {
	case keyTypePublisherCertifier:
		return roots.PublisherCertifier
	case keyTypeReviewer:
		return roots.Reviewer
	case keyTypePlatformRelease:
		return roots.PlatformRelease
	}
	return nil
}

func loadRootSnapshotAt(dir string, d RevocationDomain, roots TrustRoots, guard EpochGuard, at time.Time) *rootSnapshot {
	absent := func(format string, args ...any) *rootSnapshot {
		return &rootSnapshot{domain: d, err: fmt.Errorf(format, args...)}
	}
	root := rootForDomain(roots, d.RootKeyType)
	hasList := d.RootKeyType == keyTypePlatformRelease && platformReleaseListOf(roots) != nil
	if root == nil && !hasList {
		return absent("no %s root pinned — snapshot unverifiable", d.RootKeyType)
	}
	raw, err := atomicfile.ReadFile(filepath.Join(dir, d.FileName))
	if err != nil {
		if !os.IsNotExist(err) {
			return absent("status file %s unreadable: %v", d.FileName, err)
		}

		if guard != nil {
			return absent("status file %s is missing from the trust directory, where it must be present", d.FileName)
		}

		return shippedStandInAt(d, roots, at)
	}
	signer, err := resolveStatusSignerAt(raw, d, roots, at)
	if err != nil {
		return absent("status file %s: %v", d.FileName, err)
	}
	snap, err := parseRootSnapshotAt(raw, d, signer, at)
	if err != nil {
		return absent("status file %s: %v", d.FileName, err)
	}
	if guard != nil {

		isShipped := bytes.Equal(raw, shippedSnapshot(d.FileName)) &&
			((d.RootKeyType == keyTypePlatformRelease && listContainsRoot(ShippedPlatformReleaseRoots(), signer)) ||
				sameRoot(signer, shippedRoot(d.RootKeyType)))
		if err := applyEpochGuard(snap, signer, guard, !isShipped); err != nil {
			return absent("status file %s: %v", d.FileName, err)
		}
	}
	return snap
}

func ShippedRevocationStatus(roots TrustRoots) *RevocationStatusSet {
	now := time.Now()
	set := &RevocationStatusSet{byRoot: make(map[string]*rootSnapshot, len(revocationDomains))}
	for _, d := range revocationDomains {
		root := rootForDomain(roots, d.RootKeyType)
		hasList := d.RootKeyType == keyTypePlatformRelease && platformReleaseListOf(roots) != nil
		if root == nil && !hasList {
			set.byRoot[d.RootKeyType] = &rootSnapshot{domain: d, err: fmt.Errorf("no %s root pinned — snapshot unverifiable", d.RootKeyType)}
			continue
		}
		set.byRoot[d.RootKeyType] = shippedStandInAt(d, roots, now)
	}
	return set
}

func shippedStandInAt(d RevocationDomain, roots TrustRoots, at time.Time) *rootSnapshot {
	root := rootForDomain(roots, d.RootKeyType)
	if d.RootKeyType == keyTypePlatformRelease {
		list := platformReleaseListOf(roots)
		if list != nil {
			if list != ShippedPlatformReleaseRoots() {
				keyID := ""
				if root != nil {
					keyID = root.KeyID
				}
				return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s missing, and the %s root %q is not the one this program ships, so no snapshot of its own stands in: that root's status file must be read from a trust directory", d.FileName, d.RootKeyType, keyID)}
			}
			raw := shippedSnapshot(d.FileName)
			if raw == nil {
				return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s missing, and this build ships none", d.FileName)}
			}
			signer, err := resolveStatusSignerAt(raw, d, roots, at)
			if err != nil {
				return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s (shipped): %v", d.FileName, err)}
			}
			snap, err := parseRootSnapshotAt(raw, d, signer, at)
			if err != nil {
				return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s (shipped): %v", d.FileName, err)}
			}
			return snap
		}
		if !listContainsRoot(ShippedPlatformReleaseRoots(), root) {
			keyID := ""
			if root != nil {
				keyID = root.KeyID
			}
			return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s missing, and the %s root %q is not the one this program ships, so no snapshot of its own stands in: that root's status file must be read from a trust directory", d.FileName, d.RootKeyType, keyID)}
		}
		raw := shippedSnapshot(d.FileName)
		if raw == nil {
			return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s missing, and this build ships none", d.FileName)}
		}
		snap, err := parseRootSnapshotAt(raw, d, root, at)
		if err != nil {
			return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s (shipped): %v", d.FileName, err)}
		}
		return snap
	}
	if !sameRoot(root, shippedRoot(d.RootKeyType)) {
		return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s missing, and the %s root %q is not the one this program ships, so no snapshot of its own stands in: that root's status file must be read from a trust directory", d.FileName, d.RootKeyType, root.KeyID)}
	}
	raw := shippedSnapshot(d.FileName)
	if raw == nil {
		return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s missing, and this build ships none", d.FileName)}
	}
	snap, err := parseRootSnapshotAt(raw, d, root, at)
	if err != nil {
		return &rootSnapshot{domain: d, err: fmt.Errorf("status file %s (shipped): %v", d.FileName, err)}
	}
	return snap
}

func ProvisionShippedStatus(dir string, roots TrustRoots) ([]string, error) {
	return placeShipped(dir, roots, false)
}

func PlaceShippedStatus(dir string, roots TrustRoots) ([]string, error) {
	return placeShipped(dir, roots, true)
}

func placeShipped(dir string, roots TrustRoots, overOlder bool) ([]string, error) {
	return placeFrom(dir, roots, overOlder, func(d RevocationDomain) (*sigenvelope.PublicKeyEnvelope, []byte) {
		return shippedRoot(d.RootKeyType), shippedSnapshot(d.FileName)
	})
}

func placeFrom(dir string, roots TrustRoots, overOlder bool, shipped func(RevocationDomain) (*sigenvelope.PublicKeyEnvelope, []byte)) ([]string, error) {
	var wrote []string
	var errs []error
	for _, d := range revocationDomains {
		root, raw := shipped(d)
		match := sameRoot(rootForDomain(roots, d.RootKeyType), root)
		if d.RootKeyType == keyTypePlatformRelease && roots.PlatformReleaseList != nil {
			match = roots.PlatformReleaseList == ShippedPlatformReleaseRoots()
		}
		if !match || raw == nil {
			continue
		}
		var placed bool
		var err error
		if overOlder {
			_, placed, err = PlaceStatus(dir, roots, d.FileName, raw)
		} else {
			placed, err = writeIfAbsent(dir, d.FileName, raw)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("status file %s: %w", d.FileName, err))
			continue
		}
		if placed {
			wrote = append(wrote, d.FileName)
		}
	}
	return wrote, errors.Join(errs...)
}

var statusWrite sync.Mutex

func writeIfAbsent(dir, name string, raw []byte) (bool, error) {
	statusWrite.Lock()
	defer statusWrite.Unlock()
	if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
		return false, nil
	} else if !os.IsNotExist(err) {
		return false, err
	}
	if err := writeStatusFile(dir, name, raw); err != nil {
		return false, err
	}
	return true, nil
}

func PlaceStatus(dir string, roots TrustRoots, fileName string, raw []byte) (int64, bool, error) {
	return PlaceStatusAt(dir, roots, fileName, raw, time.Now())
}

func PlaceStatusAt(dir string, roots TrustRoots, fileName string, raw []byte, at time.Time) (int64, bool, error) {
	var (
		d     RevocationDomain
		found bool
	)
	for _, dom := range revocationDomains {
		if dom.FileName == fileName {
			d, found = dom, true
			break
		}
	}
	if !found {
		return 0, false, fmt.Errorf("%q is not the name of a status file", fileName)
	}
	signer, err := resolveStatusSignerAt(raw, d, roots, at)
	if err != nil {
		return 0, false, err
	}
	snap, err := parseRootSnapshotAt(raw, d, signer, at)
	if err != nil {
		return 0, false, err
	}
	statusWrite.Lock()
	defer statusWrite.Unlock()
	there, err := atomicfile.ReadFile(filepath.Join(dir, fileName))
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return snap.trustEpoch, false, fmt.Errorf("the file there cannot be read: %v", err)
	default:
		if d.RootKeyType == keyTypePlatformRelease {
			if list := platformReleaseListOf(roots); list != nil {
				thereRoot, ok := list.Signer(there)
				if !ok {
					return snap.trustEpoch, false, fmt.Errorf("the file there does not verify (not signed by any listed %s root), and a broken file is left for the operator to mend", d.RootKeyType)
				}
				held, herr := parseRootSnapshotShape(there, d, thereRoot.Env)
				if herr != nil {
					return snap.trustEpoch, false, fmt.Errorf("the file there does not verify (%v), and a broken file is left for the operator to mend", herr)
				}
				if sameRootEnvelope(thereRoot.Env, snap.signer) || thereRoot.Covers(at) {
					if held.trustEpoch >= snap.trustEpoch {
						return snap.trustEpoch, false, nil
					}
				}
				break
			}
		}
		held, err := parseRootSnapshotAt(there, d, signer, at)
		if err != nil {
			return snap.trustEpoch, false, fmt.Errorf("the file there does not verify (%v), and a broken file is left for the operator to mend", err)
		}
		if held.trustEpoch >= snap.trustEpoch {
			return snap.trustEpoch, false, nil
		}
	}
	if err := writeStatusFile(dir, fileName, raw); err != nil {
		return snap.trustEpoch, false, err
	}
	return snap.trustEpoch, true, nil
}

func writeStatusFile(dir, name string, raw []byte) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+name+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, name))
}

func domainByFileName(fileName string) (RevocationDomain, error) {
	for _, d := range revocationDomains {
		if d.FileName == fileName {
			return d, nil
		}
	}
	return RevocationDomain{}, fmt.Errorf("%q is not the name of a status file", fileName)
}

func StatusEpoch(roots TrustRoots, fileName string, raw []byte) (int64, error) {
	return StatusEpochAt(roots, fileName, raw, time.Now())
}

func StatusEpochAt(roots TrustRoots, fileName string, raw []byte, at time.Time) (int64, error) {
	d, err := domainByFileName(fileName)
	if err != nil {
		return 0, err
	}
	signer, err := resolveStatusSignerAt(raw, d, roots, at)
	if err != nil {
		return 0, err
	}
	snap, err := parseRootSnapshotAt(raw, d, signer, at)
	if err != nil {
		return 0, err
	}
	return snap.trustEpoch, nil
}

func NextStatusPayload(roots TrustRoots, fileName string, current []byte, withdraw [][]byte) ([]byte, error) {
	return NextStatusPayloadAt(roots, fileName, current, withdraw, time.Now())
}

func NextStatusPayloadAt(roots TrustRoots, fileName string, current []byte, withdraw [][]byte, at time.Time) ([]byte, error) {
	d, err := domainByFileName(fileName)
	if err != nil {
		return nil, err
	}
	signer, err := resolveStatusSignerAt(current, d, roots, at)
	if err != nil {
		return nil, fmt.Errorf("the current list: %w", err)
	}
	snap, err := parseRootSnapshotAt(current, d, signer, at)
	if err != nil {
		return nil, fmt.Errorf("the current list: %w", err)
	}
	keys := make(map[string]bool, len(snap.revoked)+len(withdraw))
	for k := range snap.revoked {
		keys[k] = true
	}
	list := platformReleaseListOf(roots)
	for i, raw := range withdraw {

		var env sigenvelope.Envelope
		if err := sigenvelope.Decode(raw, &env); err != nil {
			return nil, fmt.Errorf("withdrawn artifact %d is not a signature envelope: %v", i+1, err)
		}
		allowed := false
		for _, k := range d.ArtifactKinds {
			allowed = allowed || k == env.ArtifactKind
		}
		if !allowed {
			return nil, fmt.Errorf("withdrawn artifact %d is of kind %q, which the %s root may not revoke", i+1, env.ArtifactKind, d.RootKeyType)
		}
		artRoot := signer
		if d.RootKeyType == keyTypePlatformRelease && list != nil {
			listed, ok := list.Signer(raw)
			if !ok {
				return nil, fmt.Errorf("withdrawn artifact %d is not signed by any listed %s root", i+1, d.RootKeyType)
			}

			if listed.Env.NotBefore != "" {
				nb, perr := time.Parse(time.RFC3339, listed.Env.NotBefore)
				if perr != nil {
					return nil, fmt.Errorf("withdrawn artifact %d signer %s has unreadable not_before: %v", i+1, listed.Env.KeyID, perr)
				}
				if at.Before(nb) {
					return nil, fmt.Errorf("withdrawn artifact %d signer %s is not yet active at %s", i+1, listed.Env.KeyID, at.UTC().Format(time.RFC3339))
				}
			}
			artRoot = listed.Env
		}
		payload, err := sigenvelope.VerifyPayload(raw, artRoot, env.ArtifactKind, crypto.ProfileRoot)
		if err != nil {
			return nil, fmt.Errorf("withdrawn artifact %d does not verify under the pinned %s root: %v", i+1, d.RootKeyType, err)
		}
		canonical, err := canonicaljson.CanonicalizeV1(payload)
		if err != nil {
			return nil, fmt.Errorf("withdrawn artifact %d: %v", i+1, err)
		}
		keys[revokedKey(env.ArtifactKind, sigenvelope.SHA256Prefixed(canonical))] = true
	}
	entries := make([]RevokedEntry, 0, len(keys))
	for k := range keys {
		kind, digest, _ := strings.Cut(k, "\n")
		entries = append(entries, RevokedEntry{ArtifactKind: kind, PayloadSHA256: digest})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].ArtifactKind != entries[j].ArtifactKind {
			return entries[i].ArtifactKind < entries[j].ArtifactKind
		}
		return entries[i].PayloadSHA256 < entries[j].PayloadSHA256
	})
	one, next := 1, snap.trustEpoch+1
	return json.MarshalIndent(revocationPayload{SchemaVersion: &one, TrustEpoch: &next, Revoked: &entries}, "", "  ")
}

func (s *RevocationStatusSet) Entries(rootKeyType string) int {
	snap := s.lookup(rootKeyType)
	if snap == nil || snap.err != nil {
		return 0
	}
	return len(snap.revoked)
}

func IsShippedRoot(root *sigenvelope.PublicKeyEnvelope) bool {
	if root == nil {
		return false
	}
	if root.KeyType == keyTypePlatformRelease {
		for _, r := range ShippedPlatformReleaseRoots().Roots() {
			if sameRootEnvelope(r.Env, root) && r.Env.NotBefore == root.NotBefore && r.Env.ExpiresAt == root.ExpiresAt {
				return true
			}
		}
		return false
	}
	return sameRoot(root, shippedRoot(root.KeyType))
}

func sameRoot(a, b *sigenvelope.PublicKeyEnvelope) bool {
	return a != nil && b != nil && a.KeyID == b.KeyID
}

func parseRootSnapshotShape(raw []byte, d RevocationDomain, root *sigenvelope.PublicKeyEnvelope) (*rootSnapshot, error) {
	if err := sigenvelope.ValidatePublicKeyEnvelopeShape(root, crypto.ProfileRoot); err != nil {
		return nil, fmt.Errorf("pinned %s root invalid: %v", d.RootKeyType, err)
	}
	return parseRootSnapshotWithVerifiedRoot(raw, d, root)
}

func parseRootSnapshotAt(raw []byte, d RevocationDomain, root *sigenvelope.PublicKeyEnvelope, at time.Time) (*rootSnapshot, error) {
	if err := sigenvelope.ValidatePublicKeyEnvelopeShape(root, crypto.ProfileRoot); err != nil {
		return nil, fmt.Errorf("pinned %s root invalid: %v", d.RootKeyType, err)
	}
	if err := sigenvelope.ValidWindow(root, at); err != nil {
		return nil, fmt.Errorf("pinned %s root invalid: %v", d.RootKeyType, err)
	}
	return parseRootSnapshotWithVerifiedRoot(raw, d, root)
}

func parseRootSnapshotWithVerifiedRoot(raw []byte, d RevocationDomain, root *sigenvelope.PublicKeyEnvelope) (*rootSnapshot, error) {
	if root.KeyType != d.RootKeyType {
		return nil, fmt.Errorf("pinned root key_type %q is not %q — trust domains are separate keys", root.KeyType, d.RootKeyType)
	}
	payloadRaw, err := sigenvelope.VerifyPayload(raw, root, ArtifactKindRevocationStatus, crypto.ProfileRoot)
	if err != nil {
		return nil, fmt.Errorf("snapshot does not verify against the pinned %s root: %v", d.RootKeyType, err)
	}
	var p revocationPayload
	if err := strictDecode(payloadRaw, &p); err != nil {
		return nil, fmt.Errorf("payload is not the closed {schema_version, trust_epoch, revoked} object: %v", err)
	}
	if p.SchemaVersion == nil || p.TrustEpoch == nil || p.Revoked == nil {
		return nil, fmt.Errorf("payload is missing a required member (schema_version, trust_epoch, revoked)")
	}
	if *p.SchemaVersion != 1 {
		return nil, fmt.Errorf("schema_version must be exactly 1, got %d", *p.SchemaVersion)
	}
	if *p.TrustEpoch < 1 {
		return nil, fmt.Errorf("trust_epoch must be a positive integer, got %d", *p.TrustEpoch)
	}
	allowed := make(map[string]bool, len(d.ArtifactKinds))
	for _, k := range d.ArtifactKinds {
		allowed[k] = true
	}
	revoked := make(map[string]bool, len(*p.Revoked))
	for i, e := range *p.Revoked {
		if !allowed[e.ArtifactKind] {
			return nil, fmt.Errorf("revoked[%d] artifact_kind %q is outside the %s domain", i, e.ArtifactKind, d.RootKeyType)
		}
		if err := validateRevokedDigest(e.PayloadSHA256); err != nil {
			return nil, fmt.Errorf("revoked[%d]: %v", i, err)
		}
		if i > 0 {
			prev := (*p.Revoked)[i-1]

			if prev.ArtifactKind > e.ArtifactKind ||
				(prev.ArtifactKind == e.ArtifactKind && prev.PayloadSHA256 >= e.PayloadSHA256) {
				return nil, fmt.Errorf("revoked[%d] is not strictly sorted by (artifact_kind, payload_sha256)", i)
			}
		}
		revoked[revokedKey(e.ArtifactKind, e.PayloadSHA256)] = true
	}

	canonical, err := canonicaljson.CanonicalizeV1(payloadRaw)
	if err != nil {
		return nil, fmt.Errorf("canonicalize payload: %v", err)
	}
	return &rootSnapshot{
		domain:        d,
		trustEpoch:    *p.TrustEpoch,
		payloadSHA256: sigenvelope.SHA256Prefixed(canonical),
		signer:        root,
		revoked:       revoked,
	}, nil
}

func validateRevokedDigest(v string) error {
	if err := sigenvelope.ValidatePayloadSHA256(v); err != nil {
		return err
	}
	if hexPart := strings.TrimPrefix(v, "sha256:"); hexPart != strings.ToLower(hexPart) {
		return fmt.Errorf("payload_sha256 hex must be lowercase")
	}
	return nil
}

func revokedKey(kind, digest string) string { return kind + "\n" + digest }

func applyEpochGuard(snap *rootSnapshot, root *sigenvelope.PublicKeyEnvelope, guard EpochGuard, record bool) error {
	mark := EpochMark(root)
	if mark == "" {
		return fmt.Errorf("the pinned %s root has no %s key to name its epoch mark by", snap.domain.RootKeyType, crypto.SigAlg)
	}
	hw, hwSHA, ok, err := guard.TrustEpochHighWater(mark)
	if err != nil {
		return fmt.Errorf("trust_epoch high-water read failed: %v", err)
	}
	old, oldSHA, oldOK, err := guard.TrustEpochHighWater(snap.domain.RootKeyType)
	if err != nil {
		return fmt.Errorf("trust_epoch high-water read failed: %v", err)
	}
	if oldOK && (!ok || old > hw) {
		hw, hwSHA, ok = old, oldSHA, true
	}
	if ok {
		if snap.trustEpoch < hw {
			return fmt.Errorf("trust_epoch %d is below the ledgered high-water mark %d — ROLLBACK refused", snap.trustEpoch, hw)
		}
		if snap.trustEpoch == hw {
			if snap.payloadSHA256 != hwSHA {
				return fmt.Errorf("trust_epoch %d matches the high-water mark but the snapshot differs (%s != accepted %s) — FORK refused", snap.trustEpoch, snap.payloadSHA256, hwSHA)
			}
			return nil
		}
	}
	if !record {
		return nil
	}
	if err := guard.AcceptTrustEpoch(mark, snap.trustEpoch, snap.payloadSHA256); err != nil {
		return fmt.Errorf("trust_epoch %d acceptance could not be ledgered: %v", snap.trustEpoch, err)
	}
	return nil
}

func checkRevocation(roots TrustRoots, ownerKeyType, artifactKind string, payloadRaw json.RawMessage, step string) *Error {
	snap := roots.Revocation.lookup(ownerKeyType)
	if snap == nil {
		return fail(ReasonRevocationStatusUnavailable, step, "%s evidence cannot be revocation-checked: no %s revocation snapshot loaded (tier unavailable)", artifactKind, ownerKeyType)
	}
	if snap.err != nil {
		return fail(ReasonRevocationStatusUnavailable, step, "%s evidence cannot be revocation-checked: %s snapshot absent: %v (tier unavailable)", artifactKind, ownerKeyType, snap.err)
	}
	canonical, err := canonicaljson.CanonicalizeV1(payloadRaw)
	if err != nil {

		return fail(ReasonRevocationStatusUnavailable, step, "%s payload cannot be canonicalized for the revocation check: %v", artifactKind, err)
	}
	digest := sigenvelope.SHA256Prefixed(canonical)
	if snap.revoked[revokedKey(artifactKind, digest)] {
		return fail(ReasonTrustPayloadRevoked, step, "%s payload %s is revoked by the %s snapshot (trust_epoch %d)", artifactKind, digest, ownerKeyType, snap.trustEpoch)
	}
	return nil
}

func CheckReleaseRevocation(roots TrustRoots, artifactKind string, payload json.RawMessage) error {
	if err := checkRevocation(roots, keyTypePlatformRelease, artifactKind, payload, "release-revocation"); err != nil {
		return err
	}
	return nil
}

type PlatformReleaseStatusInfo struct {
	Source     string
	SignerKey  string
	TrustEpoch int64
}

func platformReleaseDomain() RevocationDomain {
	for _, d := range revocationDomains {
		if d.RootKeyType == keyTypePlatformRelease {
			return d
		}
	}
	panic("packagefmt: platform_release revocation domain missing")
}

func sameRootEnvelope(a, b *sigenvelope.PublicKeyEnvelope) bool {
	if a == nil || b == nil || a.KeyID != b.KeyID || len(a.Keys) != len(b.Keys) {
		return false
	}
	for _, k := range a.Keys {
		if m, ok := b.FindPublicKey(k.Alg); !ok || m != k {
			return false
		}
	}
	return true
}

func listContainsRoot(list *rootlist.List, env *sigenvelope.PublicKeyEnvelope) bool {
	if list == nil || env == nil {
		return false
	}
	for _, r := range list.Roots() {
		if sameRootEnvelope(r.Env, env) {
			return true
		}
	}
	return false
}

func (s *RevocationStatusSet) BindPlatformReleaseAt(list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, statusAt time.Time) *RevocationStatusSet {
	if s == nil {
		return nil
	}
	snap := s.lookup(keyTypePlatformRelease)
	if snap == nil || snap.err != nil {
		return s
	}
	absent := func(format string, args ...any) *RevocationStatusSet {
		byRoot := make(map[string]*rootSnapshot, len(s.byRoot))
		for k, v := range s.byRoot {
			byRoot[k] = v
		}
		byRoot[keyTypePlatformRelease] = &rootSnapshot{
			domain: snap.domain,
			err:    fmt.Errorf(format, args...),
		}
		return &RevocationStatusSet{byRoot: byRoot}
	}
	if snap.signer == nil {
		return absent("platform_release status snapshot has no authenticated signer")
	}
	if pinned != nil {
		if !sameRootEnvelope(snap.signer, pinned) {
			return absent("status signer %s does not match pinned %s root %s", snap.signer.KeyID, keyTypePlatformRelease, pinned.KeyID)
		}
		if err := ValidatePlatformReleaseRootAt(pinned, statusAt); err != nil {
			return absent("pinned status signer %s does not cover status time %s: %v", pinned.KeyID, statusAt.UTC().Format(time.RFC3339), err)
		}
		if err := ValidatePlatformReleaseRootAt(snap.signer, statusAt); err != nil {
			return absent("status signer %s does not cover status time %s: %v", snap.signer.KeyID, statusAt.UTC().Format(time.RFC3339), err)
		}
		return s
	}
	if list == nil {
		list = ShippedPlatformReleaseRoots()
	}
	for _, r := range list.Roots() {
		if !sameRootEnvelope(r.Env, snap.signer) {
			continue
		}
		if !r.Covers(statusAt) {
			return absent("status signer %s does not cover status time %s (retired or outside validity window)", snap.signer.KeyID, statusAt.UTC().Format(time.RFC3339))
		}
		if err := sigenvelope.ValidWindow(snap.signer, statusAt); err != nil {
			return absent("status signer %s does not cover status time %s: %v", snap.signer.KeyID, statusAt.UTC().Format(time.RFC3339), err)
		}
		return s
	}
	return absent("status signer %s is not in the active %s root list", snap.signer.KeyID, keyTypePlatformRelease)
}

func LoadPlatformReleaseStatusAt(trustDir string, list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, statusAt time.Time) (TrustRoots, PlatformReleaseStatusInfo, error) {
	d := platformReleaseDomain()
	var (
		raw    []byte
		source string
		err    error
	)
	if trustDir == "" {
		source = "shipped"
		if pinned != nil && !listContainsRoot(ShippedPlatformReleaseRoots(), pinned) {
			return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
				ReasonRevocationStatusUnavailable,
				"release-status",
				"status file %s not read (no -trust-dir given), and pinned %s root %q is not in this build's shipped list",
				d.FileName, d.RootKeyType, pinned.KeyID,
			)
		}
		raw = shippedSnapshot(d.FileName)
		if len(raw) == 0 {
			return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
				ReasonRevocationStatusUnavailable,
				"release-status",
				"shipped status file %s is unavailable in this build",
				d.FileName,
			)
		}
	} else {
		source = "trust-dir"
		raw, err = atomicfile.ReadFile(filepath.Join(trustDir, d.FileName))
		if err != nil {
			return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
				ReasonRevocationStatusUnavailable,
				"release-status",
				"status file %s in %s unavailable: %v",
				d.FileName, trustDir, err,
			)
		}
	}

	var signerEnv *sigenvelope.PublicKeyEnvelope
	if pinned != nil {
		if err := ValidatePlatformReleaseRootShape(pinned); err != nil {
			return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
				ReasonRevocationStatusUnavailable,
				"release-status",
				"status signer root invalid: %v",
				err,
			)
		}
		if err := sigenvelope.ValidWindow(pinned, statusAt); err != nil {
			return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
				ReasonRevocationStatusUnavailable,
				"release-status",
				"pinned status signer %s does not cover status time %s: %v",
				pinned.KeyID, statusAt.UTC().Format(time.RFC3339), err,
			)
		}
		signerEnv = pinned
	} else {
		if list == nil {
			list = ShippedPlatformReleaseRoots()
		}
		statusRoot, ok := list.Signer(raw)
		if !ok {
			return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
				ReasonRevocationStatusUnavailable,
				"release-status",
				"status file %s is not signed by any listed %s root",
				d.FileName, d.RootKeyType,
			)
		}
		if !statusRoot.Covers(statusAt) {
			return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
				ReasonRevocationStatusUnavailable,
				"release-status",
				"status signer %s does not cover status time %s (retired or outside validity window)",
				statusRoot.Env.KeyID, statusAt.UTC().Format(time.RFC3339),
			)
		}
		signerEnv = statusRoot.Env
	}

	snap, err := parseRootSnapshotAt(raw, d, signerEnv, statusAt)
	if err != nil {
		return TrustRoots{}, PlatformReleaseStatusInfo{}, fail(
			ReasonRevocationStatusUnavailable,
			"release-status",
			"status file %s (%s): %v",
			d.FileName, source, err,
		)
	}
	roots := TrustRoots{
		PlatformRelease: signerEnv,
		Revocation: &RevocationStatusSet{
			byRoot: map[string]*rootSnapshot{keyTypePlatformRelease: snap},
		},
	}
	info := PlatformReleaseStatusInfo{
		Source:     source,
		SignerKey:  signerEnv.KeyID,
		TrustEpoch: snap.trustEpoch,
	}
	return roots, info, nil
}

func ReleaseTrustRoots(trustDir string, root *sigenvelope.PublicKeyEnvelope) TrustRoots {
	roots := TrustRoots{PlatformRelease: root}
	if trustDir == "" {
		roots.Revocation = ShippedRevocationStatus(roots)
		return roots
	}
	roots.Revocation = LoadRevocationStatus(trustDir, roots, nil)
	return roots
}
