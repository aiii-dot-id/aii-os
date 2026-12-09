package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

type cliSigner struct {
	env   *sigenvelope.PublicKeyEnvelope
	ml    *crypto.KeyPair
	slhSk *slh.SecretKey
}

func makeCLISigner(t *testing.T, keyID, keyType string, nb, exp time.Time) *cliSigner {
	t.Helper()
	ml, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	slhSk, slhPub, err := slh.SLHKeygen(slh.SlhDsaSha2_256s())
	if err != nil {
		t.Fatal(err)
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
	return &cliSigner{env: env, ml: ml, slhSk: &slhSk}
}

func (s *cliSigner) signRaw(t *testing.T, artifactKind string, payload []byte) []byte {
	t.Helper()
	canon, err := canonicaljson.CanonicalizeV1(payload)
	if err != nil {
		t.Fatal(err)
	}
	payloadSHA := sigenvelope.SHA256Prefixed(canon)
	entries := make([]sigenvelope.SignatureEntry, 0, 2)
	for _, alg := range []string{crypto.SigAlg, crypto.SLHAlg} {
		mat, _ := s.env.FindPublicKey(alg)
		in := sigenvelope.SignatureInput(artifactKind, crypto.ProfileRoot, alg, s.env.KeyID, mat.PublicKeyFingerprint, payloadSHA)
		var sig []byte
		if alg == crypto.SigAlg {
			sig, err = crypto.Sign(s.ml, []byte(in))
		} else {
			sig, err = s.slhSk.Sign(rand.Reader, []byte(in), nil)
		}
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, sigenvelope.SignatureEntry{
			Alg: alg, KeyID: s.env.KeyID, PublicKeyFingerprint: mat.PublicKeyFingerprint,
			SignatureInputSHA256: sigenvelope.SHA256Prefixed([]byte(in)), SigB64: base64.StdEncoding.EncodeToString(sig),
		})
	}
	out, err := json.Marshal(sigenvelope.Envelope{
		ArtifactKind: artifactKind, Payload: json.RawMessage(canon), PayloadSHA256: payloadSHA,
		Canonicalization: sigenvelope.CanonicalizationV1, SignatureProfile: crypto.ProfileRoot, Signatures: entries,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func (s *cliSigner) signObj(t *testing.T, artifactKind string, obj any) []byte {
	t.Helper()
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return s.signRaw(t, artifactKind, raw)
}

type cliCertRig struct {
	tStart   time.Time
	tCert    time.Time
	tAct     time.Time
	tEnd     time.Time
	rootPrev *cliSigner
	rootNext *cliSigner
	delegate *cliSigner
	list     *rootlist.List
}

var sharedCLIRigOnce struct {
	once sync.Once
	rig  *cliCertRig
}

func getCLICertRig(t *testing.T) *cliCertRig {
	t.Helper()
	sharedCLIRigOnce.once.Do(func() {
		r := &cliCertRig{
			tStart: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
			tCert:  time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC),
			tAct:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			tEnd:   time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
		}

		r.rootPrev = makeCLISigner(t, "aiii_cli_prev_k1", packagefmt.KeyTypePlatformRelease, r.tStart, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
		r.rootNext = makeCLISigner(t, "aiii_cli_next_k2", packagefmt.KeyTypePlatformRelease, r.tAct, time.Date(2029, 1, 1, 0, 0, 0, 0, time.UTC))

		r.delegate = makeCLISigner(t, "aiii_cli_signer_2025_k1", updates.KeyTypeReleaseSigner, r.tStart, r.tAct)

		prevRaw, _ := json.Marshal(r.rootPrev.env)
		nextRaw, _ := json.Marshal(r.rootNext.env)
		endorsement := r.rootPrev.signRaw(t, rootlist.ArtifactKindEndorsement, nextRaw)
		l, err := rootlist.Parse(packagefmt.KeyTypePlatformRelease, []rootlist.Entry{
			{Envelope: prevRaw},
			{Envelope: nextRaw, Endorsement: endorsement},
		})
		if err != nil {
			t.Fatalf("rootlist.Parse: %v", err)
		}
		r.list = l
		sharedCLIRigOnce.rig = r
	})
	return sharedCLIRigOnce.rig
}

func runCapture(t *testing.T, fn func(stdout, stderr *os.File) int) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	outF, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	errF, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	rc := fn(outF, errF)
	outF.Close()
	errF.Close()
	outB, _ := os.ReadFile(filepath.Join(dir, "stdout"))
	errB, _ := os.ReadFile(filepath.Join(dir, "stderr"))
	return rc, string(outB), string(errB)
}

func TestCLIVerifyHistoricalAtRolloverNoStatusAtFlagAndProducerSubcommands(t *testing.T) {
	rig := getCLICertRig(t)
	dir := t.TempDir()

	signerFile := filepath.Join(dir, "delegate.pub.json")
	signerJSON, _ := json.Marshal(rig.delegate.env)
	_ = os.WriteFile(signerFile, signerJSON, 0o600)

	rc, certPayloadStr, stderr := runCapture(t, func(out, errF *os.File) int {
		return run([]string{
			"signer-cert-payload",
			"-signer", signerFile,
			"-not-before", rig.tStart.Format(time.RFC3339),
			"-not-after", rig.tAct.Format(time.RFC3339),
			"-purposes", "release,release.evidence_bundle",
		}, out, errF)
	})
	if rc != 0 {
		t.Fatalf("signer-cert-payload rc=%d stderr=%s", rc, stderr)
	}
	certEnv := rig.rootPrev.signRaw(t, updates.ArtifactKindReleaseSignerCert, []byte(certPayloadStr))
	certFile := filepath.Join(dir, "signer.cert.sig")
	_ = os.WriteFile(certFile, certEnv, 0o600)

	artifactFile := filepath.Join(dir, "aii-os_0.2.3_linux_amd64.tar.gz")
	_ = os.WriteFile(artifactFile, []byte("cli release bytes"), 0o600)

	rc, relPayloadStr, stderr := runCapture(t, func(out, errF *os.File) int {
		return run([]string{
			"payload",
			"-artifact", artifactFile,
			"-version", "0.2.3",
			"-platform", "linux",
			"-arch", "amd64",
			"-source-rev", "cli1234",
		}, out, errF)
	})
	if rc != 0 {
		t.Fatalf("payload rc=%d stderr=%s", rc, stderr)
	}
	relSigEnv := rig.delegate.signRaw(t, updates.ArtifactKindRelease, []byte(relPayloadStr))
	relSigEnvFile := filepath.Join(dir, "artifact.sig")
	_ = os.WriteFile(relSigEnvFile, relSigEnv, 0o600)

	rc, bundleStr, stderr := runCapture(t, func(out, errF *os.File) int {
		return run([]string{"bundle-release-sig", "-cert", certFile, "-sig", relSigEnvFile}, out, errF)
	})
	if rc != 0 {
		t.Fatalf("bundle-release-sig rc=%d stderr=%s", rc, stderr)
	}
	bundleFile := filepath.Join(dir, "aii-os_0.2.3_linux_amd64.tar.gz.release.sig")
	_ = os.WriteFile(bundleFile, []byte(bundleStr), 0o600)

	trustPrev := filepath.Join(dir, "trust-prev")
	trustNext := filepath.Join(dir, "trust-next")
	_ = os.MkdirAll(trustPrev, 0o700)
	_ = os.MkdirAll(trustNext, 0o700)
	_ = os.WriteFile(filepath.Join(trustPrev, "aiii_platform_release_status.json"), rig.rootPrev.signObj(t, packagefmt.ArtifactKindRevocationStatus, map[string]any{
		"schema_version": 1, "trust_epoch": 4, "revoked": []any{},
	}), 0o600)
	_ = os.WriteFile(filepath.Join(trustNext, "aiii_platform_release_status.json"), rig.rootNext.signObj(t, packagefmt.ArtifactKindRevocationStatus, map[string]any{
		"schema_version": 1, "trust_epoch": 5, "revoked": []any{},
	}), 0o600)

	baseVerifyArgs := func(trust string, extra ...string) []string {
		a := []string{
			"-artifact", artifactFile,
			"-sig", bundleFile,
			"-trust-dir", trust,
			"-version", "0.2.3",
			"-platform", "linux",
			"-arch", "amd64",
			"-source-rev", "cli1234",
		}
		return append(a, extra...)
	}

	rc, _, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(trustNext, "-status-at", rig.tCert.Format(time.RFC3339)), out, errF, func() time.Time { return rig.tAct }, rig.list)
	})
	if rc != 2 || !strings.Contains(stderr, "status-at") {
		t.Fatalf("expected exit 2 refusing unknown -status-at flag, got rc=%d stderr=%q", rc, stderr)
	}

	before := rig.tAct.Add(-time.Second)
	atAct := rig.tAct

	rc, stdout, stderr := runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(trustPrev, "-at", rig.tCert.Format(time.RFC3339)), out, errF, func() time.Time { return before }, rig.list)
	})
	if rc != 0 {
		t.Fatalf("CLI before activation with prev status: rc=%d stderr=%s", rc, stderr)
	}
	for _, wantSub := range []string{
		"VERIFIED release 0.2.3 linux/amd64",
		"status_source=trust-dir",
		"status_signer=" + rig.rootPrev.env.KeyID,
		"trust_epoch=4",
		"issue date unavailable in v1",
	} {
		if !strings.Contains(stdout, wantSub) {
			t.Errorf("CLI stdout missing %q: %s", wantSub, stdout)
		}
	}
	rc, _, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(trustNext, "-at", rig.tCert.Format(time.RFC3339)), out, errF, func() time.Time { return before }, rig.list)
	})
	if rc != 1 || !strings.Contains(stderr, "REVOCATION_STATUS_UNAVAILABLE") {
		t.Fatalf("CLI before activation with successor status: want rc=1 REVOCATION_STATUS_UNAVAILABLE, got rc=%d stderr=%q", rc, stderr)
	}

	rc, stdout, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(trustNext, "-at", rig.tCert.Format(time.RFC3339)), out, errF, func() time.Time { return atAct }, rig.list)
	})
	if rc != 0 {
		t.Fatalf("CLI at activation with successor status: rc=%d stderr=%s", rc, stderr)
	}
	if !strings.Contains(stdout, "status_signer="+rig.rootNext.env.KeyID) || !strings.Contains(stdout, "trust_epoch=5") || !strings.Contains(stdout, "issue date unavailable in v1") {
		t.Errorf("CLI stdout at activation unexpected: %s", stdout)
	}
	rc, _, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(trustPrev, "-at", rig.tCert.Format(time.RFC3339)), out, errF, func() time.Time { return atAct }, rig.list)
	})
	if rc != 1 || !strings.Contains(stderr, "REVOCATION_STATUS_UNAVAILABLE") {
		t.Fatalf("CLI at activation with retired prev status: want rc=1 REVOCATION_STATUS_UNAVAILABLE, got rc=%d stderr=%q", rc, stderr)
	}

	rc, _, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(trustNext), out, errF, func() time.Time { return atAct }, rig.list)
	})
	if rc != 1 {
		t.Fatalf("CLI without -at on expired cert must fail exit 1, got rc=%d stderr=%q", rc, stderr)
	}

	prevRootFile := filepath.Join(dir, "prev-root.json")
	prevRootJSON, _ := json.Marshal(rig.rootPrev.env)
	_ = os.WriteFile(prevRootFile, prevRootJSON, 0o600)
	rc, _, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(trustPrev, "-root", prevRootFile, "-at", rig.tCert.Format(time.RFC3339)), out, errF, func() time.Time { return before }, nil)
	})
	if rc != 0 {
		t.Fatalf("CLI with explicit historically-valid -root (expired today) failed: rc=%d stderr=%s", rc, stderr)
	}

	emptyTrust := filepath.Join(dir, "empty-trust")
	_ = os.MkdirAll(emptyTrust, 0o700)
	rc, _, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock(baseVerifyArgs(emptyTrust, "-at", rig.tCert.Format(time.RFC3339)), out, errF, func() time.Time { return atAct }, rig.list)
	})
	if rc != 1 || !strings.Contains(stderr, "REVOCATION_STATUS_UNAVAILABLE") {
		t.Fatalf("missing status in named -trust-dir: want rc=1 REVOCATION_STATUS_UNAVAILABLE, got rc=%d stderr=%q", rc, stderr)
	}

	cwdDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(cwdDir, "aiii_platform_release_status.json"), rig.rootPrev.signObj(t, packagefmt.ArtifactKindRevocationStatus, map[string]any{
		"schema_version": 1, "trust_epoch": 99, "revoked": []any{},
	}), 0o600)
	t.Chdir(cwdDir)
	rc, _, stderr = runCapture(t, func(out, errF *os.File) int {
		return runVerifyWithClock([]string{
			"-artifact", artifactFile,
			"-sig", bundleFile,
			"-root", prevRootFile,
			"-at", rig.tCert.Format(time.RFC3339),
			"-version", "0.2.3",
			"-platform", "linux",
			"-arch", "amd64",
			"-source-rev", "cli1234",
		}, out, errF, func() time.Time { return before }, nil)
	})
	if rc != 1 || !strings.Contains(stderr, "REVOCATION_STATUS_UNAVAILABLE") {
		t.Fatalf("omitted -trust-dir must ignore cwd status file and refuse custom root, got rc=%d stderr=%q", rc, stderr)
	}

	_ = os.WriteFile(filepath.Join(cwdDir, "aiii_platform_release_status.json"), []byte("{not valid json"), 0o600)
	shippedNow := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	_, info, err := packagefmt.LoadPlatformReleaseStatusAt("", packagefmt.ShippedPlatformReleaseRoots(), nil, shippedNow)
	if err != nil {
		t.Fatalf("omitted trustDir must load shipped status directly and ignore corrupt cwd file, got: %v", err)
	}
	if info.Source != "shipped" || info.SignerKey == "" || info.TrustEpoch < 1 {
		t.Fatalf("unexpected shipped status info: %+v", info)
	}
}
