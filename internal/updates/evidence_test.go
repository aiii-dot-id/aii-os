package updates

import (
	"strings"
	"testing"
	"time"
)

func TestEvidenceAndReleaseSignaturesNeverPassForEachOther(t *testing.T) {
	dir := t.TempDir()
	signer := sharedReleaseSigner(t)
	signer.provisionTrustDir(t, dir)
	trust := dir + "/trust" // the loader reads the status file from the trust directory itself
	bundle := []byte("the sealed evidence tarball")
	release := releaseArchive(t, []byte("the shipped binary"))
	now := time.Now().UTC()

	evidenceWant := ReleasePayload{ArchiveHash: ArchiveHash(bundle), Version: "0.1.0", Platform: EvidencePlatform, Arch: EvidenceArch, SourceRev: "0123456"}
	evidenceSig := signer.signPayloadAs(t, ArtifactKindEvidence, map[string]any{
		"archive_hash": evidenceWant.ArchiveHash, "version": evidenceWant.Version,
		"platform": evidenceWant.Platform, "arch": evidenceWant.Arch, "source_rev": evidenceWant.SourceRev,
	})
	if _, err := VerifyEvidence(evidenceSig, bundle, nil, signer.root(), trust, evidenceWant, now, now); err != nil {
		t.Fatalf("an evidence signature must verify as evidence: %v", err)
	}
	if _, err := VerifyRelease(evidenceSig, bundle, nil, signer.root(), trust, evidenceWant, now, now); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("an evidence signature must never pass as a release: %v", err)
	}

	releaseWant := ReleasePayload{ArchiveHash: ArchiveHash(release), Version: "1.2.3", Platform: "linux", Arch: "amd64", SourceRev: "cafebabe1234"}
	releaseSig := signer.signReleasePayload(t, map[string]any{
		"archive_hash": releaseWant.ArchiveHash, "version": releaseWant.Version,
		"platform": releaseWant.Platform, "arch": releaseWant.Arch, "source_rev": releaseWant.SourceRev,
	})
	if _, err := VerifyRelease(releaseSig, release, nil, signer.root(), trust, releaseWant, now, now); err != nil {
		t.Fatalf("fixture: the release signature must verify as a release: %v", err)
	}
	if _, err := VerifyEvidence(releaseSig, release, nil, signer.root(), trust, releaseWant, now, now); err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("a release signature must never pass as evidence: %v", err)
	}

	// An altered bundle fails by hash before any signature is read.
	if _, err := VerifyEvidence(evidenceSig, append([]byte("x"), bundle...), nil, signer.root(), trust, evidenceWant, now, now); err == nil || !strings.Contains(err.Error(), "hashes to") {
		t.Fatalf("an altered bundle must fail by hash: %v", err)
	}
}
