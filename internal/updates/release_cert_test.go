package updates

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	slh "github.com/trailofbits/go-slh-dsa/slh_dsa"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

type certTestRig struct {
	tStart time.Time
	tCert  time.Time
	tAct   time.Time
	tEnd   time.Time

	rootPrev          *testReleaseSigner
	rootNext          *testReleaseSigner
	wrongRoot         *testReleaseSigner
	delegate          *testReleaseSigner
	delegateWrongType *testReleaseSigner
	rootList          *rootlist.List
}

var sharedCertRigOnce struct {
	once sync.Once
	rig  *certTestRig
	err  error
}

func newSignerWithWindow(keyID, keyType string, nb, exp time.Time) (*testReleaseSigner, error) {
	ml, err := crypto.GenerateKeyPair()
	if err != nil {
		return nil, err
	}
	slhSkVal, slhPub, err := slh.SLHKeygen(slh.SlhDsaSha2_256s())
	if err != nil {
		return nil, err
	}
	slhPubB64 := base64.StdEncoding.EncodeToString(slhPub.Bytes())
	env := &sigenvelope.PublicKeyEnvelope{
		V: 1, Kind: "aiii.server_key.public", KeyID: keyID, KeyType: keyType, Profile: crypto.ProfileRoot,
		CreatedAt: nb.UTC().Format(time.RFC3339),
		NotBefore: nb.UTC().Format(time.RFC3339),
		ExpiresAt: exp.UTC().Format(time.RFC3339),
		Keys: []sigenvelope.PublicKeyMaterial{
			{Alg: crypto.SigAlg, PublicKeyB64: ml.PublicKeyB64(), PublicKeyFingerprint: sigenvelope.PublicKeyFingerprint(crypto.SigAlg, keyID, ml.PublicKeyB64())},
			{Alg: crypto.SLHAlg, PublicKeyB64: slhPubB64, PublicKeyFingerprint: sigenvelope.PublicKeyFingerprint(crypto.SLHAlg, keyID, slhPubB64)},
		},
	}
	return &testReleaseSigner{env: env, ml: ml, slhSk: &slhSkVal}, nil
}

func getCertTestRig(t *testing.T) *certTestRig {
	t.Helper()
	sharedCertRigOnce.once.Do(func() {
		r := &certTestRig{
			tStart: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			tCert:  time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
			tAct:   time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
			tEnd:   time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC),
		}
		var err error
		if r.rootPrev, err = newSignerWithWindow("aiii_platform_release_prev_k1", packagefmt.KeyTypePlatformRelease, r.tStart, r.tEnd); err != nil {
			sharedCertRigOnce.err = err
			return
		}
		if r.rootNext, err = newSignerWithWindow("aiii_platform_release_next_k2", packagefmt.KeyTypePlatformRelease, r.tAct, r.tEnd.Add(365*24*time.Hour)); err != nil {
			sharedCertRigOnce.err = err
			return
		}
		if r.wrongRoot, err = newSignerWithWindow("aiii_platform_release_rogue_k9", packagefmt.KeyTypePlatformRelease, r.tStart, r.tEnd); err != nil {
			sharedCertRigOnce.err = err
			return
		}
		if r.delegate, err = newSignerWithWindow("aiii_release_signer_2026_k1", KeyTypeReleaseSigner, r.tStart, r.tEnd); err != nil {
			sharedCertRigOnce.err = err
			return
		}
		if r.delegateWrongType, err = newSignerWithWindow("aiii_plugin_publisher_wrong_k1", "plugin_publisher", r.tStart, r.tEnd); err != nil {
			sharedCertRigOnce.err = err
			return
		}
		prevBytes, _ := json.Marshal(r.rootPrev.env)
		nextBytes, _ := json.Marshal(r.rootNext.env)
		endorsement := r.rootPrev.signPayloadAs(t, rootlist.ArtifactKindEndorsement, r.rootNext.env)
		r.rootList, err = rootlist.Parse(packagefmt.KeyTypePlatformRelease, []rootlist.Entry{
			{Envelope: prevBytes},
			{Envelope: nextBytes, Endorsement: endorsement},
		})
		if err != nil {
			sharedCertRigOnce.err = err
			return
		}
		sharedCertRigOnce.rig = r
	})
	if sharedCertRigOnce.err != nil {
		t.Fatalf("certTestRig init: %v", sharedCertRigOnce.err)
	}
	return sharedCertRigOnce.rig
}

func (r *certTestRig) signRawPayload(t *testing.T, s *testReleaseSigner, kind string, payload []byte) []byte {
	t.Helper()
	var anyObj any
	if err := json.Unmarshal(payload, &anyObj); err != nil {
		t.Fatalf("unmarshal payload for signing: %v", err)
	}
	return s.signPayloadAs(t, kind, anyObj)
}

func (r *certTestRig) issueCert(t *testing.T, issuer, delegate *testReleaseSigner, nb, na time.Time, purposes []string) (certEnv, certPayload []byte) {
	t.Helper()
	signerRaw, err := json.Marshal(delegate.env)
	if err != nil {
		t.Fatal(err)
	}
	certPayload, err = MarshalSignerCertPayload(signerRaw, nb.UTC().Format(time.RFC3339), na.UTC().Format(time.RFC3339), purposes)
	if err != nil {
		t.Fatalf("MarshalSignerCertPayload: %v", err)
	}
	certEnv = r.signRawPayload(t, issuer, ArtifactKindReleaseSignerCert, certPayload)
	return certEnv, certPayload
}

func (r *certTestRig) bundleFor(t *testing.T, certEnv []byte, delegate *testReleaseSigner, kind string, want ReleasePayload) (bundleBytes, sigEnv []byte) {
	t.Helper()
	sigEnv = delegate.signPayloadAs(t, kind, want)
	var err error
	bundleBytes, err = MarshalReleaseSigBundle(certEnv, sigEnv)
	if err != nil {
		t.Fatalf("MarshalReleaseSigBundle: %v", err)
	}
	return bundleBytes, sigEnv
}

func (r *certTestRig) writeStatus(t *testing.T, dir string, signer *testReleaseSigner, epoch int64, revoked []packagefmt.RevokedEntry) {
	t.Helper()
	if revoked == nil {
		revoked = []packagefmt.RevokedEntry{}
	}
	snap := signer.signPayloadAs(t, packagefmt.ArtifactKindRevocationStatus, map[string]any{
		"schema_version": 1,
		"trust_epoch":    epoch,
		"revoked":        revoked,
	})
	if err := os.WriteFile(filepath.Join(dir, "aiii_platform_release_status.json"), snap, 0o600); err != nil {
		t.Fatal(err)
	}
}

func canonicalDigestOfEnvelopePayload(t *testing.T, envBytes []byte) string {
	t.Helper()
	var env sigenvelope.Envelope
	if err := sigenvelope.Decode(envBytes, &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}
	canon, err := canonicaljson.CanonicalizeV1(env.Payload)
	if err != nil {
		t.Fatalf("canonicalize payload: %v", err)
	}
	return sigenvelope.SHA256Prefixed(canon)
}

func TestPredecessorDirectRootAdmitsDualSigAssetList(t *testing.T) {
	rig := getCertTestRig(t)
	archive := []byte("0.2.3 release bytes")
	want := ReleasePayload{
		ArchiveHash: ArchiveHash(archive), Version: "0.2.3",
		Platform: "linux", Arch: "amd64", SourceRev: "abc1234",
	}

	platSig := rig.rootPrev.signPayloadAs(t, ArtifactKindRelease, want)
	certEnv, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tAct, []string{PurposeRelease})
	relSig, _ := rig.bundleFor(t, certEnv, rig.delegate, ArtifactKindRelease, want)

	asset := AssetName("0.2.3", "linux", "amd64")
	release := &githubRelease{
		TagName: "v0.2.3",
		Assets: []githubAsset{
			{Name: asset, BrowserDownloadURL: "https://example.invalid/archive"},
			{Name: SigAssetName(asset), BrowserDownloadURL: "https://example.invalid/platform.sig"},
			{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: "https://example.invalid/release.sig"},
		},
	}

	aURL, sURL, err := findAssets(release, asset, SigAssetName(asset))
	if err != nil || aURL != "https://example.invalid/archive" || sURL != "https://example.invalid/platform.sig" {
		t.Fatalf("predecessor findAssets(%q, %q) = (%q, %q, %v)", asset, SigAssetName(asset), aURL, sURL, err)
	}
	trust := t.TempDir()
	rig.writeStatus(t, trust, rig.rootPrev, 1, nil)
	resPlat, err := VerifyRelease(platSig, archive, rig.rootList, nil, trust, want, rig.tCert, rig.tCert)
	if err != nil {
		t.Fatalf("direct-root .platform.sig refused: %v", err)
	}
	if resPlat.Delegated {
		t.Errorf("direct-root .platform.sig reported Delegated=true")
	}

	aURL2, sURL2, delegated, err := findReleaseAssets(release, asset)
	if err != nil || !delegated || aURL2 != "https://example.invalid/archive" || sURL2 != "https://example.invalid/release.sig" {
		t.Fatalf("0.2.3 findReleaseAssets = (%q, %q, delegated=%v, %v)", aURL2, sURL2, delegated, err)
	}
	resRel, err := VerifyRelease(relSig, archive, rig.rootList, nil, trust, want, rig.tCert, rig.tCert)
	if err != nil {
		t.Fatalf("delegated .release.sig refused: %v", err)
	}
	if !resRel.Delegated || resRel.SignerKeyID != rig.delegate.env.KeyID || resRel.IssuerKeyID != rig.rootPrev.env.KeyID {
		t.Errorf("unexpected VerifyResult: %+v", resRel)
	}
}

func TestPrepublishedSuccessorRolloverStraddlesActivationInstant(t *testing.T) {
	rig := getCertTestRig(t)
	archive := []byte("rollover artifact")
	want := ReleasePayload{
		ArchiveHash: ArchiveHash(archive), Version: "0.2.4",
		Platform: "linux", Arch: "amd64", SourceRev: "deadbeef01",
	}

	certPrev, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tEnd, []string{PurposeRelease, PurposeReleaseEvidenceBundle})
	relPrev, _ := rig.bundleFor(t, certPrev, rig.delegate, ArtifactKindRelease, want)

	certNext, _ := rig.issueCert(t, rig.rootNext, rig.delegate, rig.tStart, rig.tEnd, []string{PurposeRelease, PurposeReleaseEvidenceBundle})
	relNext, _ := rig.bundleFor(t, certNext, rig.delegate, ArtifactKindRelease, want)

	trustPrev := t.TempDir()
	rig.writeStatus(t, trustPrev, rig.rootPrev, 1, nil)
	trustNext := t.TempDir()
	rig.writeStatus(t, trustNext, rig.rootNext, 2, nil)

	before := rig.tAct.Add(-time.Second)
	atAct := rig.tAct

	if _, err := VerifyRelease(relPrev, archive, rig.rootList, nil, trustPrev, want, before, before); err != nil {
		t.Fatalf("before activation: predecessor cert should pass, got: %v", err)
	}
	if _, err := VerifyRelease(relNext, archive, rig.rootList, nil, trustPrev, want, before, before); err == nil || !strings.Contains(err.Error(), "certificate layer") {
		t.Fatalf("before activation: successor cert must be refused at certificate layer, got: %v", err)
	}
	if _, err := VerifyRelease(relNext, archive, rig.rootList, nil, trustNext, want, atAct, atAct); err != nil {
		t.Fatalf("at activation: successor cert should pass, got: %v", err)
	}
	if _, err := VerifyRelease(relPrev, archive, rig.rootList, nil, trustNext, want, atAct, atAct); err == nil || !strings.Contains(err.Error(), "certificate layer") {
		t.Fatalf("at activation: predecessor cert must be refused at certificate layer, got: %v", err)
	}

	resBefore, err := VerifyRelease(relPrev, archive, rig.rootList, nil, trustPrev, want, rig.tCert, before)
	if err != nil {
		t.Fatalf("statusAt=t-1s with predecessor status must pass: %v", err)
	}
	if resBefore.StatusSignerKey != rig.rootPrev.env.KeyID || resBefore.StatusTrustEpoch != 1 {
		t.Errorf("unexpected status metadata before activation: %+v", resBefore)
	}
	if _, err := VerifyRelease(relPrev, archive, rig.rootList, nil, trustNext, want, rig.tCert, before); err == nil {
		t.Fatal("statusAt=t-1s with successor status must be refused before activation")
	} else {
		var pe *packagefmt.Error
		if !errors.As(err, &pe) || pe.Reason != packagefmt.ReasonRevocationStatusUnavailable {
			t.Fatalf("expected REVOCATION_STATUS_UNAVAILABLE before activation, got: %v", err)
		}
	}

	resAt, err := VerifyRelease(relPrev, archive, rig.rootList, nil, trustNext, want, rig.tCert, atAct)
	if err != nil {
		t.Fatalf("statusAt=t with successor status covering predecessor cert must pass: %v", err)
	}
	if resAt.StatusSignerKey != rig.rootNext.env.KeyID || resAt.StatusTrustEpoch != 2 || resAt.IssuerKeyID != rig.rootPrev.env.KeyID {
		t.Errorf("unexpected status metadata at activation: %+v", resAt)
	}
	if _, err := VerifyRelease(relPrev, archive, rig.rootList, nil, trustPrev, want, rig.tCert, atAct); err == nil {
		t.Fatal("statusAt=t with retired predecessor status must be refused")
	} else {
		var pe *packagefmt.Error
		if !errors.As(err, &pe) || pe.Reason != packagefmt.ReasonRevocationStatusUnavailable {
			t.Fatalf("expected REVOCATION_STATUS_UNAVAILABLE for retired status signer, got: %v", err)
		}
	}
}

func TestDelegatedCertPurposesClosedShapesAndEqualExpiry(t *testing.T) {
	rig := getCertTestRig(t)
	archive := []byte("purpose-and-shape artifact")
	relWant := ReleasePayload{ArchiveHash: ArchiveHash(archive), Version: "0.2.4", Platform: "linux", Arch: "amd64", SourceRev: "rev1"}
	evWant := ReleasePayload{ArchiveHash: ArchiveHash(archive), Version: "0.2.4", Platform: EvidencePlatform, Arch: EvidenceArch, SourceRev: "rev1"}
	trust := t.TempDir()
	rig.writeStatus(t, trust, rig.rootPrev, 1, nil)

	certEq, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tEnd, []string{PurposeRelease})
	relEq, _ := rig.bundleFor(t, certEq, rig.delegate, ArtifactKindRelease, relWant)
	if _, err := VerifyRelease(relEq, archive, nil, rig.rootPrev.env, trust, relWant, rig.tEnd.Add(-time.Second), rig.tCert); err != nil {
		t.Fatalf("equal expiry endpoints should pass at not_after-1s: %v", err)
	}

	if _, err := VerifyRelease(relEq, archive, nil, rig.rootPrev.env, trust, relWant, rig.tEnd, rig.tCert); err == nil {
		t.Fatal("exact not_after must be refused (half-open window)")
	}

	certEvOnly, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tAct, []string{PurposeReleaseEvidenceBundle})
	evSigFromRelCert, _ := rig.bundleFor(t, certEq, rig.delegate, ArtifactKindEvidence, evWant)
	if _, err := VerifyEvidence(evSigFromRelCert, archive, rig.rootList, nil, trust, evWant, rig.tCert, rig.tCert); err == nil || !strings.Contains(err.Error(), "purposes") {
		t.Fatalf("release-only cert must be refused for evidence, got: %v", err)
	}
	relSigFromEvCert, _ := rig.bundleFor(t, certEvOnly, rig.delegate, ArtifactKindRelease, relWant)
	if _, err := VerifyRelease(relSigFromEvCert, archive, rig.rootList, nil, trust, relWant, rig.tCert, rig.tCert); err == nil || !strings.Contains(err.Error(), "purposes") {
		t.Fatalf("evidence-only cert must be refused for release, got: %v", err)
	}
	evGood, _ := rig.bundleFor(t, certEvOnly, rig.delegate, ArtifactKindEvidence, evWant)
	if _, err := VerifyEvidence(evGood, archive, rig.rootList, nil, trust, evWant, rig.tCert, rig.tCert); err != nil {
		t.Fatalf("evidence-only cert must pass VerifyEvidence: %v", err)
	}

	certPluginOnly, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tAct, []string{PurposePluginCatalog, PurposePluginPlatformRelease})
	relFromPlugin, _ := rig.bundleFor(t, certPluginOnly, rig.delegate, ArtifactKindRelease, relWant)
	if _, err := VerifyRelease(relFromPlugin, archive, rig.rootList, nil, trust, relWant, rig.tCert, rig.tCert); err == nil {
		t.Fatal("plugin-only cert must be refused for release")
	}

	var outerObj map[string]json.RawMessage
	_ = json.Unmarshal(relEq, &outerObj)
	outerObj["extra"] = json.RawMessage(`"nope"`)
	outerExtra, _ := json.Marshal(outerObj)
	if _, err := VerifyRelease(outerExtra, archive, rig.rootList, nil, trust, relWant, rig.tCert, rig.tCert); err == nil || !strings.Contains(err.Error(), "wrapper") {
		t.Fatalf("unknown wrapper member must be refused, got: %v", err)
	}

	badCertEnv := rig.rootPrev.signPayloadAs(t, ArtifactKindReleaseSignerCert, map[string]any{
		"signer":     rig.delegate.env,
		"not_before": rig.tStart.Format(time.RFC3339),
		"not_after":  rig.tAct.Format(time.RFC3339),
		"purposes":   []string{PurposeRelease},
		"extra":      true,
	})
	badBundle, _ := rig.bundleFor(t, badCertEnv, rig.delegate, ArtifactKindRelease, relWant)
	if _, err := VerifyRelease(badBundle, archive, rig.rootList, nil, trust, relWant, rig.tCert, rig.tCert); err == nil || !strings.Contains(err.Error(), "certificate layer") {
		t.Fatalf("unknown certificate payload member must be refused, got: %v", err)
	}

	rogueCert, _ := rig.issueCert(t, rig.wrongRoot, rig.delegate, rig.tStart, rig.tAct, []string{PurposeRelease})
	rogueBundle, _ := rig.bundleFor(t, rogueCert, rig.delegate, ArtifactKindRelease, relWant)
	if _, err := VerifyRelease(rogueBundle, archive, rig.rootList, nil, trust, relWant, rig.tCert, rig.tCert); err == nil || !strings.Contains(err.Error(), "certificate layer") {
		t.Fatalf("rogue root cert must be refused, got: %v", err)
	}
	wrongTypeCert := rig.rootPrev.signPayloadAs(t, ArtifactKindReleaseSignerCert, map[string]any{
		"signer":     rig.delegateWrongType.env,
		"not_before": rig.tStart.Format(time.RFC3339),
		"not_after":  rig.tAct.Format(time.RFC3339),
		"purposes":   []string{PurposeRelease},
	})
	wrongTypeBundle, _ := rig.bundleFor(t, wrongTypeCert, rig.delegateWrongType, ArtifactKindRelease, relWant)
	if _, err := VerifyRelease(wrongTypeBundle, archive, rig.rootList, nil, trust, relWant, rig.tCert, rig.tCert); err == nil || !strings.Contains(err.Error(), KeyTypeReleaseSigner) {
		t.Fatalf("wrong delegate key_type must be refused, got: %v", err)
	}
}

func TestRevokedSignerCertRefusedForReleaseAndEvidence(t *testing.T) {
	rig := getCertTestRig(t)
	archive := []byte("revoked cert test artifact")
	relWant := ReleasePayload{ArchiveHash: ArchiveHash(archive), Version: "0.2.4", Platform: "linux", Arch: "amd64", SourceRev: "rev2"}
	evWant := ReleasePayload{ArchiveHash: ArchiveHash(archive), Version: "0.2.4", Platform: EvidencePlatform, Arch: EvidenceArch, SourceRev: "rev2"}

	certEnv, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tAct, []string{PurposeRelease, PurposeReleaseEvidenceBundle})
	relBundle, _ := rig.bundleFor(t, certEnv, rig.delegate, ArtifactKindRelease, relWant)
	evBundle, _ := rig.bundleFor(t, certEnv, rig.delegate, ArtifactKindEvidence, evWant)

	certDigest := canonicalDigestOfEnvelopePayload(t, certEnv)
	trustRevoked := t.TempDir()

	rig.writeStatus(t, trustRevoked, rig.rootNext, 3, []packagefmt.RevokedEntry{
		{ArtifactKind: ArtifactKindReleaseSignerCert, PayloadSHA256: certDigest},
	})

	for name, fn := range map[string]func() error{
		"release": func() error {
			_, err := VerifyRelease(relBundle, archive, rig.rootList, nil, trustRevoked, relWant, rig.tCert, rig.tAct)
			return err
		},
		"evidence": func() error {
			_, err := VerifyEvidence(evBundle, archive, rig.rootList, nil, trustRevoked, evWant, rig.tCert, rig.tAct)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			err := fn()
			var pe *packagefmt.Error
			if !errors.As(err, &pe) || pe.Reason != packagefmt.ReasonTrustPayloadRevoked {
				t.Fatalf("%s with revoked cert: want TRUST_PAYLOAD_REVOKED, got %v", name, err)
			}
		})
	}
}

func TestUpdaterConsumersDelegatedNoDowngradeAndLastLookRevocation(t *testing.T) {
	rig := getCertTestRig(t)
	hostPlatform, hostArch := hostTarget()
	archive := contractArchive(t, hostPlatform)
	ver := "9.9.9"
	want := ReleasePayload{
		ArchiveHash: ArchiveHash(archive), Version: ver,
		Platform: hostPlatform, Arch: hostArch, SourceRev: "h61live0",
	}

	certEnv, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tAct, []string{PurposeRelease})
	goodRelSig, _ := rig.bundleFor(t, certEnv, rig.delegate, ArtifactKindRelease, want)
	goodPlatSig := rig.rootPrev.signPayloadAs(t, ArtifactKindRelease, want)
	certDigest := canonicalDigestOfEnvelopePayload(t, certEnv)

	asset := AssetName(ver, hostPlatform, hostArch)

	t.Run("apply_delegated_pass", func(t *testing.T) {
		dir := t.TempDir()
		trustDir := filepath.Join(dir, "trust")
		_ = os.MkdirAll(trustDir, 0o700)
		rig.writeStatus(t, trustDir, rig.rootPrev, 1, nil)
		exe := filepath.Join(dir, "aii")
		writeFile(t, dir, "aii", "old binary")
		writeFile(t, dir, markerFile, "ok")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive":
				_, _ = w.Write(archive)
			case "/rel.sig":
				_, _ = w.Write(goodRelSig)
			case "/plat.sig":
				_, _ = w.Write(goodPlatSig)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		c := newTestChecker(rig.rootPrev.env, dir, &githubRelease{
			TagName: "v" + ver,
			Assets: []githubAsset{
				{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
				{Name: SigAssetName(asset), BrowserDownloadURL: srv.URL + "/plat.sig"},
				{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + "/rel.sig"},
			},
		})
		c.now = func() time.Time { return rig.tCert }
		c.platformRoots = func() *rootlist.List { return rig.rootList }
		c.state.setAvailable(ver)
		if err := c.applyTo(context.Background(), exe); err != nil {
			t.Fatalf("delegated Apply failed: %v", err)
		}
	})

	t.Run("apply_no_downgrade", func(t *testing.T) {
		dir := t.TempDir()
		trustDir := filepath.Join(dir, "trust")
		_ = os.MkdirAll(trustDir, 0o700)
		rig.writeStatus(t, trustDir, rig.rootPrev, 1, nil)
		exe := filepath.Join(dir, "aii")
		writeFile(t, dir, "aii", "old binary")
		writeFile(t, dir, markerFile, "ok")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive":
				_, _ = w.Write(archive)
			case "/rel.sig":
				_, _ = w.Write([]byte(`{"certificate":{},"signature":{}}`))
			case "/plat.sig":
				_, _ = w.Write(goodPlatSig)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		c := newTestChecker(rig.rootPrev.env, dir, &githubRelease{
			TagName: "v" + ver,
			Assets: []githubAsset{
				{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
				{Name: SigAssetName(asset), BrowserDownloadURL: srv.URL + "/plat.sig"},
				{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + "/rel.sig"},
			},
		})
		c.now = func() time.Time { return rig.tCert }
		c.platformRoots = func() *rootlist.List { return rig.rootList }
		c.state.setAvailable(ver)
		if err := c.applyTo(context.Background(), exe); err == nil {
			t.Fatal("invalid .release.sig beside valid .platform.sig must not downgrade to .platform.sig")
		}
		assertApplyFile(t, exe, "old binary")
	})

	t.Run("apply_last_look_revoked_cert", func(t *testing.T) {
		dir := t.TempDir()
		trustDir := filepath.Join(dir, "trust")
		_ = os.MkdirAll(trustDir, 0o700)
		rig.writeStatus(t, trustDir, rig.rootPrev, 1, nil)
		exe := filepath.Join(dir, "aii")
		writeFile(t, dir, "aii", "old binary")
		writeFile(t, dir, markerFile, "ok")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive":
				_, _ = w.Write(archive)
			case "/rel.sig":
				_, _ = w.Write(goodRelSig)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		c := newTestChecker(rig.rootPrev.env, dir, &githubRelease{
			TagName: "v" + ver,
			Assets: []githubAsset{
				{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
				{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + "/rel.sig"},
			},
		})
		c.now = func() time.Time { return rig.tCert }
		c.platformRoots = func() *rootlist.List { return rig.rootList }
		c.afterVerified = func() {
			rig.writeStatus(t, trustDir, rig.rootPrev, 2, []packagefmt.RevokedEntry{
				{ArtifactKind: ArtifactKindReleaseSignerCert, PayloadSHA256: certDigest},
			})
		}
		c.state.setAvailable(ver)
		err := c.applyTo(context.Background(), exe)
		var pe *packagefmt.Error
		if !errors.As(err, &pe) || pe.Reason != packagefmt.ReasonTrustPayloadRevoked {
			t.Fatalf("last-look with revoked cert: want TRUST_PAYLOAD_REVOKED, got %v", err)
		}
		assertApplyFile(t, exe, "old binary")
	})

	t.Run("prepare_package_cached_recheck_revoked_cert", func(t *testing.T) {
		dir := t.TempDir()
		trustDir := filepath.Join(dir, "trust")
		_ = os.MkdirAll(trustDir, 0o700)
		rig.writeStatus(t, trustDir, rig.rootPrev, 1, nil)

		pkgBytes := []byte("fake deb bytes")
		pkgName := PackageAssetName(ver, hostArch)
		pkgWant := ReleasePayload{
			ArchiveHash: ArchiveHash(pkgBytes), Version: ver,
			Platform: "linux", Arch: hostArch, SourceRev: "h61deb0",
		}
		pkgRelSig, _ := rig.bundleFor(t, certEnv, rig.delegate, ArtifactKindRelease, pkgWant)
		pkgPlatSig := rig.rootPrev.signPayloadAs(t, ArtifactKindRelease, pkgWant)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/pkg":
				_, _ = w.Write(pkgBytes)
			case "/pkg.rel.sig":
				_, _ = w.Write(pkgRelSig)
			case "/pkg.plat.sig":
				_, _ = w.Write(pkgPlatSig)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		c := newTestChecker(rig.rootPrev.env, dir, &githubRelease{
			TagName: "v" + ver,
			Assets: []githubAsset{
				{Name: pkgName, BrowserDownloadURL: srv.URL + "/pkg"},
				{Name: SigAssetName(pkgName), BrowserDownloadURL: srv.URL + "/pkg.plat.sig"},
				{Name: ReleaseSigAssetName(pkgName), BrowserDownloadURL: srv.URL + "/pkg.rel.sig"},
			},
		})
		c.now = func() time.Time { return rig.tCert }
		c.platformRoots = func() *rootlist.List { return rig.rootList }
		exe := filepath.Join(dir, "usr", "bin", "aii")
		listFile := filepath.Join(dir, "aii-os.list")
		writeFile(t, dir, "aii-os.list", exe+"\n")
		c.pkgListPath, c.pkgExe = listFile, exe
		c.state.setAvailable(ver)

		c.preparePackage(context.Background(), ver)
		snap := c.state.Snapshot("1.0.0").Package
		if snap.Path == "" || snap.Refusal != "" {
			t.Fatalf("expected verified cached package, got %+v", snap)
		}
		if _, err := os.Stat(ReleaseSigAssetName(snap.Path)); err != nil {
			t.Fatalf("expected cached .release.sig beside package: %v", err)
		}

		if err := os.WriteFile(SigAssetName(snap.Path), pkgPlatSig, 0o644); err != nil {
			t.Fatal(err)
		}

		rig.writeStatus(t, trustDir, rig.rootPrev, 2, []packagefmt.RevokedEntry{
			{ArtifactKind: ArtifactKindReleaseSignerCert, PayloadSHA256: certDigest},
		})
		c.preparePackage(context.Background(), ver)
		snap2 := c.state.Snapshot("1.0.0").Package
		if snap2.Path != "" || !strings.Contains(snap2.Refusal, "REVOKED") {
			t.Fatalf("cached .deb with revoked cert must be refused (no downgrade), got %+v", snap2)
		}
	})

	t.Run("look_at_own_release_revoked_cert", func(t *testing.T) {
		dir := t.TempDir()
		trustDir := filepath.Join(dir, "trust")
		_ = os.MkdirAll(trustDir, 0o700)
		rig.writeStatus(t, trustDir, rig.rootPrev, 2, []packagefmt.RevokedEntry{
			{ArtifactKind: ArtifactKindReleaseSignerCert, PayloadSHA256: certDigest},
		})

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rel.sig" {
				_, _ = w.Write(goodRelSig)
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)

		c := newTestChecker(rig.rootPrev.env, dir, nil)
		c.currentVer = func() string { return ver }
		c.now = func() time.Time { return rig.tCert }
		c.platformRoots = func() *rootlist.List { return rig.rootList }
		c.ownRelease = func(context.Context) (*githubRelease, error) {
			return &githubRelease{
				TagName: "v" + ver,
				Assets: []githubAsset{
					{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
					{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + "/rel.sig"},
				},
			}, nil
		}
		c.lookAtOwnRelease(context.Background())
		if snap := c.state.Snapshot(ver); !snap.RunningWithdrawn {
			t.Fatalf("expected RunningWithdrawn=true when own release cert is revoked, got %+v", snap)
		}
	})

	t.Run("complete_install_delegated_and_no_downgrade", func(t *testing.T) {
		besideNames := installedBeside(hostPlatform)
		if len(besideNames) == 0 {
			t.Skip("host platform installs no companion files beside aii")
		}
		binBytes, _, err := extractBinary(archive)
		if err != nil {
			t.Fatalf("extractBinary: %v", err)
		}
		for _, tc := range []struct {
			name     string
			relSig   []byte
			wantFail bool
		}{
			{"valid_delegated", goodRelSig, false},
			{"invalid_delegated_no_downgrade", []byte(`{"certificate":{},"signature":{}}`), true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				dir := t.TempDir()
				trustDir := filepath.Join(dir, "trust")
				_ = os.MkdirAll(trustDir, 0o700)
				rig.writeStatus(t, trustDir, rig.rootPrev, 1, nil)
				exe := filepath.Join(dir, "aii")
				if err := os.WriteFile(exe, binBytes, 0o755); err != nil {
					t.Fatal(err)
				}
				tgt := targetForTest(t, exe)
				noteRaw, _ := json.Marshal(incompleteInstall{NewSHA256: sha256hex(binBytes), At: rig.tCert})
				if err := os.WriteFile(tgt.incomplete, noteRaw, 0o644); err != nil {
					t.Fatal(err)
				}

				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/archive":
						_, _ = w.Write(archive)
					case "/rel.sig":
						_, _ = w.Write(tc.relSig)
					case "/plat.sig":
						_, _ = w.Write(goodPlatSig)
					default:
						http.NotFound(w, r)
					}
				}))
				t.Cleanup(srv.Close)

				c := newTestChecker(rig.rootPrev.env, dir, nil)
				c.currentVer = func() string { return ver }
				c.now = func() time.Time { return rig.tCert }
				c.platformRoots = func() *rootlist.List { return rig.rootList }
				c.ownRelease = func(context.Context) (*githubRelease, error) {
					return &githubRelease{
						TagName: "v" + ver,
						Assets: []githubAsset{
							{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
							{Name: SigAssetName(asset), BrowserDownloadURL: srv.URL + "/plat.sig"},
							{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + "/rel.sig"},
						},
					}, nil
				}
				err := c.completeInstall(context.Background(), exe)
				if tc.wantFail {
					if err == nil {
						t.Fatal("completeInstall must refuse invalid .release.sig without downgrading")
					}
					return
				}
				if err != nil {
					t.Fatalf("completeInstall with valid .release.sig failed: %v", err)
				}
				if _, statErr := os.Stat(filepath.Join(dir, besideNames[0])); statErr != nil {
					t.Fatalf("expected companion file %s to be installed: %v", besideNames[0], statErr)
				}
			})
		}
	})
}

type recordingEpochGuard struct {
	marks map[string]struct {
		epoch  int64
		digest string
	}
}

func newRecordingEpochGuard() *recordingEpochGuard {
	return &recordingEpochGuard{marks: map[string]struct {
		epoch  int64
		digest string
	}{}}
}

func (g *recordingEpochGuard) TrustEpochHighWater(mark string) (int64, string, bool, error) {
	v, ok := g.marks[mark]
	return v.epoch, v.digest, ok, nil
}

func (g *recordingEpochGuard) AcceptTrustEpoch(mark string, epoch int64, payloadSHA256 string) error {
	g.marks[mark] = struct {
		epoch  int64
		digest string
	}{epoch: epoch, digest: payloadSHA256}
	return nil
}

func TestH61HeldTrustSetStraddlesSignerRetirementAndPreservesEpochGuard(t *testing.T) {
	rig := getCertTestRig(t)
	platform, arch := packagefmt.HostPlatform(), hostArchForTest()
	const ver = "9.9.9"
	asset := AssetName(ver, platform, arch)
	archive := releaseArchive(t, []byte("new-h61-held-set-binary"))
	payload := ReleasePayload{
		ArchiveHash: sha256hex(archive), Version: ver, Platform: platform, Arch: arch, SourceRev: "h61r1",
	}

	certPrev, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tEnd, []string{PurposeRelease})
	relSigPrev, sigEnvPrev := rig.bundleFor(t, certPrev, rig.delegate, artifactKindReleaseSig, payload)
	certNext, _ := rig.issueCert(t, rig.rootNext, rig.delegate, rig.tAct, rig.tEnd, []string{PurposeRelease})
	relSigNext, _ := rig.bundleFor(t, certNext, rig.delegate, artifactKindReleaseSig, payload)
	sigDigestPrev := canonicalDigestOfEnvelopePayload(t, sigEnvPrev)

	statusDir := t.TempDir()
	rig.writeStatus(t, statusDir, rig.rootPrev, 2, nil)
	guard := newRecordingEpochGuard()
	heldPrev := packagefmt.LoadRevocationStatus(statusDir, packagefmt.TrustRoots{PlatformRelease: rig.rootPrev.env}, guard)
	if ep, ok := heldPrev.Epoch(packagefmt.KeyTypePlatformRelease); !ok || ep != 2 {
		t.Fatalf("expected guarded held status set at epoch 2, got ok=%v ep=%d", ok, ep)
	}

	serveRelease := func(t *testing.T, relSig []byte) *httptest.Server {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/archive":
				_, _ = w.Write(archive)
			case "/rel.sig":
				_, _ = w.Write(relSig)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}

	makeChecker := func(t *testing.T, srv *httptest.Server, clock *time.Time, useList bool) (*Checker, string) {
		t.Helper()
		dir := t.TempDir()
		exe := filepath.Join(dir, "aii")
		writeFile(t, dir, "aii", "old binary")

		rig.writeStatus(t, dir, rig.rootPrev, 1, nil)
		c := newTestChecker(rig.rootPrev.env, dir, &githubRelease{
			TagName: "v" + ver,
			Assets: []githubAsset{
				{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
				{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + "/rel.sig"},
			},
		})
		c.now = func() time.Time { return *clock }
		if useList {
			c.platformRoots = func() *rootlist.List { return rig.rootList }
		}
		c.state.setAvailable(ver)
		return c, exe
	}

	t.Run("before_retirement_accepts_honors_revocation_and_epoch_guard", func(t *testing.T) {
		srv := serveRelease(t, relSigPrev)
		now := rig.tAct.Add(-time.Minute)

		c1, exe1 := makeChecker(t, srv, &now, true)
		c1.SetTrustSet(func() *packagefmt.RevocationStatusSet { return heldPrev })
		if err := c1.applyTo(context.Background(), exe1); err != nil {
			t.Fatalf("expected held set valid before retirement to allow apply: %v", err)
		}

		revDir := t.TempDir()
		rig.writeStatus(t, revDir, rig.rootPrev, 3, []packagefmt.RevokedEntry{
			{ArtifactKind: artifactKindReleaseSig, PayloadSHA256: sigDigestPrev},
		})
		heldRevoked := packagefmt.LoadRevocationStatus(revDir, packagefmt.TrustRoots{PlatformRelease: rig.rootPrev.env}, guard)
		c2, exe2 := makeChecker(t, srv, &now, true)
		c2.SetTrustSet(func() *packagefmt.RevocationStatusSet { return heldRevoked })
		err := c2.applyTo(context.Background(), exe2)
		var perr *packagefmt.Error
		if !errors.As(err, &perr) || perr.Reason != packagefmt.ReasonTrustPayloadRevoked {
			t.Fatalf("expected ReasonTrustPayloadRevoked from held set, got: %v", err)
		}

		staleDir := t.TempDir()
		rig.writeStatus(t, staleDir, rig.rootPrev, 1, nil)
		heldRolledBack := packagefmt.LoadRevocationStatus(staleDir, packagefmt.TrustRoots{PlatformRelease: rig.rootPrev.env}, guard)
		c3, exe3 := makeChecker(t, srv, &now, true)
		c3.SetTrustSet(func() *packagefmt.RevocationStatusSet { return heldRolledBack })
		err = c3.applyTo(context.Background(), exe3)
		if !errors.As(err, &perr) || perr.Reason != packagefmt.ReasonRevocationStatusUnavailable {
			t.Fatalf("expected ReasonRevocationStatusUnavailable for epoch-guard rollback, got: %v", err)
		}
	})

	t.Run("after_retirement_refuses_same_held_set", func(t *testing.T) {
		srv := serveRelease(t, relSigNext)
		now := rig.tAct
		c, exe := makeChecker(t, srv, &now, true)
		c.SetTrustSet(func() *packagefmt.RevocationStatusSet { return heldPrev })
		err := c.applyTo(context.Background(), exe)
		var perr *packagefmt.Error
		if !errors.As(err, &perr) || perr.Reason != packagefmt.ReasonRevocationStatusUnavailable {
			t.Fatalf("retired held status signer must fail closed with ReasonRevocationStatusUnavailable, got: %v", err)
		}
		assertApplyFile(t, exe, "old binary")
	})

	t.Run("last_look_straddles_retirement_with_same_held_set", func(t *testing.T) {
		srv := serveRelease(t, relSigPrev)
		now := rig.tAct.Add(-time.Minute)
		c, exe := makeChecker(t, srv, &now, true)
		c.SetTrustSet(func() *packagefmt.RevocationStatusSet { return heldPrev })
		c.afterVerified = func() { now = rig.tAct }
		err := c.applyTo(context.Background(), exe)
		var perr *packagefmt.Error
		if err == nil || !strings.Contains(err.Error(), "at the last look") ||
			!errors.As(err, &perr) || perr.Reason != packagefmt.ReasonRevocationStatusUnavailable {
			t.Fatalf("last look straddling status-signer retirement must fail closed at the last look, got: %v", err)
		}
		assertApplyFile(t, exe, "old binary")
	})

	t.Run("pinned_root_last_look_straddles_expiry_with_same_held_set", func(t *testing.T) {
		srv := serveRelease(t, relSigPrev)
		now := rig.tEnd.Add(-time.Minute)
		c, exe := makeChecker(t, srv, &now, false)
		c.SetTrustSet(func() *packagefmt.RevocationStatusSet { return heldPrev })
		c.afterVerified = func() { now = rig.tEnd }
		err := c.applyTo(context.Background(), exe)
		var perr *packagefmt.Error
		if err == nil || !strings.Contains(err.Error(), "at the last look") ||
			!errors.As(err, &perr) || perr.Reason != packagefmt.ReasonRevocationStatusUnavailable {
			t.Fatalf("pinned-root last look straddling signer expiry must fail closed, got: %v", err)
		}
		assertApplyFile(t, exe, "old binary")
	})
}

func TestH61WarmCachedDebConsultsHeldReleaseMetadataBeforeAdmitting(t *testing.T) {
	rig := getCertTestRig(t)
	_, arch := hostTarget()
	const ver = "9.9.9"
	pkgName := PackageAssetName(ver, arch)
	pkgBytes := []byte("h61-cached-deb-bytes")
	payload := ReleasePayload{
		ArchiveHash: sha256hex(pkgBytes), Version: ver, Platform: "linux", Arch: arch, SourceRev: "h61r2",
	}
	directSig := rig.rootPrev.signPayloadAs(t, artifactKindReleaseSig, payload)
	certPrev, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tEnd, []string{PurposeRelease})
	goodDelegatedSig, _ := rig.bundleFor(t, certPrev, rig.delegate, artifactKindReleaseSig, payload)
	badDelegatedSig := []byte(`{"v":1,"bad":"delegated"}`)

	var mu sync.Mutex
	var fetches []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fetches = append(fetches, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/pkg":
			_, _ = w.Write(pkgBytes)
		case "/plat.sig":
			_, _ = w.Write(directSig)
		case "/good.rel.sig":
			_, _ = w.Write(goodDelegatedSig)
		case "/bad.rel.sig":
			_, _ = w.Write(badDelegatedSig)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	trustDir := filepath.Join(dir, "trust")
	if err := os.MkdirAll(trustDir, 0o700); err != nil {
		t.Fatal(err)
	}
	rig.writeStatus(t, trustDir, rig.rootPrev, 1, nil)
	directRelease := &githubRelease{
		TagName: "v" + ver,
		Assets: []githubAsset{
			{Name: pkgName, BrowserDownloadURL: srv.URL + "/pkg"},
			{Name: SigAssetName(pkgName), BrowserDownloadURL: srv.URL + "/plat.sig"},
		},
	}
	c := newTestChecker(rig.rootPrev.env, dir, directRelease)
	c.now = func() time.Time { return rig.tCert }
	c.platformRoots = func() *rootlist.List { return rig.rootList }
	exe := filepath.Join(dir, "usr", "bin", "aii")
	list := filepath.Join(dir, "aii-os.list")
	writeFile(t, dir, "aii-os.list", "/.\n/usr\n/usr/bin\n"+exe+"\n")
	c.pkgListPath, c.pkgExe = list, exe
	c.state.setAvailable(ver)

	c.preparePackage(context.Background(), ver)
	got1 := c.state.Snapshot("1.0.0").Package
	wantPath := filepath.Join(dir, "updates", pkgName)
	if got1.Path != wantPath || got1.Refusal != "" {
		t.Fatalf("direct-root initial prepare failed: %+v", got1)
	}
	mu.Lock()
	afterWarm := len(fetches)
	mu.Unlock()
	c.preparePackage(context.Background(), ver)
	mu.Lock()
	afterDirectHit := len(fetches)
	mu.Unlock()
	if afterDirectHit != afterWarm {
		t.Fatalf("direct-only release lost warm cache hit: fetches %d -> %d", afterWarm, afterDirectHit)
	}

	c.mu.Lock()
	src := c.cachedRelease.source
	c.cachedRelease = &githubRelease{
		TagName: "v" + ver,
		source:  src,
		Assets: []githubAsset{
			{Name: pkgName, BrowserDownloadURL: srv.URL + "/pkg"},
			{Name: SigAssetName(pkgName), BrowserDownloadURL: srv.URL + "/plat.sig"},
			{Name: ReleaseSigAssetName(pkgName), BrowserDownloadURL: srv.URL + "/bad.rel.sig"},
		},
	}
	c.mu.Unlock()
	c.preparePackage(context.Background(), ver)
	gotBad := c.state.Snapshot("1.0.0").Package
	if gotBad.Path != "" || !strings.Contains(gotBad.Refusal, "signature did not verify") {
		t.Fatalf("warm cached direct-root .deb was not refused on invalid .release.sig: %+v", gotBad)
	}
	mu.Lock()
	badFetched := false
	for _, p := range fetches {
		if p == "/bad.rel.sig" {
			badFetched = true
			break
		}
	}
	mu.Unlock()
	if !badFetched {
		t.Fatalf("preparePackage did not fetch /bad.rel.sig after release advertised delegated signature; fetches=%v", fetches)
	}

	c.mu.Lock()
	c.cachedRelease = &githubRelease{
		TagName: "v" + ver,
		source:  src,
		Assets: []githubAsset{
			{Name: pkgName, BrowserDownloadURL: srv.URL + "/pkg"},
			{Name: SigAssetName(pkgName), BrowserDownloadURL: srv.URL + "/plat.sig"},
			{Name: ReleaseSigAssetName(pkgName), BrowserDownloadURL: srv.URL + "/good.rel.sig"},
		},
	}
	c.mu.Unlock()
	c.preparePackage(context.Background(), ver)
	gotGood := c.state.Snapshot("1.0.0").Package
	if gotGood.Path != wantPath || gotGood.Refusal != "" {
		t.Fatalf("valid delegated .deb prepare failed: %+v", gotGood)
	}
	if _, err := os.Stat(ReleaseSigAssetName(wantPath)); err != nil {
		t.Fatalf("expected cached .release.sig after delegated prepare: %v", err)
	}
	mu.Lock()
	afterDelegated := len(fetches)
	mu.Unlock()
	c.preparePackage(context.Background(), ver)
	mu.Lock()
	afterDelegatedHit := len(fetches)
	mu.Unlock()
	if afterDelegatedHit != afterDelegated {
		t.Fatalf("delegated release did not hit warm cache on repeat: fetches %d -> %d", afterDelegated, afterDelegatedHit)
	}
}

func TestH61MalformedDelegatedAssetURLRefusesWithoutFallback(t *testing.T) {
	rig := getCertTestRig(t)
	platform, arch := packagefmt.HostPlatform(), hostArchForTest()
	const ver = "9.9.9"
	asset := AssetName(ver, platform, arch)

	for _, tc := range []struct {
		name string
		url  string
	}{
		{name: "empty_url", url: ""},
		{name: "whitespace_url", url: "   "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rel := &githubRelease{
				TagName: "v" + ver,
				Assets: []githubAsset{
					{Name: asset, BrowserDownloadURL: "https://example.invalid/archive"},
					{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: tc.url},
					{Name: SigAssetName(asset), BrowserDownloadURL: "https://example.invalid/plat.sig"},
				},
			}
			_, _, _, err := findReleaseAssets(rel, asset)
			if err == nil {
				t.Fatalf("findReleaseAssets fell back to direct signature when %s had URL %q", ReleaseSigAssetName(asset), tc.url)
			}
		})
	}

	var platFetched bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/plat.sig" {
			platFetched = true
		}
		_, _ = w.Write([]byte("unused"))
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	exe := filepath.Join(dir, "aii")
	writeFile(t, dir, "aii", "old binary")
	c := newTestChecker(rig.rootPrev.env, dir, &githubRelease{
		TagName: "v" + ver,
		Assets: []githubAsset{
			{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
			{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: ""},
			{Name: SigAssetName(asset), BrowserDownloadURL: srv.URL + "/plat.sig"},
		},
	})
	c.now = func() time.Time { return rig.tCert }
	c.platformRoots = func() *rootlist.List { return rig.rootList }
	c.state.setAvailable(ver)
	if err := c.applyTo(context.Background(), exe); err == nil {
		t.Fatal("applyTo succeeded despite malformed empty-URL .release.sig")
	}
	if platFetched {
		t.Fatal("applyTo fell back and fetched .platform.sig when .release.sig had empty URL")
	}
	assertApplyFile(t, exe, "old binary")
}

func TestH61ShortenedPinnedRootWindowRefusesHeldStatusAtLastLook(t *testing.T) {
	rig := getCertTestRig(t)
	platform, arch := packagefmt.HostPlatform(), hostArchForTest()
	const ver = "9.9.9"
	asset := AssetName(ver, platform, arch)
	archive := releaseArchive(t, []byte("new-h61-short-pin-binary"))
	payload := ReleasePayload{
		ArchiveHash: sha256hex(archive), Version: ver, Platform: platform, Arch: arch, SourceRev: "h61r4",
	}
	certPrev, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tEnd, []string{PurposeRelease})
	relSigPrev, _ := rig.bundleFor(t, certPrev, rig.delegate, artifactKindReleaseSig, payload)

	statusDir := t.TempDir()
	rig.writeStatus(t, statusDir, rig.rootPrev, 2, nil)
	guard := newRecordingEpochGuard()
	heldPrev := packagefmt.LoadRevocationStatus(statusDir, packagefmt.TrustRoots{PlatformRelease: rig.rootPrev.env}, guard)

	shortExpiry := rig.tCert.Add(time.Hour)
	shortPin := *rig.rootPrev.env
	shortPin.ExpiresAt = shortExpiry.UTC().Format(time.RFC3339)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive":
			_, _ = w.Write(archive)
		case "/rel.sig":
			_, _ = w.Write(relSigPrev)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	makeChecker := func(t *testing.T, clock *time.Time) (*Checker, string) {
		t.Helper()
		dir := t.TempDir()
		exe := filepath.Join(dir, "aii")
		writeFile(t, dir, "aii", "old binary")
		c := newTestChecker(&shortPin, dir, &githubRelease{
			TagName: "v" + ver,
			Assets: []githubAsset{
				{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
				{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + "/rel.sig"},
			},
		})
		c.now = func() time.Time { return *clock }
		c.SetTrustSet(func() *packagefmt.RevocationStatusSet { return heldPrev })
		c.state.setAvailable(ver)
		return c, exe
	}

	t.Run("before_short_pin_expiry_allows", func(t *testing.T) {
		now := rig.tCert.Add(30 * time.Minute)
		c, exe := makeChecker(t, &now)
		if err := c.applyTo(context.Background(), exe); err != nil {
			t.Fatalf("expected apply before shortened pin expiry to succeed: %v", err)
		}
	})

	t.Run("last_look_past_short_pin_expiry_stops_swap", func(t *testing.T) {
		now := rig.tCert.Add(30 * time.Minute)
		c, exe := makeChecker(t, &now)

		c.afterVerified = func() { now = shortExpiry.Add(time.Minute) }
		err := c.applyTo(context.Background(), exe)
		var perr *packagefmt.Error
		if err == nil || !strings.Contains(err.Error(), "at the last look") ||
			!errors.As(err, &perr) || perr.Reason != packagefmt.ReasonRevocationStatusUnavailable {
			t.Fatalf("last look past shortened pin expiry must fail closed with ReasonRevocationStatusUnavailable, got: %v", err)
		}
		assertApplyFile(t, exe, "old binary")
	})
}

func TestH61ExplicitSameEnvelopePinToShippedPredecessorNeverPromotesToList(t *testing.T) {
	shipped := packagefmt.ShippedPlatformReleaseRoots().Current()
	if !packagefmt.IsShippedRoot(shipped) {
		t.Fatal("test precondition: shipped current root must satisfy IsShippedRoot")
	}
	c := NewChecker(
		func() *sigenvelope.PublicKeyEnvelope { return shipped },
		func() string { return "0.2.2" },
		func() bool { return false },
		func() string { return "" },
		nil,
		t.TempDir(),
		func() bool { return false },
		func() bool { return false },
	)
	list, pinned, ok := c.platformTrust()
	if !ok {
		t.Fatal("platformTrust returned ok=false for explicit pinned root")
	}
	if list != nil || pinned != shipped {
		t.Fatalf("explicit same-envelope pin promoted to root list: list=%v pinned=%v want list=nil pinned=%s", list != nil, pinned, shipped.KeyID)
	}
}

func TestH61SetPlatformTrustPreservesExplicitSameEnvelopePinVsDefaultListAtActivation(t *testing.T) {
	rig := getCertTestRig(t)
	platform, arch := packagefmt.HostPlatform(), hostArchForTest()
	const ver = "9.9.9"
	asset := AssetName(ver, platform, arch)
	archive := releaseArchive(t, []byte("new binary at activation"))
	payload := ReleasePayload{
		ArchiveHash: sha256hex(archive), Version: ver, Platform: platform, Arch: arch, SourceRev: "h61r10",
	}

	certPrev, _ := rig.issueCert(t, rig.rootPrev, rig.delegate, rig.tStart, rig.tEnd, []string{PurposeRelease})
	sigPrev, _ := rig.bundleFor(t, certPrev, rig.delegate, artifactKindReleaseSig, payload)
	certNext, _ := rig.issueCert(t, rig.rootNext, rig.delegate, rig.tAct, rig.tEnd, []string{PurposeRelease})
	sigNext, _ := rig.bundleFor(t, certNext, rig.delegate, artifactKindReleaseSig, payload)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive":
			_, _ = w.Write(archive)
		case "/prev.rel.sig":
			_, _ = w.Write(sigPrev)
		case "/next.rel.sig":
			_, _ = w.Write(sigNext)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	runApply := func(t *testing.T, trustFn func() (*rootlist.List, *sigenvelope.PublicKeyEnvelope, bool), statusRole *testReleaseSigner, sigPath string) error {
		t.Helper()
		dir := t.TempDir()
		exe := filepath.Join(dir, "aii")
		writeFile(t, dir, "aii", "old binary")
		trustDir := filepath.Join(dir, "trust")
		if err := os.MkdirAll(trustDir, 0o700); err != nil {
			t.Fatal(err)
		}
		rig.writeStatus(t, trustDir, statusRole, 1, nil)
		c := newTestChecker(nil, dir, &githubRelease{
			TagName: "v" + ver,
			Assets: []githubAsset{
				{Name: asset, BrowserDownloadURL: srv.URL + "/archive"},
				{Name: ReleaseSigAssetName(asset), BrowserDownloadURL: srv.URL + sigPath},
			},
		})
		c.now = func() time.Time { return rig.tAct }
		c.SetPlatformTrust(trustFn)
		c.state.setAvailable(ver)
		return c.applyTo(context.Background(), exe)
	}

	explicitPrev := func() (*rootlist.List, *sigenvelope.PublicKeyEnvelope, bool) {
		return nil, rig.rootPrev.env, true
	}
	defaultList := func() (*rootlist.List, *sigenvelope.PublicKeyEnvelope, bool) {
		return rig.rootList, nil, true
	}

	if err := runApply(t, explicitPrev, rig.rootPrev, "/prev.rel.sig"); err != nil {
		t.Fatalf("explicit rootPrev pin at tAct (while rootPrev still valid) failed on rootPrev release: %v", err)
	}
	if err := runApply(t, explicitPrev, rig.rootPrev, "/next.rel.sig"); err == nil {
		t.Fatal("explicit rootPrev pin at tAct accepted rootNext release")
	}
	if err := runApply(t, defaultList, rig.rootNext, "/next.rel.sig"); err != nil {
		t.Fatalf("default root list at tAct failed on active rootNext release: %v", err)
	}
	if err := runApply(t, defaultList, rig.rootNext, "/prev.rel.sig"); err == nil {
		t.Fatal("default root list at tAct accepted retired rootPrev release")
	}
}
