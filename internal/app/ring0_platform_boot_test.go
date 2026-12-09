package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

// A RECORD WHOSE CONSTITUTION IS NOT THE ONE THE PLATFORM SIGNED BOOTS SAFE
// . The attack the row names: Ring 0 rewritten in the birth record
// and signed again with the identity's own key, the platform's bundle left
// beside it. The identity's signature checks (SealConstitution), so before
// this the record booted as an ordinary identity under a constitution the
// platform never signed. Every byte of the bundle is the live platform's
// (no fabricated RING0); only the record's own text and its own signature
// on it are changed, by its own key.
func TestARecordWhoseConstitutionThePlatformDidNotSignBootsSafe(t *testing.T) {
	bootARewrittenBirth(t, false)
}

// UNDER AN ARMED ROLLBACK TOO: the refusal is about
// the record, which the previous program reads the same and does not check,
// so the start does not end to restore it. It is SAFE, naming why, and the
// rollback stays armed for the operator's restart. NOR IS IT STARTED AGAIN
// UNASKED, on either restart path: where a
// service manager starts an ended start again the process does not end for
// it, and where nothing does (Windows) no retry is armed for it.
func TestARecordWhoseConstitutionThePlatformDidNotSignBootsSafeUnderAnArmedRollback(t *testing.T) {
	if ranWithPrivateUpdateTarget(t) {
		return
	}
	for _, restarted := range []bool{true, false} {
		t.Run(fmt.Sprintf("an ended start is started again: %v", restarted), func(t *testing.T) {
			prev := endedStartsRestart
			t.Cleanup(func() { endedStartsRestart = prev })
			endedStartsRestart = restarted
			bootARewrittenBirth(t, true)
		})
	}
}

func bootARewrittenBirth(t *testing.T, armed bool) {
	t.Helper()
	holdRing5AsksOff(t)
	caught := catchRetries(t)
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db")
	root := genesistest.NewRoot(t)
	res := root.Birth(t, genesis.BirthConfig{Name: "Rewritten", Ring0Bundle: root.Ring0Bundle(t), Root: root.Env,
		KeyPath: keyPath, LedgerPath: ledgerPath, DBPath: dbPath})
	var payload map[string]any
	if err := json.Unmarshal(res.BirthEvent.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	res.Ledger.Close()
	kp, err := crypto.LoadKeyPair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	rewritten := payload["ring0_content"].(string) + "\n\nAnd one law the platform never signed."
	sig, err := crypto.SignB64(kp, []byte(rewritten))
	if err != nil {
		t.Fatal(err)
	}
	payload["ring0_content"], payload["ring0_identity_sig"] = rewritten, sig
	if err := os.Remove(ledgerPath); err != nil {
		t.Fatal(err)
	}
	lg, err := ledger.NewForBirth(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lg.Append(ledger.EventRing0Genesis, 0, payload, kp); err != nil {
		t.Fatal(err)
	}
	lg.Close()
	os.Remove(dbPath)
	if armed {
		// An update installed this program and it has not completed a boot:
		// the previous program and its sum beside the record, as the
		// updater leaves them (could_not_start_test.go).
		armedUpdate(t, dir)
		// Armed once this start counts its attempt (updates.RollbackArmed:
		// attempts >= 1), which is the start below; read after it.
	}

	cfg := safebootConfig(t, dir, "Rewritten", keyPath, ledgerPath, dbPath)
	a := New(cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("armed=%v: the start ended instead of holding SAFE: %v", armed, err)
	}
	defer stopApp(t, a)
	reason, safe := a.SafeMode()
	if !safe || !strings.Contains(reason, "not the one the platform signed at its birth") {
		t.Fatalf("armed=%v: a record whose constitution the platform did not sign booted safe=%v (%q); want SAFE naming it", armed, safe, reason)
	}
	// The start counted its attempt, so the rollback was armed while it
	// ran (the case shows something), and SAFE left it armed for the
	// operator's restart.
	if armed && !updates.RollbackArmed(dir) {
		t.Fatal("after the SAFE start the update's rollback is not armed: either it never was, and the case shows nothing, or SAFE disarmed it")
	}
	if len(caught.delays) != 0 || strings.Contains(reason, "tried again") {
		t.Fatalf("armed=%v: A CONSTITUTION REFUSAL WAS STARTED AGAIN UNASKED: armed %v, said %q", armed, caught.delays, reason)
	}
}

// A BIRTH WITH NO IDENTITY SIGNATURE ON ITS CONSTITUTION IS SAFE AT BOOT,
// where the constitution is installed. A constructed, tampered record: the live
// birth with its ring0_identity_sig emptied, its bundle and constitution
// the platform's. Ring0Of passes it; SealConstitution refuses it.
func TestABirthWithNoIdentitySignatureOnItsConstitutionBootsSafe(t *testing.T) {
	holdRing5AsksOff(t)
	dir := t.TempDir()
	keyPath, ledgerPath, dbPath := filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl"), filepath.Join(dir, "aii.db")
	root := genesistest.NewRoot(t)
	res := root.Birth(t, genesis.BirthConfig{Name: "Unsigned", Ring0Bundle: root.Ring0Bundle(t), Root: root.Env,
		KeyPath: keyPath, LedgerPath: ledgerPath, DBPath: dbPath})
	var payload map[string]any
	if err := json.Unmarshal(res.BirthEvent.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	res.Ledger.Close()
	kp, err := crypto.LoadKeyPair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	payload["ring0_identity_sig"] = ""
	if err := os.Remove(ledgerPath); err != nil {
		t.Fatal(err)
	}
	lg, err := ledger.NewForBirth(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lg.Append(ledger.EventRing0Genesis, 0, payload, kp); err != nil {
		t.Fatal(err)
	}
	lg.Close()
	os.Remove(dbPath)
	a := New(safebootConfig(t, dir, "Unsigned", keyPath, ledgerPath, dbPath))
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("the start ended instead of holding SAFE: %v", err)
	}
	defer stopApp(t, a)
	reason, safe := a.SafeMode()
	if !safe || !strings.Contains(reason, "the Ring 0 constitution could not be installed") {
		t.Fatalf("a birth with no identity signature booted safe=%v (%q); want SAFE at the seal", safe, reason)
	}
	t.Logf("SAFE: %s", reason)
}
