package genesis

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
)

func countedBirth(t *testing.T, model, name string, held secretscreen.HeldSet) (*BirthResult, [3]int, string, []byte, error) {
	t.Helper()
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatalf("Ring 0 bundle fetch failed: %v", err)
	}
	var n [3]int
	sign, save, mk := birthSign, birthSaveKey, birthNewLedger
	t.Cleanup(func() { birthSign, birthSaveKey, birthNewLedger = sign, save, mk })
	birthSign = func(kp *crypto.KeyPair, b []byte) (string, error) { n[0]++; return sign(kp, b) }
	birthSaveKey = func(kp *crypto.KeyPair, p string) (bool, error) { n[1]++; return save(kp, p) }
	birthNewLedger = func(p string) (*ledger.Ledger, error) { n[2]++; return mk(p) }

	absentDir := filepath.Join(t.TempDir(), "absent-slot")
	res, err := Birth(&BirthConfig{
		Name:        name,
		Ring0Bundle: live.Ring0,
		Root:        PinnedRoot(),
		ModelID:     model,
		Held:        held,
		KeyPath:     filepath.Join(absentDir, "identity.sec"),
		LedgerPath:  filepath.Join(absentDir, "ledger.jsonl"),
		DBPath:      filepath.Join(absentDir, "aii.db"),
	})
	if res != nil && res.Ledger != nil {
		t.Cleanup(func() { res.Ledger.Close() })
	}
	return res, n, absentDir, live.Ring0, err
}

func refusedWithNothingDone(t *testing.T, err error, n [3]int, absentDir, field string, kind secretscreen.Kind) {
	t.Helper()
	var refused *BirthRefused
	if !errors.As(err, &refused) || !errors.Is(err, secretscreen.ErrRefused) || refused.Field != field || refused.Kind != kind {
		t.Fatalf("birth with %s in %s was not refused by the screen: %v", kind, field, err)
	}
	if n != [3]int{0, 0, 0} {
		t.Errorf("refused birth signed %d time(s), published %d key(s), created %d ledger(s); want 0, 0, 0", n[0], n[1], n[2])
	}
	if _, serr := os.Stat(absentDir); !os.IsNotExist(serr) {
		t.Errorf("refused birth created formerly absent output directory %s (%v)", absentDir, serr)
	}
	if strings.Contains(err.Error(), "marker") {
		t.Errorf("refusal speaks of a marker, which a refused birth does not hold: %v", err)
	}
}

func rep(s string, n int) string { return strings.Repeat(s, n) }

func TestABirthWhoseModelHasAKeysShapeIsRefusedBeforeItSigns(t *testing.T) {
	_, n, absentDir, _, err := countedBirth(t, "sk-ant-api03-"+rep("A1b2", 6), "", secretscreen.HeldSet{})
	refusedWithNothingDone(t, err, n, absentDir, "model_id", secretscreen.KindAPIKey)
}

func TestABirthWhoseNameHasAKeysShapeIsRefusedNotRewritten(t *testing.T) {
	_, n, absentDir, _, err := countedBirth(t, "ordinary-model-2026", "sk-ant-api03-"+rep("A1b2", 6), secretscreen.HeldSet{})
	refusedWithNothingDone(t, err, n, absentDir, "name", secretscreen.KindAPIKey)
}

func TestABirthsModelIsMatchedAgainstWhatIsHeld(t *testing.T) {
	held := "plain-founding-credential-77"
	set := secretscreen.Held(held)

	_, n, absentDir, _, err := countedBirth(t, held, "", set)
	refusedWithNothingDone(t, err, n, absentDir, "model_id", secretscreen.KindHeld)

	_, n, absentDir, _, err = countedBirth(t, "model-"+held+"-v2", "", set)
	refusedWithNothingDone(t, err, n, absentDir, "model_id", secretscreen.KindHeld)

	res, n, _, bundle, err := countedBirth(t, "ordinary-model-2026", "", set)
	if err != nil || n != [3]int{1, 1, 1} {
		t.Fatalf("clean birth with held value failed: %v, counts=%v", err, n)
	}
	assertCleanBirthRecord(t, res, bundle, "ordinary-model-2026")
}

func TestBirthPreflightRefusesKeyShapedAttestedRing0Text(t *testing.T) {
	payload := BirthAttestationPayload{
		Ring0Content:          "# Constitution\nleaked key sk-ant-api03-" + rep("A1b2", 6),
		Ring0Provenance:       "platform_bundle",
		Ring0BundleB64:        "e30=",
		Ring0BundlePayloadSHA: strings.Repeat("a", 64),
		Ring0SigAlg:           crypto.SigAlg,
		PublicKey:             "AAAA",
		PublicKeyAlg:          crypto.SigAlg,
		Fingerprint:           strings.Repeat("b", 64),
	}
	err := screenBirthPayload(payload, "ordinary-model-2026", secretscreen.HeldSet{})
	var refused *BirthRefused
	if !errors.As(err, &refused) || !errors.Is(err, secretscreen.ErrRefused) || refused.Field != "ring0_content" || refused.Kind != secretscreen.KindAPIKey {
		t.Fatalf("preflight did not refuse key-shaped ring0_content: %v", err)
	}
}

func TestTheLiveBundleBirthsThroughTheScreen(t *testing.T) {
	res, n, _, bundle, err := countedBirth(t, "ordinary-model-2026", "", secretscreen.HeldSet{})
	if err != nil {
		t.Fatalf("live bundle refused by birth screen: %v", err)
	}
	if n != [3]int{1, 1, 1} || res.BirthEvent == nil || res.BirthEvent.Type != ledger.EventRing0Genesis {
		t.Fatalf("live birth: counts=%v event=%+v", n, res.BirthEvent)
	}
	assertCleanBirthRecord(t, res, bundle, "ordinary-model-2026")
}

func assertCleanBirthRecord(t *testing.T, res *BirthResult, bundle []byte, wantModel string) {
	t.Helper()
	wantText, err := verifyBundle(bundle, PinnedRoot(), "ring0.bundle")
	if err != nil {
		t.Fatalf("verifyBundle: %v", err)
	}
	var got struct {
		Ring0Content string `json:"ring0_content"`
		ModelID      string `json:"model_id"`
	}
	if err := json.Unmarshal(res.BirthEvent.Payload, &got); err != nil {
		t.Fatalf("unmarshal birth payload: %v", err)
	}
	if got.Ring0Content != wantText {
		t.Fatalf("signed ring0_content did not match verified Ring 0 text (got %d bytes, want %d bytes)", len(got.Ring0Content), len(wantText))
	}
	if got.ModelID != wantModel {
		t.Fatalf("signed model_id = %q, want %q", got.ModelID, wantModel)
	}
}
