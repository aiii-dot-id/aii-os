package witness

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
)

func keyAlreadyEnrolled(t *testing.T, a *Anchorer, dir string) *ConflictError {
	t.Helper()
	canonical, env, err := EnsureIdentityEnvelopeUnder(a.guard(), a.key, a.envelopes, dir)
	if err != nil {
		t.Fatal(err)
	}
	id, err := DeriveIdentityID(canonical, env)
	if err != nil {
		t.Fatal(err)
	}
	req, err := a.buildRequest(id, canonical, env, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = a.client.Bookmark(req)
	var ce *ConflictError
	if !errors.As(err, &ce) || !ce.IsKeyAlreadyEnrolled() {
		t.Fatalf("rig: the witness did not refuse the fresh envelope as key_already_enrolled: %v", err)
	}
	return ce
}

func (fw *fakeWitness) resigned(t *testing.T, r WitnessReceipt) WitnessReceipt {
	t.Helper()
	input := ReceiptSignatureInput(r)
	sig, err := crypto.Sign(fw.witnessKp, input)
	if err != nil {
		t.Fatal(err)
	}
	r.WitnessSignature.SignatureInputSHA256 = sha256Prefixed(input)
	r.WitnessSignature.SigB64 = base64Encode(sig)
	return r
}

func TestAKeyAlreadyEnrolledAnswerToAContextRequestGoesThroughR1(t *testing.T) {
	digest := "sha256:" + strings.Repeat("7", 64)
	for _, c := range []struct {
		name   string
		mutate func(t *testing.T, fw *fakeWitness, ce *ConflictError)
		said   string
	}{
		{"legacy registered receipt", func(*testing.T, *fakeWitness, *ConflictError) {}, ""},
		{"registered receipt that signs a context", func(t *testing.T, fw *fakeWitness, ce *ConflictError) {
			r := *ce.Evidence.Receipt
			r.ContextSHA256 = digest
			r = fw.resigned(t, r)
			ce.Evidence.Receipt = &r
		}, LaterRecordHeld},
		{"context receipt the witness key does not verify", func(t *testing.T, fw *fakeWitness, ce *ConflictError) {
			r := *ce.Evidence.Receipt
			r.ContextSHA256 = digest
			ce.Evidence.Receipt = &r
		}, "does not verify"},
		{"context receipt with evidence that does not read", func(t *testing.T, fw *fakeWitness, ce *ConflictError) {
			r := *ce.Evidence.Receipt
			r.ContextSHA256 = digest
			r = fw.resigned(t, r)
			ce.Evidence.Receipt = &r
			ce.Evidence.Unreadable = "registered_identity_public_key: not JSON"
		}, "does not read"},
		{"context receipt beside another key's envelope", func(t *testing.T, fw *fakeWitness, ce *ConflictError) {
			r := *ce.Evidence.Receipt
			r.ContextSHA256 = digest
			r = fw.resigned(t, r)
			ce.Evidence.Receipt = &r
			_, otherKp := testLedger(t, 0)
			other, otherDID := enrolled(t, AsIdentityKey(otherKp), time.Now().UTC().Truncate(time.Second))
			ce.Evidence.RegisteredIdentityPublicKey, ce.Evidence.RegisteredIdentityID = other, otherDID
		}, "another signing key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := synthPlatform(t)
			fw := newFakeWitness(t)
			fw.manifest = buildManifest(t, p, fw.witnessEnv, false)
			fw.oneEnrolmentPerKey = true
			lgPath, anchorer, _, did := lostFirstEnrolment(t, fw, p)
			a, store := anchorer(testMinter{})
			dir := filepath.Dir(lgPath)
			var stood []string
			a.SetOnStandingRefusal(func(_ *ConflictError, why string) { stood = append(stood, why) })
			ce := keyAlreadyEnrolled(t, a, dir)
			c.mutate(t, fw, ce)
			op := &Operation{Kind: "ordinary", Route: a.client.Route(), ExpectedHead: []byte("null"),
				Active: fixtureCandidate(t, "first", nil, false, "unknown"), Stage: "sent"}
			if err := writeOperation(dir, op, time.Now()); err != nil {
				t.Fatal(err)
			}
			heads, err := a.headRule(dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			err = a.adoptForOperation(dir, ce, fw.witnessEnv, heads, func() {})
			_, statErr := os.Stat(filepath.Join(dir, OperationFileName))
			minted := recordHeads(t, store.lg)
			if c.said == "" {
				if err != nil {
					t.Fatalf("the registered enrolment was not adopted: %v", err)
				}
				if !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("the refused operation outlived the adoption: %v", statErr)
				}
				if len(minted) != 1 || minted[0].IdentityID != did {
					t.Fatalf("the adopted enrolment's receipt is not the record's head: %+v", minted)
				}
				return
			}
			if err == nil || len(stood) != 1 {
				t.Fatalf("the refusal did not stand once: %v, stood %q", err, stood)
			}
			if c.said == LaterRecordHeld {
				if stood[0] != LaterRecordHeld {
					t.Fatalf("A REGISTERED CONTEXT RECEIPT ON EVIDENCE THAT HOLDS WAS NOT STOOD ON AS REQUIRED: %q", stood[0])
				}
			} else if stood[0] == LaterRecordHeld || !strings.Contains(stood[0], c.said) {
				t.Fatalf("EVIDENCE THAT DOES NOT HOLD WAS TOLD AS SOMETHING ELSE (want %q): %q", c.said, stood[0])
			}
			if statErr != nil {
				t.Fatalf("the operation file was not kept: %v", statErr)
			}
			if len(minted) != 0 {
				t.Fatalf("a head was minted for a receipt this record never made: %+v", minted)
			}
		})
	}
}
