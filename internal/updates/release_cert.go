package updates

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

const (
	ArtifactKindReleaseSignerCert = packagefmt.ArtifactKindReleaseSignerCert

	KeyTypeReleaseSigner = packagefmt.KeyTypeReleaseSigner

	PurposeRelease               = "release"
	PurposeReleaseEvidenceBundle = "release.evidence_bundle"
	PurposePluginCatalog         = "plugin.catalog"
	PurposePluginPlatformRelease = "plugin.platform_release"
)

var validCertPurposes = []string{
	PurposeRelease,
	PurposeReleaseEvidenceBundle,
	PurposePluginCatalog,
	PurposePluginPlatformRelease,
}

type ReleaseSigBundle struct {
	Certificate json.RawMessage `json:"certificate"`
	Signature   json.RawMessage `json:"signature"`
}

type ReleaseSignerCertificate struct {
	Signer    json.RawMessage `json:"signer"`
	NotBefore string          `json:"not_before"`
	NotAfter  string          `json:"not_after"`
	Purposes  []string        `json:"purposes"`
}

type VerifyResult struct {
	Delegated        bool
	SignerKeyID      string
	IssuerKeyID      string
	StatusSource     string
	StatusSignerKey  string
	StatusTrustEpoch int64
}

type verifiedAuth struct {
	PayloadRaw  json.RawMessage
	Payload     releaseArchivePayload
	CertRaw     json.RawMessage
	Delegated   bool
	SignerKeyID string
	IssuerKeyID string
}

func ReleaseSigAssetName(assetName string) string { return assetName + ".release.sig" }

func MarshalSignerCertPayload(signerRaw []byte, notBefore, notAfter string, purposes []string) ([]byte, error) {
	signer, err := decodeReleaseSignerKey(signerRaw)
	if err != nil {
		return nil, fmt.Errorf("signer key envelope: %w", err)
	}
	if _, _, err := validateCertWindow(notBefore, notAfter, &signer); err != nil {
		return nil, err
	}
	if err := validateCertPurposes(purposes); err != nil {
		return nil, err
	}
	canonicalSigner, err := canonicaljson.CanonicalizeV1(signerRaw)
	if err != nil {
		return nil, fmt.Errorf("canonicalize signer envelope: %w", err)
	}
	out, err := json.MarshalIndent(ReleaseSignerCertificate{
		Signer:    json.RawMessage(canonicalSigner),
		NotBefore: notBefore,
		NotAfter:  notAfter,
		Purposes:  slices.Clone(purposes),
	}, "", "  ")
	if err != nil {
		return nil, err
	}
	return out, nil
}

func MarshalReleaseSigBundle(certEnvelope, sigEnvelope []byte) ([]byte, error) {
	var certEnv sigenvelope.Envelope
	if err := sigenvelope.Decode(certEnvelope, &certEnv); err != nil {
		return nil, fmt.Errorf("certificate envelope: %w", err)
	}
	if certEnv.ArtifactKind != ArtifactKindReleaseSignerCert {
		return nil, fmt.Errorf("certificate envelope artifact_kind is %q, want %q", certEnv.ArtifactKind, ArtifactKindReleaseSignerCert)
	}
	var sigEnv sigenvelope.Envelope
	if err := sigenvelope.Decode(sigEnvelope, &sigEnv); err != nil {
		return nil, fmt.Errorf("signature envelope: %w", err)
	}
	if _, err := purposeForArtifactKind(sigEnv.ArtifactKind); err != nil {
		return nil, fmt.Errorf("signature envelope: %w", err)
	}
	canonCert, err := canonicaljson.CanonicalizeV1(certEnvelope)
	if err != nil {
		return nil, fmt.Errorf("canonicalize certificate envelope: %w", err)
	}
	canonSig, err := canonicaljson.CanonicalizeV1(sigEnvelope)
	if err != nil {
		return nil, fmt.Errorf("canonicalize signature envelope: %w", err)
	}
	return json.MarshalIndent(ReleaseSigBundle{
		Certificate: json.RawMessage(canonCert),
		Signature:   json.RawMessage(canonSig),
	}, "", "  ")
}

func isReleaseSigBundle(raw []byte) bool {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || len(top) == 0 {
		return false
	}
	if _, hasKind := top["artifact_kind"]; hasKind {
		return false
	}
	_, hasCert := top["certificate"]
	_, hasSig := top["signature"]
	return hasCert || hasSig
}

func purposeForArtifactKind(kind string) (string, error) {
	switch kind {
	case ArtifactKindRelease:
		return PurposeRelease, nil
	case ArtifactKindEvidence:
		return PurposeReleaseEvidenceBundle, nil
	default:
		return "", fmt.Errorf("artifact kind %q does not accept a release signer certificate", kind)
	}
}

func validateCertPurposes(purposes []string) error {
	if len(purposes) == 0 {
		return errors.New("certificate purposes must not be empty")
	}
	seen := make(map[string]bool, len(purposes))
	for _, p := range purposes {
		if !slices.Contains(validCertPurposes, p) {
			return fmt.Errorf("certificate purpose %q is not in the closed purpose set", p)
		}
		if seen[p] {
			return fmt.Errorf("duplicate certificate purpose %q", p)
		}
		seen[p] = true
	}
	return nil
}

func decodeReleaseSignerKey(raw []byte) (sigenvelope.PublicKeyEnvelope, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return sigenvelope.PublicKeyEnvelope{}, errors.New("missing signer public key object")
	}
	var env sigenvelope.PublicKeyEnvelope
	if err := canonicaljson.DecodeStrict(raw, &env); err != nil {
		return sigenvelope.PublicKeyEnvelope{}, err
	}
	if err := sigenvelope.ValidatePublicKeyEnvelopeShape(&env, crypto.ProfileRoot); err != nil {
		return sigenvelope.PublicKeyEnvelope{}, err
	}
	if env.KeyType != KeyTypeReleaseSigner {
		return sigenvelope.PublicKeyEnvelope{}, fmt.Errorf("signer key_type %q is not %q", env.KeyType, KeyTypeReleaseSigner)
	}
	return env, nil
}

func validateCertWindow(notBefore, notAfter string, signer *sigenvelope.PublicKeyEnvelope) (time.Time, time.Time, error) {
	if notBefore == "" || notAfter == "" {
		return time.Time{}, time.Time{}, errors.New("certificate not_before and not_after are required")
	}
	nb, err := time.Parse(time.RFC3339, notBefore)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("certificate not_before invalid: %w", err)
	}
	na, err := time.Parse(time.RFC3339, notAfter)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("certificate not_after invalid: %w", err)
	}
	if !na.After(nb) {
		return time.Time{}, time.Time{}, fmt.Errorf("certificate not_after %s must be after not_before %s", notAfter, notBefore)
	}
	if signer.NotBefore == "" || signer.ExpiresAt == "" {
		return time.Time{}, time.Time{}, errors.New("signer key envelope must declare both not_before and expires_at")
	}
	signerNB, err := time.Parse(time.RFC3339, signer.NotBefore)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("signer not_before invalid: %w", err)
	}
	signerExp, err := time.Parse(time.RFC3339, signer.ExpiresAt)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("signer expires_at invalid: %w", err)
	}
	if nb.Before(signerNB) {
		return time.Time{}, time.Time{}, fmt.Errorf("certificate not_before %s precedes signer not_before %s", notBefore, signer.NotBefore)
	}
	if na.After(signerExp) {
		return time.Time{}, time.Time{}, fmt.Errorf("certificate not_after %s exceeds signer expires_at %s", notAfter, signer.ExpiresAt)
	}
	return nb.UTC(), na.UTC(), nil
}

func selectPlatformRootAt(envelopeBytes []byte, list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, certAt time.Time, layer string) (*sigenvelope.PublicKeyEnvelope, error) {
	if pinned != nil {
		if err := packagefmt.ValidatePlatformReleaseRootAt(pinned, certAt); err != nil {
			return nil, fmt.Errorf("%s: root refused: %w", layer, err)
		}
		return pinned, nil
	}
	if list == nil {
		list = packagefmt.ShippedPlatformReleaseRoots()
	}
	r, ok := list.Signer(envelopeBytes)
	if !ok {
		return nil, fmt.Errorf("%s: signer is not in the pinned platform_release root list", layer)
	}
	if err := packagefmt.ValidatePlatformReleaseRootShape(r.Env); err != nil {
		return nil, fmt.Errorf("%s: root refused: %w", layer, err)
	}
	if !r.Covers(certAt) {
		return nil, fmt.Errorf("%s: root %s does not cover %s (outside validity window or retired)", layer, r.Env.KeyID, certAt.UTC().Format(time.RFC3339))
	}
	return r.Env, nil
}

func verifyDelegatedAuth(kind string, sigBytes []byte, list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, certAt time.Time) (verifiedAuth, error) {
	wantPurpose, err := purposeForArtifactKind(kind)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("release signature wrapper: %w", err)
	}
	var bundle ReleaseSigBundle
	if err := canonicaljson.DecodeStrict(sigBytes, &bundle); errors.Is(err, canonicaljson.ErrTrailingContent) {
		return verifiedAuth{}, errors.New("release signature wrapper: trailing data after bundle object")
	} else if err != nil {
		return verifiedAuth{}, fmt.Errorf("release signature wrapper: must be closed {certificate, signature} object: %w", err)
	}
	if len(bytes.TrimSpace(bundle.Certificate)) == 0 || bytes.TrimSpace(bundle.Certificate)[0] != '{' {
		return verifiedAuth{}, errors.New("release signature wrapper: missing certificate envelope")
	}
	if len(bytes.TrimSpace(bundle.Signature)) == 0 || bytes.TrimSpace(bundle.Signature)[0] != '{' {
		return verifiedAuth{}, errors.New("release signature wrapper: missing signature envelope")
	}

	issuer, err := selectPlatformRootAt(bundle.Certificate, list, pinned, certAt, "certificate layer")
	if err != nil {
		return verifiedAuth{}, err
	}
	certRaw, err := sigenvelope.VerifyPayload(bundle.Certificate, issuer, ArtifactKindReleaseSignerCert, crypto.ProfileRoot)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("certificate layer: signature does not verify against platform root %s: %w", issuer.KeyID, err)
	}

	var cert ReleaseSignerCertificate
	if err := canonicaljson.DecodeStrict(certRaw, &cert); errors.Is(err, canonicaljson.ErrTrailingContent) {
		return verifiedAuth{}, errors.New("certificate layer: trailing data after certificate payload")
	} else if err != nil {
		return verifiedAuth{}, fmt.Errorf("certificate layer: payload must be closed {signer, not_before, not_after, purposes} object: %w", err)
	}
	signer, err := decodeReleaseSignerKey(cert.Signer)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("certificate layer: %w", err)
	}
	nb, na, err := validateCertWindow(cert.NotBefore, cert.NotAfter, &signer)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("certificate layer: %w", err)
	}
	atUTC := certAt.UTC()
	if err := sigenvelope.ValidWindow(&signer, atUTC); err != nil {
		return verifiedAuth{}, fmt.Errorf("certificate layer: delegate key %s outside validity window: %w", signer.KeyID, err)
	}
	if atUTC.Before(nb) || !atUTC.Before(na) {
		return verifiedAuth{}, fmt.Errorf("certificate layer: certificate window [%s, %s) does not cover %s", cert.NotBefore, cert.NotAfter, atUTC.Format(time.RFC3339))
	}
	if err := validateCertPurposes(cert.Purposes); err != nil {
		return verifiedAuth{}, fmt.Errorf("certificate layer: %w", err)
	}
	if !slices.Contains(cert.Purposes, wantPurpose) {
		return verifiedAuth{}, fmt.Errorf("certificate layer: certificate purposes %v do not authorize %q (requires %q)", cert.Purposes, kind, wantPurpose)
	}

	payloadRaw, payload, err := decodeSignedReleasePayload(kind, bundle.Signature, &signer)
	if err != nil {
		return verifiedAuth{}, fmt.Errorf("artifact signature layer: %w", err)
	}
	return verifiedAuth{
		PayloadRaw:  payloadRaw,
		Payload:     payload,
		CertRaw:     certRaw,
		Delegated:   true,
		SignerKeyID: signer.KeyID,
		IssuerKeyID: issuer.KeyID,
	}, nil
}

func verifyDirectAuth(kind string, sigBytes []byte, list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, certAt time.Time) (verifiedAuth, error) {
	issuer, err := selectPlatformRootAt(sigBytes, list, pinned, certAt, "release signature")
	if err != nil {
		return verifiedAuth{}, err
	}
	payloadRaw, payload, err := decodeSignedReleasePayload(kind, sigBytes, issuer)
	if err != nil {
		return verifiedAuth{}, err
	}
	return verifiedAuth{
		PayloadRaw:  payloadRaw,
		Payload:     payload,
		Delegated:   false,
		SignerKeyID: issuer.KeyID,
		IssuerKeyID: issuer.KeyID,
	}, nil
}

func verifyReleaseAuth(kind string, sigBytes []byte, list *rootlist.List, pinned *sigenvelope.PublicKeyEnvelope, certAt time.Time, requireDelegated bool) (verifiedAuth, error) {
	if requireDelegated || isReleaseSigBundle(sigBytes) {
		return verifyDelegatedAuth(kind, sigBytes, list, pinned, certAt)
	}
	return verifyDirectAuth(kind, sigBytes, list, pinned, certAt)
}

func checkAuthRevocation(revRoots packagefmt.TrustRoots, kind string, auth verifiedAuth) error {
	if auth.Delegated {
		if err := packagefmt.CheckReleaseRevocation(revRoots, ArtifactKindReleaseSignerCert, auth.CertRaw); err != nil {
			return err
		}
	}
	return packagefmt.CheckReleaseRevocation(revRoots, kind, auth.PayloadRaw)
}
