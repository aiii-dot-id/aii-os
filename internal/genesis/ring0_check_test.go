package genesis_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/rootlist"
)

// The tests here hold birth Ring 0 verification to real bytes only (the operator's rule of
// 2026-09-19, genesistest.go: no fabricated RING0): every signature checked
// is the platform's own, from the live fetch the tree's test seam makes.
// What differs between cases is the record around the bundle, or the
// bundle in the wrong place, never a signature made here.

// liveBirthPayload is a real birth's record, as Birth wrote it, decoded to
// its members so a case can change one.
func liveBirthPayload(t *testing.T) map[string]any {
	t.Helper()
	root := genesistest.NewRoot(t)
	dir := t.TempDir()
	res, err := genesis.Birth(&genesis.BirthConfig{
		Name: "Checked", Ring0Bundle: root.Ring0Bundle(t), Root: root.Env,
		KeyPath: filepath.Join(dir, "identity.sec"), LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Ledger.Close()
	var m map[string]any
	if err := json.Unmarshal(res.BirthEvent.Payload, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func check(t *testing.T, m map[string]any, roots []rootlist.Root) (bool, error) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return genesis.CheckRing0PayloadUnder(raw, roots)
}

// A REAL BIRTH VERIFIES, AND A RECORD THAT IS NOT WHAT THE PLATFORM SIGNED
// DOES NOT. Each refusal below loaded cleanly before: nothing
// read the bundle after birth. Every case is a change to a real birth
// record, the shape every tagged build writes.
func TestTheRecordsConstitutionIsHeldToThePlatformsSignature(t *testing.T) {
	m := liveBirthPayload(t)
	listed := genesis.PinnedRoots().Roots()
	if signed, err := check(t, m, listed); err != nil || !signed {
		t.Fatalf("a real birth: %v, %v; want platform-signed and verified", signed, err)
	}
	// Another of the platform's real artifacts, signed by the same root but
	// not a Ring 0 bundle: the live bootstrap domain-key bundle.
	other, _, _ := genesistest.NewRoot(t).BootstrapArtifacts(t)
	for name, c := range map[string]struct {
		change func(map[string]any)
		says   string
	}{
		"the constitution changed by one byte":     {func(m map[string]any) { m["ring0_content"] = m["ring0_content"].(string) + " " }, "differs from the one its bundle signs"},
		"the digest it keeps is not its bundle's":  {func(m map[string]any) { m["ring0_bundle_payload_sha"] = strings.Repeat("0", 64) }, "is not its bundle's"},
		"a bundle that is not base64":              {func(m map[string]any) { m["ring0_bundle_b64"] = "not base64 !" }, "not base64"},
		"another kind of the platform's artifacts": {func(m map[string]any) { m["ring0_bundle_b64"] = base64.StdEncoding.EncodeToString(other) }, "verifies under no root"},
		"a provenance that is not platform_bundle": {func(m map[string]any) { m["ring0_provenance"] = "local_unsigned" }, "is not platform_bundle"},
		"a bundle with no provenance":              {func(m map[string]any) { delete(m, "ring0_provenance") }, "is not platform_bundle"},
		// a birth record without a bundle is refused, saying so.
		"no bundle": {func(m map[string]any) { m["ring0_bundle_b64"] = "" }, "keeps no platform bundle"},
		"no bundle members": {func(m map[string]any) {
			delete(m, "ring0_bundle_b64")
			delete(m, "ring0_bundle_payload_sha")
			delete(m, "ring0_provenance")
		}, "keeps no platform bundle"},
	} {
		cm := cloneMembers(m)
		c.change(cm)
		if signed, err := check(t, cm, listed); !errors.Is(err, genesis.ErrRing0NotPlatforms) || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, %v; want refused, as SAFE refuses it, saying %q", name, signed, err, c.says)
		}
	}
}

// A TEST'S RECORD IS NOT A BIRTH TO A SHIPPED BINARY: the corpus's
// "fixture" and a hand-made record's empty provenance load in a test
// binary only, and are refused by a shipped one as records with no bundle.
func TestAShippedBinaryRefusesATestsRecord(t *testing.T) {
	m := liveBirthPayload(t)
	for _, p := range []string{"fixture", ""} {
		c := cloneMembers(m)
		c["ring0_provenance"] = p
		delete(c, "ring0_bundle_b64")
		undo := genesis.SetFixtureAllowed(true)
		if signed, err := check(t, c, genesis.PinnedRoots().Roots()); err != nil || signed {
			t.Errorf("provenance %q in a test binary: %v, %v; want loaded, not platform-signed", p, signed, err)
		}
		undo()
		undo = genesis.SetFixtureAllowed(false)
		if _, err := check(t, c, genesis.PinnedRoots().Roots()); !errors.Is(err, genesis.ErrRing0NotPlatforms) || !strings.Contains(err.Error(), "keeps no platform bundle") {
			t.Errorf("provenance %q in a shipped binary: %v; want refused as a record with no bundle", p, err)
		}
		undo()
	}
}

// WHAT IS SEALED IS WHAT WAS CHECKED. Ring0Of
// takes the birth the verifying walk read, and builds the constitution
// from the members the check compared, by their exact names: one reading,
// one decoder. Go's struct decoder also matches a member spelled another
// way (case and Unicode folding, the last match winning); the ledger's
// canonical key order puts every such spelling of ring0_content before the
// exact one, so the two decoders agreed on the text, but they could differ
// on members with an "s" (U+017F folds to it). Here the other spelling
// comes after the exact one, which no canonical record carries, and the
// sealed text is still the one checked.
func TestRing0OfSealsTheConstitutionItChecked(t *testing.T) {
	root := genesistest.NewRoot(t)
	dir := t.TempDir()
	res, err := genesis.Birth(&genesis.BirthConfig{
		Name: "OnDisk", Ring0Bundle: root.Ring0Bundle(t), Root: root.Env,
		KeyPath: filepath.Join(dir, "identity.sec"), LedgerPath: filepath.Join(dir, "ledger.jsonl"), DBPath: filepath.Join(dir, "aii.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Ledger.Close()
	var m map[string]any
	if err := json.Unmarshal(res.BirthEvent.Payload, &m); err != nil {
		t.Fatal(err)
	}
	laws := m["ring0_content"].(string)
	rc, signed, err := genesis.Ring0Of(res.BirthEvent, genesis.PinnedRoots())
	if err != nil || !signed || rc.Content != laws || rc.Signature != m["ring0_identity_sig"] || rc.SourceSeq != res.BirthEvent.Seq {
		t.Fatalf("the birth: %v, %v, %+v; want platform-verified, sealing its own text", signed, err, rc)
	}
	// The other spelling, after the exact one.
	raw := strings.TrimSuffix(string(res.BirthEvent.Payload), "}") + `,"RING0_CONTENT":"Another law."}`
	evt := *res.BirthEvent
	evt.Payload = json.RawMessage(raw)
	rc, signed, err = genesis.Ring0Of(&evt, genesis.PinnedRoots())
	if err != nil || !signed || rc.Content != laws {
		t.Fatalf("beside another spelling: %v, %v, content %q; want the checked text sealed", signed, err, rc.Content)
	}
	if _, _, err := genesis.Ring0Of(nil, genesis.PinnedRoots()); err == nil {
		t.Fatal("a ledger with no birth checked clean")
	}
}

func cloneMembers(m map[string]any) map[string]any {
	c := make(map[string]any, len(m))
	for k, v := range m {
		c[k] = v
	}
	return c
}

// AII VERIFY CHECKS THE IDENTITY'S SIGNATURE ON ITS CONSTITUTION, AS BOOT'S
// SEAL DOES. A live birth whose ring0_identity_sig
// is another key's signature over the same laws: the chain verifies (every
// record is signed by the identity's key), the platform's bundle verifies,
// and boot refuses it at SealConstitution. Before this, aii verify said
// VERIFIED.
func TestVerifyRefusesAConstitutionTheIdentityDidNotSign(t *testing.T) {
	root := genesistest.NewRoot(t)
	dir := t.TempDir()
	keyPath, ledgerPath := filepath.Join(dir, "identity.sec"), filepath.Join(dir, "ledger.jsonl")
	res, err := genesis.Birth(&genesis.BirthConfig{
		Name: "Unsigned", Ring0Bundle: root.Ring0Bundle(t), Root: root.Env,
		KeyPath: keyPath, LedgerPath: ledgerPath, DBPath: filepath.Join(dir, "aii.db"),
	})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(res.BirthEvent.Payload, &m); err != nil {
		t.Fatal(err)
	}
	res.Ledger.Close()
	if out, errOut, code := genesis.VerifyCommand(ledgerPath, nil, witnessBeside); code != genesis.ExitVerified || !strings.Contains(out, "Ring 0: platform-signed and verified") {
		t.Fatalf("the birth as written: %d %q %q", code, out, errOut)
	}
	kp, err := crypto.LoadKeyPair(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	other, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	otherSig, err := crypto.SignB64(other, []byte(m["ring0_content"].(string)))
	if err != nil {
		t.Fatal(err)
	}
	// Another key's signature, and none at all.
	for what, sig := range map[string]string{"another key's signature": otherSig, "no signature": ""} {
		m["ring0_identity_sig"] = sig
		if err := os.Remove(ledgerPath); err != nil {
			t.Fatal(err)
		}
		lg, err := ledger.NewForBirth(ledgerPath)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := lg.Append(ledger.EventRing0Genesis, 0, m, kp); err != nil {
			t.Fatal(err)
		}
		lg.Close()
		out, errOut, code := genesis.VerifyCommand(ledgerPath, nil, witnessBeside)
		if code != genesis.ExitRefused || !strings.Contains(errOut, "the identity's signature on its constitution does not verify") {
			t.Errorf("%s on the constitution: %d %q %q; want refused, naming it", what, code, out, errOut)
		}
		t.Logf("%s: %s", what, strings.TrimSpace(errOut))
	}
}

// THE TWO REFUSALS REMOVED FROM GENESIS STILL REFUSE THEIR RECORDS, ELSEWHERE. Each
// record below is a constructed, tampered one: no writer made it.
// - An empty constitution beside a real bundle is not the bundle's laws:
// refused at the comparison (lawsAre), "differs from the one its bundle
// signs".
// - A payload with no laws, or empty ones, is no constitution to match.
// (A real such bundle would need the platform to sign it; the payload
// here is unsigned JSON standing for the verified one.)
// - An empty identity signature beside a matching constitution passes this
// check and is refused where the constitution is installed: by aii
// verify here (crosscheck.go, ring.VerifySignature), and by boot's
// SealConstitution in internal/app.
func TestTheRemovedRefusalsRecordsAreStillRefused(t *testing.T) {
	m := liveBirthPayload(t)
	c := cloneMembers(m)
	c["ring0_content"] = ""
	if _, err := check(t, c, genesis.PinnedRoots().Roots()); !errors.Is(err, genesis.ErrRing0NotPlatforms) || !strings.Contains(err.Error(), "differs from the one its bundle signs") {
		t.Errorf("an empty constitution beside a real bundle: %v; want refused at the comparison", err)
	}
	for _, payload := range []string{`{"kind":"ring0","ordinal":1}`, `{"laws":""}`} {
		for _, content := range []string{"", "Some laws."} {
			if err := genesis.LawsAre(json.RawMessage(payload), content); !errors.Is(err, genesis.ErrRing0NotPlatforms) || !strings.Contains(err.Error(), "differs from the one its bundle signs") {
				t.Errorf("payload %s against %q: %v; want refused at the comparison", payload, content, err)
			}
		}
	}
	if err := genesis.LawsAre(json.RawMessage(`{"laws":"Some laws."}`), "Some laws."); err != nil {
		t.Errorf("the positive control, equal laws: %v", err)
	}
	c = cloneMembers(m)
	c["ring0_identity_sig"] = ""
	if signed, err := check(t, c, genesis.PinnedRoots().Roots()); err != nil || !signed {
		t.Fatalf("an empty identity signature beside a matching constitution: %v, %v; this check does not judge it", signed, err)
	}
}
