package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/continuity/continuitytest"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

type gateState struct {
	mu          sync.Mutex
	closed      bool
	refuseAdmit bool
	admissions  int
}

func (s *gateState) set(closed bool) {
	s.mu.Lock()
	s.closed = closed
	s.mu.Unlock()
}

type testGate struct {
	state    *gateState
	mu       sync.Mutex
	admitted bool
}

func (g *testGate) Admit(context.Context) error {
	g.state.mu.Lock()
	refuse := g.state.refuseAdmit
	g.state.admissions++
	g.state.mu.Unlock()
	if refuse {
		return errors.New("the test refused admission")
	}
	g.mu.Lock()
	g.admitted = true
	g.mu.Unlock()
	return nil
}

func (g *testGate) Open() error {
	g.mu.Lock()
	admitted := g.admitted
	g.mu.Unlock()
	if !admitted {
		return errors.New("the installed program has not been admitted in this process")
	}
	g.state.mu.Lock()
	defer g.state.mu.Unlock()
	if g.state.closed {
		return errors.New("the test closed the gate")
	}
	return nil
}

func withTestGate(t *testing.T) *gateState {
	t.Helper()
	s := &gateState{}
	was := producerGateFor
	producerGateFor = func(string) (witness.ProducerGate, error) { return &testGate{state: s}, nil }
	t.Cleanup(func() { producerGateFor = was })
	return s
}

type headSeen struct {
	seq     uint64
	receipt map[string]any
	context json.RawMessage
}

func headsIn(t *testing.T, ledgerPath string) []headSeen {
	t.Helper()
	var out []headSeen
	if err := ledger.Stream(ledgerPath, func(evt *ledger.Event) error {
		if evt.Type != ledger.EventSystemWitnessed {
			return nil
		}
		var p struct {
			Receipt map[string]any  `json:"receipt"`
			Context json.RawMessage `json:"context"`
		}
		if err := json.Unmarshal(evt.Payload, &p); err != nil {
			return err
		}
		out = append(out, headSeen{seq: evt.Seq, receipt: p.Receipt, context: p.Context})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (f *sealedFixture) pass(t *testing.T, id string, during func(*App)) (string, error) {
	t.Helper()
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("boot: %v", err)
	}
	defer stopApp(t, a)
	if reason, safe := a.SafeMode(); safe {
		t.Fatalf("the boot is SAFE: %s", reason)
	}
	appendFixtureEvent(t, a, f.keyPath, id)
	if during != nil {
		during(a)
	}
	err := a.anchorer.CheckAndAnchor()
	st, serr := a.continuityState()
	if serr != nil {
		t.Fatal(serr)
	}
	return st.WitnessForm, err
}

func operationStands(t *testing.T, dir string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(dir, witness.OperationFileName))
	return err == nil
}

func TestAContextRequestIsMintedAsAContextHead(t *testing.T) {
	withTestGate(t)
	f := newSealedFixture(t)
	f.witness.SpeaksContext(131072)
	f.bootAndAnchor(t)

	if hs := headsIn(t, f.ledgerPath); len(hs) != 1 || hs[0].context == nil || !strings.Contains(string(hs[0].context), `"expected_head":null`) ||
		hs[0].receipt["previous_witnessed_ledger_ordinal"] != float64(-1) {
		t.Fatalf("THE FIRST ENROLMENT IS NOT A CONTEXT HEAD EXPECTING NOTHING: %+v", hs)
	}
	form, err := f.pass(t, "exp_context", nil)
	if err != nil {
		t.Fatalf("the producing pass: %v", err)
	}
	if form != "" {
		t.Fatalf("the strip says the older form after a context head: %q", form)
	}
	hs := headsIn(t, f.ledgerPath)
	last := hs[len(hs)-1]
	if len(hs) != 2 || last.context == nil || last.receipt["context_sha256"] == nil {
		t.Fatalf("THE PRODUCING PASS MINTED NO CONTEXT HEAD: %+v", hs)
	}
	digest, err := witness.ContextDigest(last.context)
	if err != nil || digest != last.receipt["context_sha256"] {
		t.Fatalf("the head's context digests to %s (%v), its receipt signs %v", digest, err, last.receipt["context_sha256"])
	}
	bodies := f.witness.Bodies()
	if !strings.Contains(string(bodies[len(bodies)-1]), `"context":`) {
		t.Fatalf("the body that left carries no context: %s", bodies[len(bodies)-1])
	}
	if operationStands(t, f.dir) {
		t.Fatal("the operation file outlived its head")
	}
	if _, err := f.pass(t, "exp_boots", nil); err != nil {
		t.Fatalf("the pass after a context head: %v", err)
	}
}

func TestAWitnessThatReadsNoContextIsNotAsked(t *testing.T) {
	for name, status := range map[string]func(*sealedFixture){
		"no context_v1": func(f *sealedFixture) { f.witness.SaysStatus(nil, json.RawMessage("131072")) },
		"no usable limit": func(f *sealedFixture) {
			f.witness.SaysStatus([]string{witness.FeatureContextV1}, json.RawMessage(`"131072"`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			withTestGate(t)
			f := newSealedFixture(t)
			f.bootAndAnchor(t)
			status(f)
			before := f.witness.BookmarksSeen()
			form, err := f.pass(t, "exp_held", nil)
			if err == nil || f.witness.BookmarksSeen() != before {
				t.Fatalf("A REQUEST LEFT FOR A WITNESS THAT DOES NOT SAY IT READS A CONTEXT: %v, bookmarks %d then %d", err, before, f.witness.BookmarksSeen())
			}
			if !strings.HasPrefix(form, "not asked:") {
				t.Fatalf("the strip: %q", form)
			}
		})
	}
}

func TestAClosedGateAsksInTheOlderFormAndSaysSo(t *testing.T) {
	g := withTestGate(t)
	g.set(true)
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	form, err := f.pass(t, "exp_legacy", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(form, "asked in the older form") || !strings.Contains(form, "the test closed the gate") {
		t.Fatalf("the strip: %q", form)
	}
	for _, h := range headsIn(t, f.ledgerPath) {
		if h.context != nil {
			t.Fatalf("a context head with the gate closed: %+v", h)
		}
	}
}

func TestAStatusThatDoesNotReadHoldsEveryBookmark(t *testing.T) {
	t.Run("a producer", func(t *testing.T) { statusDownHolds(t, false) })
	t.Run("a program that cannot produce", func(t *testing.T) { statusDownHolds(t, true) })
}

func statusDownHolds(t *testing.T, noGate bool) {
	t.Helper()
	if noGate {
		was := producerGateFor
		producerGateFor = func(string) (witness.ProducerGate, error) { return nil, errors.New("no gate on this machine") }
		t.Cleanup(func() { producerGateFor = was })
	} else {
		withTestGate(t)
	}
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	f.witness.StatusDown(true)
	before := f.witness.BookmarksSeen()
	form, err := f.pass(t, "exp_held", func(a *App) {})
	if err == nil || f.witness.BookmarksSeen() != before {
		t.Fatalf("A BOOKMARK LEFT WITH NO STATUS READ: %v, bookmarks %d then %d", err, before, f.witness.BookmarksSeen())
	}
	if !strings.HasPrefix(form, "not asked:") {
		t.Fatalf("the strip: %q", form)
	}
}

func TestAfterAContextHeadAWitnessThatStopsReadingOneIsNotAsked(t *testing.T) {
	withTestGate(t)
	f := newSealedFixture(t)
	f.witness.SpeaksContext(131072)
	f.bootAndAnchor(t)
	if _, err := f.pass(t, "exp_context", nil); err != nil {
		t.Fatal(err)
	}
	f.witness.SaysStatus(nil, nil)
	before := f.witness.BookmarksSeen()
	form, err := f.pass(t, "exp_after", nil)
	if err == nil || f.witness.BookmarksSeen() != before {
		t.Fatalf("AN OLDER-FORM REQUEST LEFT AFTER A CONTEXT HEAD: %v, bookmarks %d then %d", err, before, f.witness.BookmarksSeen())
	}
	if !strings.Contains(form, "does not say it reads a request's context") {
		t.Fatalf("the strip: %q", form)
	}
}

func TestTheGateClosingBetweenSendAndMintKeepsTheReceipt(t *testing.T) {
	g := withTestGate(t)
	f := newSealedFixture(t)
	f.witness.SpeaksContext(131072)
	f.bootAndAnchor(t)
	_, err := f.pass(t, "exp_context", func(a *App) {
		a.anchorer.ProduceStep = func(step string) {
			if step == "answered" {
				g.set(true)
			}
		}
	})
	if err == nil || !errors.Is(err, witness.ErrProducerHeld) {
		t.Fatalf("the pass with the gate closed at the mint: %v", err)
	}
	if hs := headsIn(t, f.ledgerPath); len(hs) != 1 {
		t.Fatalf("A HEAD WAS MINTED WITH THE GATE CLOSED: %d heads", len(hs))
	}
	if !operationStands(t, f.dir) {
		t.Fatal("the receipt was not kept")
	}
	bodies := f.witness.Bodies()
	kept := string(bodies[len(bodies)-1])

	held := f.witness.BookmarksSeen()
	if _, err := f.pass(t, "exp_still_closed", nil); err == nil || f.witness.BookmarksSeen() != held {
		t.Fatalf("A REQUEST LEFT WITH THE GATE CLOSED AND A RECEIPT KEPT: %v, bookmarks %d then %d", err, held, f.witness.BookmarksSeen())
	}
	g.set(false)
	if _, err := f.pass(t, "exp_open", nil); err != nil {
		t.Fatalf("the pass with the gate open again: %v", err)
	}

	keptHeads := 0
	for _, h := range headsIn(t, f.ledgerPath) {
		if h.context != nil && h.receipt["ledger_ordinal"] == float64(4) {
			keptHeads++
		}
	}
	if keptHeads != 1 {
		t.Fatalf("the kept receipt stands %d times, want once: %+v", keptHeads, headsIn(t, f.ledgerPath))
	}
	sentAgain := 0
	for _, b := range f.witness.Bodies() {
		if string(b) == kept {
			sentAgain++
		}
	}
	if sentAgain != 1 {
		t.Fatalf("THE KEPT REQUEST WAS SENT %d TIMES, its receipt being kept", sentAgain)
	}
	if operationStands(t, f.dir) {
		t.Fatal("the operation file outlived its head")
	}
}

var errProduceKilled = errors.New("killed by the test at a producer step")

func (f *sealedFixture) killedPass(t *testing.T, id, step string) {
	t.Helper()
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatalf("boot: %v", err)
	}
	appendFixtureEvent(t, a, f.keyPath, id)
	fired := false
	a.anchorer.ProduceStep = func(s string) {
		if s == step {
			fired = true
			panic(errProduceKilled)
		}
	}
	func() {
		defer func() {
			if v := recover(); v != nil && v != errProduceKilled {
				panic(v)
			}
		}()
		_ = a.anchorer.CheckAndAnchor()
	}()
	stopApp(t, a)
	if !fired {
		t.Fatalf("rig: the pass never came to %q", step)
	}
}

func TestAKillAtEachProducerStepLeavesOneHead(t *testing.T) {
	for _, step := range []string{"staged", "answered", "receipt", "minted"} {
		t.Run(step, func(t *testing.T) {
			withTestGate(t)
			f := newSealedFixture(t)
			f.bootAndAnchor(t)
			f.killedPass(t, "exp_killed", step)
			if !operationStands(t, f.dir) {
				t.Fatalf("rig: no operation file after a kill at %s", step)
			}
			ordinal := float64(4)
			for i := 0; i < 2; i++ {
				if _, err := f.pass(t, "exp_after_"+string(rune('a'+i)), nil); err != nil {
					t.Fatalf("start %d after the kill: %v", i, err)
				}
			}
			n := 0
			for _, h := range headsIn(t, f.ledgerPath) {
				if h.receipt["ledger_ordinal"] == ordinal {
					n++
					if h.context == nil {
						t.Fatalf("the killed request's head carries no context: %+v", h)
					}
				}
			}
			if n != 1 {
				t.Fatalf("AFTER A KILL AT %s THE RECORD HOLDS %d HEADS FOR RECORD 4: %+v", step, n, headsIn(t, f.ledgerPath))
			}
			if operationStands(t, f.dir) {
				t.Fatal("the operation file outlived its head")
			}

			var for4 []string
			for _, b := range f.witness.Bodies() {
				if strings.Contains(string(b), `"ledger_ordinal":4,`) {
					for4 = append(for4, string(b))
				}
			}
			for _, b := range for4 {
				if b != for4[0] {
					t.Fatal("A REBUILT REQUEST WAS SENT FOR RECORD 4: the bodies differ")
				}
			}
		})
	}
}

func keptBodyLength(t *testing.T, dir string) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, witness.OperationFileName))
	if err != nil {
		t.Fatal(err)
	}
	var op struct {
		Active struct {
			RequestB64 string `json:"request_b64"`
		} `json:"active"`
	}
	if err := json.Unmarshal(raw, &op); err != nil {
		t.Fatal(err)
	}
	body, err := base64.StdEncoding.DecodeString(op.Active.RequestB64)
	if err != nil {
		t.Fatal(err)
	}
	return len(body)
}

func TestACompleteRequestAtTheLimitLeavesAndOneByteOverDoesNot(t *testing.T) {
	for _, delta := range []int{1, 0, -1} {
		t.Run(fmt.Sprintf("limit %+d", delta), func(t *testing.T) {
			withTestGate(t)
			f := newSealedFixture(t)
			f.bootAndAnchor(t)
			f.killedPass(t, "exp_measure", "staged")
			n := keptBodyLength(t, f.dir)
			if err := os.Remove(filepath.Join(f.dir, witness.OperationFileName)); err != nil {
				t.Fatal(err)
			}
			f.witness.SpeaksContext(int64(n + delta))
			before := f.witness.BookmarksSeen()
			_, err := f.pass(t, "exp_at_the_limit", nil)
			switch {
			case delta >= 0 && err != nil:
				t.Fatalf("a %d-byte request under a %d-byte limit: %v", n, n+delta, err)
			case delta < 0 && !errors.Is(err, witness.ErrRequestTooLarge):
				t.Fatalf("A %d-BYTE REQUEST OVER A %d-BYTE LIMIT: %v", n, n+delta, err)
			case delta < 0 && (operationStands(t, f.dir) || f.witness.BookmarksSeen() != before):
				t.Fatalf("a request over the limit was kept (%v) or sent (%d then %d)", operationStands(t, f.dir), before, f.witness.BookmarksSeen())
			}
		})
	}
}

func operationOutcome(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, witness.OperationFileName))
	if err != nil {
		t.Fatal(err)
	}
	var op struct {
		Active struct {
			Outcome string `json:"outcome"`
		} `json:"active"`
	}
	if err := json.Unmarshal(raw, &op); err != nil {
		t.Fatal(err)
	}
	return op.Active.Outcome
}

func headsFor(t *testing.T, ledgerPath string, ordinal float64) []headSeen {
	t.Helper()
	var out []headSeen
	for _, h := range headsIn(t, ledgerPath) {
		if h.receipt["ledger_ordinal"] == ordinal {
			out = append(out, h)
		}
	}
	return out
}

func TestARecoveredReceiptIsHeldToItsOwnSigner(t *testing.T) {
	t.Run("rotated after commit", func(t *testing.T) {
		withTestGate(t)
		f := newSealedFixture(t)
		f.bootAndAnchor(t)
		keyA := f.witness.KeyID
		f.killedPass(t, "exp_killed", "answered")
		f.witness.Rotate(t, f.platform)
		if _, err := f.pass(t, "exp_after", nil); err != nil {
			t.Fatalf("the retry after a rotation: %v", err)
		}
		hs := headsFor(t, f.ledgerPath, 4)
		if len(hs) != 1 || hs[0].receipt["witness_key_id"] != keyA {
			t.Fatalf("the recovered receipt's head: %+v, want one under %s", hs, keyA)
		}
	})
	t.Run("signer not kept", func(t *testing.T) {
		withTestGate(t)
		f := newSealedFixture(t)
		f.bootAndAnchor(t)
		f.witness.Rotate(t, f.platform)
		keyB := f.witness.KeyID
		f.killedPass(t, "exp_killed", "answered")
		if err := os.Remove(filepath.Join(f.dir, witness.WitnessKeysDirName, keyB+".json")); err != nil {
			t.Fatal(err)
		}
		_, err := f.pass(t, "exp_after", nil)
		if !errors.Is(err, witness.ErrWitnessSignerUnknown) {
			t.Fatalf("a receipt whose signer is not kept here: %v", err)
		}
		if hs := headsFor(t, f.ledgerPath, 4); len(hs) != 0 {
			t.Fatalf("A RECEIPT WHOSE SIGNER IS NOT KEPT WAS MINTED: %+v", hs)
		}
		if !operationStands(t, f.dir) {
			t.Fatal("the unresolved operation was retired")
		}
	})
}

func TestARefusalCarryingTheCandidatesOwnReceiptSettlesTheOperation(t *testing.T) {
	t.Run("own receipt", func(t *testing.T) {
		withTestGate(t)
		f := newSealedFixture(t)
		f.bootAndAnchor(t)
		f.killedPass(t, "exp_killed", "answered")
		f.witness.RefusesNextWith("context_mismatch", nil)
		if _, err := f.pass(t, "exp_after", nil); err != nil {
			t.Fatalf("a refusal carrying the candidate's own receipt: %v", err)
		}
		if hs := headsFor(t, f.ledgerPath, 4); len(hs) != 1 || hs[0].context == nil {
			t.Fatalf("THE CANDIDATE'S OWN RECEIPT WAS NOT MINTED: %+v", hs)
		}
		if operationStands(t, f.dir) {
			t.Fatal("the operation file outlived its head")
		}
	})
	t.Run("another receipt", func(t *testing.T) {
		withTestGate(t)
		f := newSealedFixture(t)
		f.bootAndAnchor(t)
		older, ok := f.witness.HeldReceipt()
		if !ok {
			t.Fatal("rig: the witness holds no receipt")
		}
		f.killedPass(t, "exp_killed", "answered")
		f.witness.RefusesNextWith("context_mismatch", &older)
		_, _ = f.pass(t, "exp_after", nil)
		if hs := headsFor(t, f.ledgerPath, 4); len(hs) != 0 {
			t.Fatalf("a refusal carrying another receipt minted record 4: %+v", hs)
		}
		if !operationStands(t, f.dir) || operationOutcome(t, f.dir) != "refused:context_mismatch" {
			t.Fatalf("the operation after a refusal with another receipt: stands %v", operationStands(t, f.dir))
		}
		for _, b := range f.witness.Bodies() {
			if strings.Contains(string(b), `"ledger_ordinal":5,`) || strings.Contains(string(b), `"ledger_ordinal":6,`) {
				t.Fatalf("A NEW REQUEST LEFT WHILE THE OPERATION STOOD: %s", b)
			}
		}
	})
}

func TestASnapshotCarriesContextHeadsAndTheKeptRequestAndARestoreCarriesThemOut(t *testing.T) {
	withTestGate(t)
	f := newPrivateSealedFixture(t)
	f.bootAndAnchor(t)
	if _, err := f.pass(t, "exp_context", nil); err != nil {
		t.Fatal(err)
	}
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	appendFixtureEvent(t, a, f.keyPath, "exp_kept")
	a.anchorer.ProduceStep = func(s string) {
		if s == "staged" {
			panic(errProduceKilled)
		}
	}
	func() {
		defer func() {
			if v := recover(); v != nil && v != errProduceKilled {
				panic(v)
			}
		}()
		_ = a.anchorer.CheckAndAnchor()
	}()
	a.anchorer.ProduceStep = nil
	kept := keptBodyLength(t, f.dir)
	fixtureRecovery(t, a)
	snap, err := askedSnapshot(t, a)
	if err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	appendFixtureEvent(t, a, f.keyPath, "exp_lived_on_1")
	appendFixtureEvent(t, a, f.keyPath, "exp_lived_on_2")
	if err := askRestore(t, a, continuity.SourceSnapshot, snap.Name); err != nil {
		stopApp(t, a)
		t.Fatal(err)
	}
	stopApp(t, a)
	if _, err := f.pass(t, "exp_after_restore", nil); err != nil {
		t.Fatalf("the pass after the restore: %v", err)
	}
	if operationStands(t, f.dir) {
		t.Fatal("the restored operation was not carried out")
	}
	contextHeads := 0
	for _, h := range headsIn(t, f.ledgerPath) {
		if h.context != nil {
			contextHeads++
		}
	}
	if contextHeads < 2 {
		t.Fatalf("the restored kept request was not minted: %d context heads", contextHeads)
	}
	sameLength := 0
	for _, b := range f.witness.Bodies() {
		if len(b) == kept {
			sameLength++
		}
	}
	if sameLength == 0 {
		t.Fatal("the kept request was never sent")
	}
}

func TestTheRequestAllowanceIsSetThroughTheDoorAndAValueThatDoesNotReadRefuses(t *testing.T) {
	withTestGate(t)
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, a)
	st, err := a.applyConfigChange(map[string]any{"witness.request_bytes_max": float64(200000)})
	if err != nil || st.Witness.RequestBytesMax != 200000 {
		t.Fatalf("set: %+v %v", st.Witness, err)
	}
	if _, err := a.applyConfigChange(map[string]any{"witness.request_bytes_max": float64(65535)}); err == nil {
		t.Fatal("a value under the range was taken")
	}
	if st, err := a.applyConfigChange(map[string]any{"witness.request_bytes_max": nil}); err != nil || st.Witness.RequestBytesMax != 0 || st.Witness.RequestBytesUsual != witness.DefaultRequestBytesMax {
		t.Fatalf("cleared: %+v %v", st.Witness, err)
	}
	if _, err := a.store.DB().Exec(`INSERT INTO runtime_meta (key, value, updated_at) VALUES ('witness.request_bytes_max', 'many', '2026-11-19T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if st := a.configState(); st.Witness.RequestBytesUnread == "" {
		t.Fatalf("a stored value that does not read is not said: %+v", st.Witness)
	}
	appendFixtureEvent(t, a, f.keyPath, "exp_refused")
	before := f.witness.BookmarksSeen()
	if err := a.anchorer.CheckAndAnchor(); err == nil || f.witness.BookmarksSeen() != before || operationStands(t, f.dir) {
		t.Fatalf("A PRODUCING PASS WENT ON PAST A STORED ALLOWANCE THAT DOES NOT READ: %v, bookmarks %d then %d, file %v", err, before, f.witness.BookmarksSeen(), operationStands(t, f.dir))
	}
}

func operationBytes(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, witness.OperationFileName))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func keptRequest(t *testing.T, dir string) string {
	t.Helper()
	var op struct {
		Active struct {
			RequestB64 string `json:"request_b64"`
		} `json:"active"`
	}
	if err := json.Unmarshal([]byte(operationBytes(t, dir)), &op); err != nil {
		t.Fatal(err)
	}
	b, err := base64.StdEncoding.DecodeString(op.Active.RequestB64)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sentTimes(f *sealedFixture, body string) int {
	n := 0
	for _, b := range f.witness.Bodies() {
		if string(b) == body {
			n++
		}
	}
	return n
}

func TestAColdStartAdmitsTheGateBeforeItCarriesAKeptOperation(t *testing.T) {
	for _, step := range []string{"staged", "receipt"} {
		t.Run(step, func(t *testing.T) {
			gs := withTestGate(t)
			f := newSealedFixture(t)
			f.bootAndAnchor(t)
			f.killedPass(t, "exp_killed", step)
			body := keptRequest(t, f.dir)
			sent := sentTimes(f, body)
			gs.mu.Lock()
			gs.refuseAdmit = true
			gs.mu.Unlock()
			before := f.witness.BookmarksSeen()
			if _, err := f.pass(t, "exp_refused", nil); err == nil {
				t.Fatal("a start whose admission was refused carried the operation out")
			}
			if f.witness.BookmarksSeen() != before || len(headsFor(t, f.ledgerPath, 4)) != 0 || !operationStands(t, f.dir) {
				t.Fatalf("WITH ADMISSION REFUSED: bookmarks %d then %d, heads for record 4 %d, file %v", before, f.witness.BookmarksSeen(), len(headsFor(t, f.ledgerPath, 4)), operationStands(t, f.dir))
			}
			gs.mu.Lock()
			gs.refuseAdmit = false
			gs.mu.Unlock()
			if _, err := f.pass(t, "exp_admitted", nil); err != nil {
				t.Fatalf("the start once admitted: %v", err)
			}
			if hs := headsFor(t, f.ledgerPath, 4); len(hs) != 1 || hs[0].context == nil {
				t.Fatalf("once admitted, the kept operation's head: %+v", hs)
			}
			want := sent
			if step == "staged" {
				want++
			}
			if got := sentTimes(f, body); got != want {
				t.Fatalf("the kept request was sent %d times in all, want %d", got, want)
			}
		})
	}
}

func TestAKeptRequestIsHeldByWhatHoldsANewOne(t *testing.T) {
	for name, status := range map[string]func(*sealedFixture){
		"status down":   func(f *sealedFixture) { f.witness.StatusDown(true) },
		"no context_v1": func(f *sealedFixture) { f.witness.SaysStatus(nil, json.RawMessage("131072")) },
		"no usable limit": func(f *sealedFixture) {
			f.witness.SaysStatus([]string{witness.FeatureContextV1}, json.RawMessage(`"x"`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			withTestGate(t)
			f := newSealedFixture(t)
			f.bootAndAnchor(t)
			f.killedPass(t, "exp_killed", "staged")
			kept, body := operationBytes(t, f.dir), keptRequest(t, f.dir)
			status(f)
			before := f.witness.BookmarksSeen()
			if _, err := f.pass(t, "exp_held", nil); err == nil {
				t.Fatal("a held pass with a kept request reported no hold")
			}
			if f.witness.BookmarksSeen() != before || operationBytes(t, f.dir) != kept {
				t.Fatalf("A KEPT REQUEST LEFT, OR ITS FILE CHANGED, WHILE THE STATUS HELD IT: bookmarks %d then %d", before, f.witness.BookmarksSeen())
			}
			f.witness.StatusDown(false)
			f.witness.SpeaksContext(131072)
			if _, err := f.pass(t, "exp_back", nil); err != nil {
				t.Fatalf("the pass with the status back: %v", err)
			}
			if got := sentTimes(f, body); got != 1 {
				t.Fatalf("the kept request was sent %d times, want once and as it was", got)
			}
			if hs := headsFor(t, f.ledgerPath, 4); len(hs) != 1 {
				t.Fatalf("the kept request's head: %+v", hs)
			}
		})
	}
}

func TestAVerificationSaveSaysWhatLanded(t *testing.T) {
	withTestGate(t)
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, a)
	interval := a.configSnapshot().Witness.IntervalEvents
	if _, err := a.store.DB().Exec(`CREATE TRIGGER refuse_allowance BEFORE INSERT ON runtime_meta WHEN NEW.key = 'witness.request_bytes_max'
		BEGIN SELECT RAISE(ABORT, 'the test refuses the allowance'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := a.applyConfigChange(map[string]any{"witness.interval_events": float64(interval + 7), "witness.request_bytes_max": float64(200000)})
	if err == nil {
		t.Fatal("a save whose allowance the store refused reported success")
	}
	if got := a.configSnapshot().Witness.IntervalEvents; got != interval {
		t.Fatalf("THE INTERVAL WAS SAVED WITH THE ALLOWANCE REFUSED: %d, was %d", got, interval)
	}
	raw, rerr := os.ReadFile(a.cfg.SourcePath)
	if rerr == nil && strings.Contains(string(raw), fmt.Sprintf(`"interval_events": %d`, interval+7)) {
		t.Fatal("the interval reached the config file with the allowance refused")
	}
	if _, err := a.store.DB().Exec(`DROP TRIGGER refuse_allowance`); err != nil {
		t.Fatal(err)
	}
	if err := a.store.SetWitnessRequestBytesMax(150000, witness.MinRequestBytesMax, witness.MaxRequestBytesMax); err != nil {
		t.Fatal(err)
	}
	_, err = a.applyConfigChangeWith(map[string]any{"witness.interval_events": float64(interval + 7), "witness.request_bytes_max": float64(200000)},
		func(*Config) (bool, error) { return false, errors.New("the test refuses the file") })

	if err == nil || !strings.Contains(err.Error(), "witness.request_bytes_max was saved and is in force (200000 bytes)") || !strings.Contains(err.Error(), "the rest of this change was not saved") {
		t.Fatalf("A PARTIAL SAVE WAS NOT SAID AS ONE: %v", err)
	}
	if n, stated, err := a.store.WitnessRequestBytesMax(witness.DefaultRequestBytesMax, witness.MinRequestBytesMax, witness.MaxRequestBytesMax); err != nil || !stated || n != 200000 {
		t.Fatalf("the allowance said as saved is not the one in force: %d stated %v err %v", n, stated, err)
	}
	if got := a.configSnapshot().Witness.IntervalEvents; got != interval {
		t.Fatalf("the interval, said as not saved, is %d, was %d", got, interval)
	}

	_, err = a.applyConfigChangeWith(map[string]any{"witness.interval_events": float64(interval + 9), "witness.request_bytes_max": float64(300000)},
		func(c *Config) (bool, error) {
			if _, err := saveConfig(c); err != nil {
				return false, err
			}
			return true, errors.New("the test cannot confirm the directory")
		})
	if err == nil || strings.Contains(err.Error(), "was not saved") || !strings.Contains(err.Error(), "the rest of this change was published") ||
		!strings.Contains(err.Error(), "take effect at the next start: witness.interval_events") || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatalf("A PUBLISHED SAVE WAS SAID AS LOST, OR ITS RESTART OR ITS DOUBT NOT SAID: %v", err)
	}

	if got := a.configSnapshot().Witness.IntervalEvents; got != interval+9 {
		t.Fatalf("the save said published, and the configuration holds interval %d, want %d", got, interval+9)
	}
	if n, _, err := a.store.WitnessRequestBytesMax(witness.DefaultRequestBytesMax, witness.MinRequestBytesMax, witness.MaxRequestBytesMax); err != nil || n != 300000 {
		t.Fatalf("the allowance in force: %d %v", n, err)
	}
}

func TestAContextHeadCarriesTheSuccessorThatWaits(t *testing.T) {
	withTestGate(t)
	f := newSealedFixture(t)
	f.bootAndAnchor(t)
	commitment, _ := continuitytest.SetSuccessorAside(t, f.keyPath)
	if _, err := f.pass(t, "exp_successor_rides", nil); err != nil {
		t.Fatal(err)
	}
	var carried []headSeen
	if err := ledger.Stream(f.ledgerPath, func(evt *ledger.Event) error {
		if evt.Type != ledger.EventSystemWitnessed {
			return nil
		}
		var p struct {
			Receipt   map[string]any  `json:"receipt"`
			Context   json.RawMessage `json:"context"`
			Successor string          `json:"successor_commitment"`
		}
		if err := json.Unmarshal(evt.Payload, &p); err != nil {
			return err
		}
		if p.Successor == commitment {
			carried = append(carried, headSeen{seq: evt.Seq, receipt: p.Receipt, context: p.Context})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(carried) != 1 || carried[0].context == nil {
		t.Fatalf("THE SUCCESSOR DID NOT RIDE THE CONTEXT HEAD: %+v", carried)
	}
	if left := continuitytest.SuccessorFilesBeside(t, f.keyPath); len(left) != 0 {
		t.Fatalf("left beside the key: %v", left)
	}
}

func TestAStrictStoreRefusesAnOlderFormBirthAndAProducerEnrolsWithAContext(t *testing.T) {
	t.Run("older form", func(t *testing.T) {
		gs := withTestGate(t)
		gs.set(true)
		f := newSealedFixture(t)
		f.witness.RequireContextForFirstEnrolment(true)
		_, err := f.pass(t, "exp_first", nil)
		if err == nil || !strings.Contains(err.Error(), "context") || len(headsIn(t, f.ledgerPath)) != 0 {
			t.Fatalf("an older-form first enrolment at a strict store: %v, heads %d", err, len(headsIn(t, f.ledgerPath)))
		}
	})
	t.Run("producer", func(t *testing.T) {
		withTestGate(t)
		f := newSealedFixture(t)
		f.witness.RequireContextForFirstEnrolment(true)
		f.bootAndAnchor(t)
		hs := headsIn(t, f.ledgerPath)
		if len(hs) != 1 || hs[0].context == nil || !strings.Contains(string(hs[0].context), `"expected_head":null`) {
			t.Fatalf("A PRODUCER DID NOT ENROL WITH A CONTEXT AT A STRICT STORE: %+v", hs)
		}
		if _, err := f.pass(t, "exp_after", nil); err != nil {
			t.Fatalf("the start after a context enrolment: %v", err)
		}
	})
}

func TestAFirstEnrolmentKeepsOneNullAndSurvivesAKillAtEachStep(t *testing.T) {
	for _, step := range []string{"staged", "answered", "receipt", "minted"} {
		t.Run(step, func(t *testing.T) {
			withTestGate(t)
			f := newSealedFixture(t)
			f.killedPass(t, "exp_first", step)
			raw := operationBytes(t, f.dir)
			var op struct {
				ExpectedHead json.RawMessage `json:"expected_head"`
			}
			if err := json.Unmarshal([]byte(raw), &op); err != nil {
				t.Fatal(err)
			}
			var req struct {
				LedgerOrdinal int64 `json:"ledger_ordinal"`
				Context       struct {
					ExpectedHead json.RawMessage `json:"expected_head"`
				} `json:"context"`
			}
			body := keptRequest(t, f.dir)
			if err := json.Unmarshal([]byte(body), &req); err != nil {
				t.Fatal(err)
			}
			if string(op.ExpectedHead) != "null" || string(req.Context.ExpectedHead) != "null" {
				t.Fatalf("THE FIRST ENROLMENT'S NULLS: the file %s, the signed context %s", op.ExpectedHead, req.Context.ExpectedHead)
			}
			for i := 0; i < 2; i++ {
				if _, err := f.pass(t, fmt.Sprintf("exp_after_%d", i), nil); err != nil {
					t.Fatalf("start %d after the kill: %v", i, err)
				}
			}
			hs := headsFor(t, f.ledgerPath, float64(req.LedgerOrdinal))
			if len(hs) != 1 || hs[0].receipt["previous_witnessed_ledger_ordinal"] != float64(-1) {
				t.Fatalf("AFTER A KILL AT %s THE FIRST ENROLMENT'S HEADS: %+v", step, hs)
			}
			for _, b := range f.witness.Bodies() {
				if strings.Contains(string(b), fmt.Sprintf(`"ledger_ordinal":%d,`, req.LedgerOrdinal)) && string(b) != body {
					t.Fatal("A REBUILT FIRST ENROLMENT WAS SENT")
				}
			}
			if operationStands(t, f.dir) {
				t.Fatal("the operation file outlived its head")
			}
		})
	}
}

func TestAKeptFirstEnrolmentWaitsForAdmissionAndTheStatus(t *testing.T) {
	gs := withTestGate(t)
	f := newSealedFixture(t)
	f.killedPass(t, "exp_first", "staged")
	body := keptRequest(t, f.dir)
	gs.mu.Lock()
	gs.refuseAdmit = true
	gs.mu.Unlock()
	before := f.witness.BookmarksSeen()
	if _, err := f.pass(t, "exp_unadmitted", nil); err == nil || f.witness.BookmarksSeen() != before {
		t.Fatalf("A KEPT FIRST ENROLMENT LEFT UNADMITTED: %v, bookmarks %d then %d", err, before, f.witness.BookmarksSeen())
	}
	gs.mu.Lock()
	gs.refuseAdmit = false
	gs.mu.Unlock()
	f.witness.StatusDown(true)
	if _, err := f.pass(t, "exp_status_down", nil); err == nil || f.witness.BookmarksSeen() != before {
		t.Fatalf("A KEPT FIRST ENROLMENT LEFT WITH NO STATUS: %v, bookmarks %d then %d", err, before, f.witness.BookmarksSeen())
	}
	f.witness.StatusDown(false)
	if _, err := f.pass(t, "exp_well", nil); err != nil {
		t.Fatalf("the start with both well: %v", err)
	}
	if got := sentTimes(f, body); got != 1 {
		t.Fatalf("the kept first enrolment was sent %d times, want once", got)
	}
	if hs := headsIn(t, f.ledgerPath); len(hs) == 0 || hs[0].receipt["previous_witnessed_ledger_ordinal"] != float64(-1) || hs[0].context == nil {
		t.Fatalf("the enrolment's head: %+v", hs)
	}
}

func TestTheLaterRecordHeldIsToldInPlainWords(t *testing.T) {
	withTestGate(t)
	f := newSealedFixture(t)
	a := New(f.cfg)
	if err := startLiveForTest(a); err != nil {
		t.Fatal(err)
	}
	defer stopApp(t, a)
	ce := &witness.ConflictError{Code: "key_already_enrolled", Message: "identity signing key is already enrolled", WitnessForm: true}
	now := time.Now()
	a.tellWitnessRefusalStands(f.cfg.Witness.URL, ce, witness.LaterRecordHeld, now)
	a.tellWitnessRefusalStands(f.cfg.Witness.URL, ce, witness.LaterRecordHeld, now)
	ids, err := a.store.OutboxIDsUnder("witness_later_record_")
	if err != nil || len(ids) != 1 {
		t.Fatalf("the later record held is not told once: %q %v", ids, err)
	}
	said, _ := a.store.OutboxContent(ids[0])
	if !strings.HasPrefix(said, witness.LaterRecordHeld) {
		t.Fatalf("THE NOTICE DOES NOT OPEN WITH THE PLAIN SENTENCE: %q", said)
	}
}
