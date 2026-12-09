package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

// recordingProjection is the store, recording the bytes admission validated.
type recordingProjection struct {
	*store.Store
	validated []byte
}

func (p *recordingProjection) ValidateEvent(t ledger.EventType, ring int, payload []byte) error {
	p.validated = append([]byte(nil), payload...)
	return p.Store.ValidateEvent(t, ring, payload)
}

// screenCase is one synthetic value of a kind.
type screenCase struct {
	kind  secretscreen.Kind
	value string
}

// screenCases are one synthetic value of each kind, built at run time; held is the synthetic
// value the door's held set holds, which has no shape.
func screenCases() (cases []screenCase, held string) {
	held = "Zx" + strings.Repeat("qWeRtY", 5) // 32 letters, no shape
	return []screenCase{
		{secretscreen.KindAPIKey, "sk-ant-api03-" + strings.Repeat("Ap1", 10)},
		{secretscreen.KindAPIKey, "AKIA" + strings.Repeat("K3", 8)},
		{secretscreen.KindPrivateKey, "-----BEGIN " + "PRIVATE KEY-----\nMC4CAQAwBQYDK2Vw" + strings.Repeat("Pk", 12) + "\n-----END PRIVATE KEY-----"},
		{secretscreen.KindBearer, "Bearer " + strings.Repeat("Br9", 9)},
		{secretscreen.KindCard, "4111 1111 1111 1111"},
		{secretscreen.KindHeld, held},
	}, held
}

// NOTHING IS SIGNED WITH A SECRET IN IT.
// Each shape, and the held set's synthetic value, in a note appended through the door under the
// current model and a per-call one: the record read back from the ledger file holds the marker in
// the signed payload and the value in no byte; the bytes admission validated are the bytes signed;
// the chain verifies under the identity's key; and the log names the field and the kind, never the
// value.
func TestNothingIsSignedWithASecretInIt(t *testing.T) {
	cases, held := screenCases()
	for _, model := range []string{"", "per-call-model"} {
		for i, c := range cases {
			dir, kp, lg := newAdmissionLedger(t)
			lg.SetModelID("current-model")
			st := &recordingProjection{Store: newAdmissionStore(t, dir)}
			door := &ledgerAdapter{Ledger: lg, kp: kp, st: st, held: func() secretscreen.HeldSet { return secretscreen.Held(held) }}
			logs := logsink.CaptureForTest(t)

			evt, hits, err := door.AppendTelling(ledger.EventExperienceCreate, 3,
				map[string]any{"id": "e1", "content": "pasted: " + c.value + " (by mistake)"}, model)
			if err != nil {
				t.Fatalf("%s %d: %v", c.kind, i, err)
			}
			if len(hits) != 1 || hits[0] != (secretscreen.Hit{Field: "content", Kind: c.kind}) {
				t.Errorf("%s %d: hits %+v", c.kind, i, hits)
			}
			raw, err := os.ReadFile(lg.Path())
			if err != nil {
				t.Fatal(err)
			}
			esc, _ := json.Marshal(c.value) // as the record writes a string: a newline as \n
			for _, part := range []string{c.value, string(esc[1 : len(esc)-1]), c.value[len(c.value)-12:]} {
				if bytes.Contains(raw, []byte(part)) {
					t.Errorf("%s %d: the record holds the value", c.kind, i)
				}
			}
			events, err := ledger.ReadAll(lg.Path())
			if err != nil || len(events) != 1 {
				t.Fatalf("%s %d: read back: %v", c.kind, i, err)
			}
			var p map[string]any
			if err := json.Unmarshal(events[0].Payload, &p); err != nil {
				t.Fatal(err)
			}
			wantModel := "current-model"
			if model != "" {
				wantModel = model
			}
			if p["content"] != "pasted: "+secretscreen.Marker(c.kind)+" (by mistake)" || p["model_id"] != wantModel {
				t.Errorf("%s %d: the signed payload: %s", c.kind, i, events[0].Payload)
			}
			if !bytes.Equal(st.validated, events[0].Payload) || !bytes.Equal(evt.Payload, events[0].Payload) {
				t.Errorf("%s %d: admission validated other bytes than were signed", c.kind, i)
			}
			if _, err := ledger.VerifyChain(lg.Path(), kp.PublicKeyBytes(), nil); err != nil {
				t.Errorf("%s %d: the chain does not verify: %v", c.kind, i, err)
			}
			said := logs.String()
			if !strings.Contains(said, "removed before it was signed: "+hits[0].String()+", record 1 (experience.create)") {
				t.Errorf("%s %d: the log: %q", c.kind, i, said)
			}
			if strings.Contains(said, c.value[len(c.value)-12:]) {
				t.Errorf("%s %d: the log holds the value", c.kind, i)
			}
		}
	}
}

// A MEMBER'S NAME THAT IS A SECRET never reaches a word the door says. The screen replaces the name before admission, so the type's refusal of a member it does
// not declare names the marker; the refusal holds no part of the name, and the record is
// byte-unchanged.
func TestAMembersNameThatIsASecretIsNeverSaid(t *testing.T) {
	dir, kp, lg := newAdmissionLedger(t)
	door := &ledgerAdapter{Ledger: lg, kp: kp, st: newAdmissionStore(t, dir)}
	if _, err := door.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e0", "content": "before"}, ""); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(lg.Path())
	if err != nil {
		t.Fatal(err)
	}
	key := "sk-ant-api03-" + strings.Repeat("Ky5", 10)
	_, _, err = door.AppendTelling(ledger.EventExperienceCreate, 3,
		json.RawMessage(`{"content":"a note","id":"e1","`+key+`":9223372036854775807}`), "")
	var undeclared *ledger.UndeclaredMemberError
	if !errors.Is(err, store.ErrRefused) || !errors.As(err, &undeclared) || undeclared.Member != secretscreen.Marker(secretscreen.KindAPIKey) {
		t.Fatalf("refusal: %v", err)
	}
	if strings.Contains(err.Error(), "Ky5Ky5") || strings.Contains(err.Error(), "sk-ant") {
		t.Fatalf("the refusal says the name: %v", err)
	}
	after, _ := os.ReadFile(lg.Path())
	if !bytes.Equal(before, after) {
		t.Fatal("the record moved")
	}
}

// A MODEL STAMP WITH A SECRET IN IT REFUSES AT THE DOOR (revision 6 item 2, revision 8 item 3),
// current and per call, a shape or the held value with no shape; the record is byte-unchanged; an
// ordinary model with that value still held is signed as it is.
func TestAModelStampWithASecretRefusesAtTheDoor(t *testing.T) {
	_, held := screenCases()
	for _, c := range []struct{ how, current, perCall string }{
		{"a current model with a key's shape", "sk-ant-api03-" + strings.Repeat("Cm2", 10), ""},
		{"a per-call model with a key's shape", "claude-opus-5-5", "sk-ant-api03-" + strings.Repeat("Pc3", 10)},
		{"a per-call model that is the held value", "claude-opus-5-5", held},
		{"a current model holding the held value", "provider/" + held, ""},
	} {
		dir, kp, lg := newAdmissionLedger(t)
		door := &ledgerAdapter{Ledger: lg, kp: kp, st: newAdmissionStore(t, dir), held: func() secretscreen.HeldSet { return secretscreen.Held(held) }}
		if _, err := door.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e0", "content": "before"}, ""); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(lg.Path())
		if err != nil {
			t.Fatal(err)
		}
		lg.SetModelID(c.current)
		_, err = door.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e1", "content": "a note"}, c.perCall)
		if !errors.Is(err, secretscreen.ErrRefused) || !errors.Is(err, store.ErrRefused) {
			t.Errorf("%s: %v", c.how, err)
		}
		after, _ := os.ReadFile(lg.Path())
		if !bytes.Equal(before, after) {
			t.Errorf("%s: the record moved", c.how)
		}
	}
	dir, kp, lg := newAdmissionLedger(t)
	door := &ledgerAdapter{Ledger: lg, kp: kp, st: newAdmissionStore(t, dir), held: func() secretscreen.HeldSet { return secretscreen.Held(held) }}
	evt, err := door.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "e1", "content": "a note"}, "anthropic/claude-opus-5-5-20261101")
	if err != nil || !bytes.Contains(evt.Payload, []byte(`"model_id":"anthropic/claude-opus-5-5-20261101"`)) {
		t.Fatalf("an ordinary model: %v %s", err, evt.Payload)
	}
}

// THE WITNESS RECEIPT IS NEVER REWRITTEN (revision 5 item 4): a receipt with a secret's shape in a
// text field refuses at appendHead and nothing is appended; a clean head lands through the screen
// and the record verifies with its outer signatures and its witness's signature each checked.
func TestAShapedReceiptRefusesAndACleanHeadVerifies(t *testing.T) {
	f := newSealedFixture(t)
	head := f.bootAndAnchor(t)
	heads, err := witness.LoadHeadVerifier(filepath.Dir(f.ledgerPath), f.platform.Env)
	if err != nil {
		t.Fatal(err)
	}
	n, _, err := genesis.VerifySelfContainedWith(f.ledgerPath, heads)
	if err != nil || uint64(n) != head || heads.Verified() != 1 {
		t.Fatalf("the clean head: n=%d head=%d verified=%d err=%v", n, head, heads.Verified(), err)
	}

	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, a)
	before := a.door.LastSeq()
	r := witness.WitnessReceipt{IdentityID: "did:aiii:identity:sha256:" + strings.Repeat("d", 64), PreviousWitnessedLedgerOrdinal: int64(head) - 1,
		PreviousWitnessedLedgerHash: strings.Repeat("b", 64), LedgerOrdinal: int64(before), LedgerHash: strings.Repeat("a", 64),
		WitnessedAt:      time.Now().UTC().Format(time.RFC3339) + " AKIA" + strings.Repeat("R4", 8),
		WitnessSignature: witness.SignatureEntry{SigB64: strings.Repeat("c2ln", 20)}}
	_, err = (witnessMinter{door: a.door}).MintWitnessed(r, "aiii_witness_screen")
	var refused *secretscreen.RefusedError
	if !errors.As(err, &refused) || refused.Field != "receipt.witnessed_at" || refused.Kind != secretscreen.KindAPIKey {
		t.Fatalf("a shaped receipt: %v", err)
	}
	if a.door.LastSeq() != before {
		t.Fatalf("the record moved: %d → %d", before, a.door.LastSeq())
	}
}

// A MEMBER NAMED TWICE IS REFUSED AT THE DOOR BY ITS DEPTH:
// carried as raw JSON, at the top and nested, under the current model, a per-call one and none.
// The writing caller sees store.ErrRefused, canonicaljson.ErrDuplicateMember and
// ErrCanonicalJSONInvalid, all three through errors.Is; neither the refusal nor the log holds any
// of the name (a synthetic api key's shape); the record is byte-unchanged. A verb cannot carry
// one: a tool call's arguments are decoded into a map before any verb reads them.
func TestAMemberNamedTwiceIsRefusedAtTheDoorByItsDepth(t *testing.T) {
	name := "sk-ant-api03-" + strings.Repeat("Dd4", 10)
	for _, payload := range []string{
		`{"content":"a","id":"e1","` + name + `":1,"` + name + `":2}`,
		`{"content":"a","id":"e1","raw":{"` + name + `":1,"` + name + `":2}}`,
	} {
		for _, model := range []string{"current", "per-call", ""} {
			dir, kp, lg := newAdmissionLedger(t)
			if model == "current" {
				lg.SetModelID("current-model")
			}
			door := &ledgerAdapter{Ledger: lg, kp: kp, st: newAdmissionStore(t, dir)}
			logs := logsink.CaptureForTest(t)
			perCall := ""
			if model == "per-call" {
				perCall = "per-call-model"
			}
			_, err := door.Append(ledger.EventExperienceCreate, 3, json.RawMessage(payload), perCall)
			if !errors.Is(err, store.ErrRefused) || !errors.Is(err, canonicaljson.ErrDuplicateMember) || !errors.Is(err, canonicaljson.ErrCanonicalJSONInvalid) {
				t.Errorf("model %q: %v", model, err)
				continue
			}
			if strings.Contains(err.Error()+logs.String(), "Dd4") || strings.Contains(err.Error()+logs.String(), "sk-ant") {
				t.Errorf("model %q: the refusal or the log holds the name: %v", model, err)
			}
			if lg.LastSeq() != 0 {
				t.Errorf("model %q: appended", model)
			}
		}
	}
}

// THE HELD SET IS WHAT THE HOST HOLDS (revision 5 item 3; the inventory in the settle): the active
// provider's own key, the variable its entry names, the dashboard access token and its sign-in
// cookie value, each synthetic and without a shape, each removed from a note as a held secret.
// And the live boot's door asks it: a value put where the host holds the dashboard token after
// the boot is removed from a note appended through the boot's own door.
func TestTheHeldSetIsWhatTheHostHolds(t *testing.T) {
	own := "ProviderKeyWithNoShape" + strings.Repeat("q", 12)
	fromEnv := "EnvKeyWithNoShape" + strings.Repeat("w", 12)
	token := "DashboardTokenWithNoShape" + strings.Repeat("e", 12)
	t.Setenv("AII_TEST_SCREEN_KEY", fromEnv)
	sum := sha256.Sum256([]byte(token))
	cookie := hex.EncodeToString(sum[:])
	for _, c := range []struct {
		how   string
		entry providerEntry
		value string
	}{
		{"the entry's own key", providerEntry{Name: "synthetic", APIKey: own}, own},
		{"the variable the entry names", providerEntry{Name: "synthetic", APIKeyEnv: "AII_TEST_SCREEN_KEY"}, fromEnv},
		{"the dashboard token", providerEntry{Name: "synthetic"}, token},
		{"the sign-in cookie's value", providerEntry{Name: "synthetic"}, cookie},
	} {
		a := &App{}
		a.providers.runtime.activeProvider = c.entry
		a.dash.dashboardAccessToken = token
		dir, kp, lg := newAdmissionLedger(t)
		door := &ledgerAdapter{Ledger: lg, kp: kp, st: newAdmissionStore(t, dir), held: a.heldSecrets}
		_, hits, err := door.AppendTelling(ledger.EventExperienceCreate, 3, map[string]any{"id": "e1", "content": "it is " + c.value + "."}, "")
		if err != nil || len(hits) != 1 || hits[0].Kind != secretscreen.KindHeld {
			t.Errorf("%s: %v %+v", c.how, err, hits)
		}
		raw, _ := os.ReadFile(lg.Path())
		if bytes.Contains(raw, []byte(c.value)) {
			t.Errorf("%s: the record holds it", c.how)
		}
	}

	f := newSealedFixture(t)
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, a)
	a.dash.mu.Lock()
	kept := a.dash.dashboardAccessToken
	a.dash.dashboardAccessToken = token
	a.dash.mu.Unlock()
	defer func() { a.dash.mu.Lock(); a.dash.dashboardAccessToken = kept; a.dash.mu.Unlock() }()
	evt, err := a.door.Append(ledger.EventExperienceCreate, 3, map[string]any{"id": "exp_held_wiring", "content": "token " + token}, "")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(evt.Payload, []byte(token)) || !bytes.Contains(evt.Payload, []byte(secretscreen.Marker(secretscreen.KindHeld))) {
		t.Fatalf("the boot's door does not ask the held set: %s", evt.Payload)
	}
}

// EVERY DOOR THE PRODUCT BUILDS ASKS THE HELD SET. The SAFE boot's door can be
// shown by no append: SAFE refuses the note verb before it reaches the door, a conversation
// turn writes nothing, and the record's last sequence stays where it was, so no record of a
// held value is ever screened there to be observed. What can be shown is how each door is
// built. This reads every non-test file of this package as source and requires each
// ledgerAdapter it constructs to name held as a.heldSecrets: the live boot's in boot.go and the
// SAFE boot's in safeboot.go, both of which must be found. A door built without it, as
// safeboot.go's was before the screen, fails here.
func TestEveryDoorTheProductBuildsAsksTheHeldSet(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := map[string]int{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if id, ok := lit.Type.(*ast.Ident); !ok || id.Name != "ledgerAdapter" {
				return true
			}
			found[name]++
			held := ""
			for _, el := range lit.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "held" {
					if sel, ok := kv.Value.(*ast.SelectorExpr); ok {
						if x, ok := sel.X.(*ast.Ident); ok {
							held = x.Name + "." + sel.Sel.Name
						}
					}
				}
			}
			if held != "a.heldSecrets" {
				t.Errorf("%s: a door built with held %q, not a.heldSecrets", fset.Position(lit.Pos()), held)
			}
			return true
		})
	}
	for _, want := range []string{"boot.go", "safeboot.go"} {
		if found[want] == 0 {
			t.Errorf("no door found in %s (found %v): the guard would pass on nothing", want, found)
		}
	}
}

// THE LIVE BIRTH PASSES THE SCREEN UNTOUCHED: a birth made as
// every birth is made, with the live constitution and its signed bundle, has nothing the screen
// finds, neither to remove nor in a field never rewritten; nor does a note of the ledger's own
// ids, digests and times.
func TestTheLiveBirthPassesTheScreen(t *testing.T) {
	dir := t.TempDir()
	_, ledgerPath, _ := birthFixture(t, dir, "Mira")
	events, err := ledger.ReadAll(ledgerPath)
	if err != nil || len(events) == 0 || events[0].Type != ledger.EventRing0Genesis {
		t.Fatalf("rig: %v", err)
	}
	for _, evt := range events {
		removed, kept, err := secretscreen.Find(evt.Type, evt.Payload, secretscreen.HeldSet{})
		if err != nil || len(removed) != 0 || len(kept) != 0 {
			t.Errorf("record %d (%s): %v %+v %+v", evt.Seq, evt.Type, err, removed, kept)
		}
	}
}
