package escrow

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// successorFixture is an identity key's place and two successors, A and B.
func successorFixture(t *testing.T) (keyPath string, a, b []byte) {
	t.Helper()
	keyPath = filepath.Join(t.TempDir(), "identity.sec")
	var err error
	if a, err = NewSuccessorKey(); err != nil {
		t.Fatal(err)
	}
	if b, err = NewSuccessorKey(); err != nil {
		t.Fatal(err)
	}
	return keyPath, a, b
}

func commitmentOf(t *testing.T, successorKeyFile []byte) string {
	t.Helper()
	env, err := SuccessorEnvelope(successorKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(env)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func setAside(t *testing.T, successorKeyFile []byte, keyPath string) {
	t.Helper()
	if _, err := SetSuccessorAside(successorKeyFile, keyPath); err != nil {
		t.Fatal(err)
	}
}

// recordOf is a record's reader over a set the test holds.
func recordOf(held map[string]bool) func(string) (bool, error) {
	return func(c string) (bool, error) { return held[c], nil }
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// THE COMMITMENT IS DERIVED FROM THE KEY ITSELF. The pending
// file holds the public envelope; its commitment is sha256 of the canonical
// envelope rebuilt from the public key. A file whose fingerprint is not its
// key's, that names a commitment of its own, or that does not parse, is
// never recorded. The file holds no private key.
func TestTheCommitmentIsDerivedFromTheKeyItself(t *testing.T) {
	keyPath, a, _ := successorFixture(t)
	setAside(t, a, keyPath)
	file, err := os.ReadFile(SuccessorPendingPath(keyPath))
	if err != nil {
		t.Fatal(err)
	}
	got, err := SuccessorCommitment(file)
	if err != nil || got != commitmentOf(t, a) {
		t.Fatalf("the commitment: %q %v, want %q", got, err, commitmentOf(t, a))
	}
	if bytes.Contains(file, a[4:36]) {
		t.Fatal("THE PENDING FILE HOLDS THE SUCCESSOR'S PRIVATE KEY")
	}
	var e map[string]any
	if err := json.Unmarshal(file, &e); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(map[string]any){
		"another fingerprint":          func(m map[string]any) { m["fingerprint"] = hex.EncodeToString(make([]byte, 32)) },
		"a commitment of its own":      func(m map[string]any) { m["commitment"] = got },
		"another kind":                 func(m map[string]any) { m["kind"] = "aii.identity_key" },
		"a public key that is not b64": func(m map[string]any) { m["public_key"] = "not base64!" },
		// bytes with a fingerprint of their own that are no
		// ML-DSA-87 public key (the parser refuses its length).
		"bytes that are not a key, with their own fingerprint": func(m map[string]any) {
			junk := bytes.Repeat([]byte{7}, 64)
			sum := sha256.Sum256(junk)
			m["public_key"] = base64.StdEncoding.EncodeToString(junk)
			m["fingerprint"] = hex.EncodeToString(sum[:])
		},
	} {
		m := map[string]any{}
		for k, v := range e {
			m[k] = v
		}
		change(m)
		raw, _ := json.Marshal(m)
		if c, err := SuccessorCommitment(raw); !errors.Is(err, ErrSuccessorUnreadable) {
			t.Errorf("%s: read as %q (%v)", name, c, err)
		}
	}
	if c, err := SuccessorCommitment(file[:len(file)/2]); !errors.Is(err, ErrSuccessorUnreadable) {
		t.Errorf("a truncated file: read as %q (%v)", c, err)
	}
}

// CONSUMING ONE SUCCESSOR NEVER REMOVES A NEWER ONE. A check
// that sets B aside while A is being appended leaves B pending; recording A
// removes A's claim only, and the next take is B.
func TestConsumingOneSuccessorNeverRemovesANewerOne(t *testing.T) {
	keyPath, a, b := successorFixture(t)
	setAside(t, a, keyPath)
	held := map[string]bool{}
	claim, err := TakeSuccessor(keyPath, recordOf(held))
	if err != nil || claim == nil || claim.Commitment != commitmentOf(t, a) {
		t.Fatalf("take A: %+v %v", claim, err)
	}
	setAside(t, b, keyPath) // the check that runs while A is appended
	held[claim.Commitment] = true
	if err := claim.Recorded(); err != nil {
		t.Fatal(err)
	}
	if !exists(t, SuccessorPendingPath(keyPath)) {
		t.Fatal("RECORDING A REMOVED B")
	}
	next, err := TakeSuccessor(keyPath, recordOf(held))
	if err != nil || next == nil || next.Commitment != commitmentOf(t, b) {
		t.Fatalf("the next take is not B: %+v %v", next, err)
	}
	// The same overlap while A is being found already recorded: the check
	// publishes B from inside the take's read of the record.
	held[next.Commitment] = true
	if err := next.Recorded(); err != nil {
		t.Fatal(err)
	}
	setAside(t, a, keyPath)
	during := func(c string) (bool, error) {
		setAside(t, b, keyPath)
		return held[c], nil
	}
	if c, err := TakeSuccessor(keyPath, during); err != nil || c != nil {
		t.Fatalf("A recorded: %+v %v", c, err)
	}
	delete(held, commitmentOf(t, b))
	if c, err := TakeSuccessor(keyPath, recordOf(held)); err != nil || c == nil || c.Commitment != commitmentOf(t, b) {
		t.Fatalf("FINDING A RECORDED REMOVED B: %+v %v", c, err)
	}
}

// A CLAIM NOT RECORDED IS TAKEN AGAIN, UNLESS A NEWER CHECK STANDS. An append that failed leaves A claimed: the next take is A.
// A check that publishes B between the failed append and the next take is
// never overwritten by A: the next take is B, and A is not put back.
func TestAClaimNotRecordedIsTakenAgainUnlessANewerCheckStands(t *testing.T) {
	keyPath, a, b := successorFixture(t)
	none := recordOf(map[string]bool{})
	setAside(t, a, keyPath)
	if c, err := TakeSuccessor(keyPath, none); err != nil || c == nil {
		t.Fatalf("take A: %v", err)
	}
	// The append failed: nothing is recorded, nothing removed.
	c, err := TakeSuccessor(keyPath, none)
	if err != nil || c == nil || c.Commitment != commitmentOf(t, a) {
		t.Fatalf("A is not taken again after a failed append: %+v %v", c, err)
	}
	// It fails again, and B is published before the next take.
	setAside(t, b, keyPath)
	c, err = TakeSuccessor(keyPath, none)
	if err != nil || c == nil || c.Commitment != commitmentOf(t, b) {
		t.Fatalf("the newer check does not stand: %+v %v", c, err)
	}
	if exists(t, SuccessorPendingPath(keyPath)) {
		t.Fatal("A WAS PUT BACK BESIDE B")
	}
	if c, err := TakeSuccessor(keyPath, none); err != nil || c == nil || c.Commitment != commitmentOf(t, b) {
		t.Fatalf("A came back: %+v %v", c, err)
	}
}

// A CLAIM THE RECORD ALREADY CARRIES IS REMOVED, NOT RECORDED TWICE: a process that died between the append and the
// removal leaves A claimed and in the record; the next take removes it and
// gives nothing, or gives the newer B a check set aside since.
func TestAClaimTheRecordCarriesIsRemovedNotRecordedTwice(t *testing.T) {
	keyPath, a, b := successorFixture(t)
	setAside(t, a, keyPath)
	held := map[string]bool{}
	if c, err := TakeSuccessor(keyPath, recordOf(held)); err != nil || c == nil {
		t.Fatalf("take A: %v", err)
	}
	held[commitmentOf(t, a)] = true // appended; the claim's removal never ran
	if c, err := TakeSuccessor(keyPath, recordOf(held)); err != nil || c != nil {
		t.Fatalf("A IS OFFERED FOR THE RECORD AGAIN: %+v %v", c, err)
	}
	if exists(t, successorClaimedPath(keyPath)) || exists(t, SuccessorPendingPath(keyPath)) {
		t.Fatal("the recorded claim is still beside the key")
	}
	// A recorded and its claim left behind, and a newer B set aside since.
	setAside(t, a, keyPath)
	delete(held, commitmentOf(t, a))
	if c, err := TakeSuccessor(keyPath, recordOf(held)); err != nil || c == nil {
		t.Fatalf("take A: %v", err)
	}
	held[commitmentOf(t, a)] = true
	setAside(t, b, keyPath)
	if c, err := TakeSuccessor(keyPath, recordOf(held)); err != nil || c == nil || c.Commitment != commitmentOf(t, b) {
		t.Fatalf("B after a recorded A: %+v %v", c, err)
	}
	if exists(t, SuccessorPendingPath(keyPath)) {
		t.Fatal("a pending file is left beside the claim")
	}
}

// A BAD FILE NEVER STOPS A TAKE AND STAYS WHERE IT IS: a
// truncated pending file gives no claim and an error naming it unreadable,
// is still beside the key afterwards, and gives way to the next check.
func TestABadSuccessorFileStaysAndGivesWayToTheNextCheck(t *testing.T) {
	keyPath, a, b := successorFixture(t)
	setAside(t, a, keyPath)
	p := SuccessorPendingPath(keyPath)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw[:len(raw)/3], 0o600); err != nil {
		t.Fatal(err)
	}
	none := recordOf(map[string]bool{})
	for i := 0; i < 2; i++ {
		c, err := TakeSuccessor(keyPath, none)
		if !errors.Is(err, ErrSuccessorUnreadable) || c != nil {
			t.Fatalf("take %d of a truncated file: %+v %v", i, c, err)
		}
		if !exists(t, successorClaimedPath(keyPath)) {
			t.Fatalf("take %d: the bad file is gone", i)
		}
	}
	setAside(t, b, keyPath)
	if c, err := TakeSuccessor(keyPath, none); err != nil || c == nil || c.Commitment != commitmentOf(t, b) {
		t.Fatalf("the next check after a bad file: %+v %v", c, err)
	}
}

// NOTHING SET ASIDE, NOTHING TAKEN: an escrow made and never checked
// records nothing.
func TestNothingSetAsideGivesNothingToRecord(t *testing.T) {
	keyPath, _, _ := successorFixture(t)
	if c, err := TakeSuccessor(keyPath, recordOf(nil)); err != nil || c != nil {
		t.Fatalf("a take with nothing set aside: %+v %v", c, err)
	}
}
