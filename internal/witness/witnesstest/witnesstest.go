package witnesstest

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	slh "github.com/trailofbits/go-slh-dsa/slh_dsa"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

type Platform struct {
	Env       *witness.PublicKeyEnvelope
	mlKp      *crypto.KeyPair
	slhSk     *slh.SecretKey
	slhPubB64 string
}

func NewPlatform(t testing.TB) *Platform {
	t.Helper()
	mlKp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	skVal, pub, err := slh.SLHKeygen(slh.SlhDsaSha2_256s())
	if err != nil {
		t.Fatalf("SLH keygen: %v", err)
	}
	now := time.Now().UTC()
	keyID := "aiii_platform_test_" + mlKp.Fingerprint()[:12]
	pubB64 := base64.StdEncoding.EncodeToString(pub.Bytes())
	mlFp := sigenvelope.PublicKeyFingerprint(witness.AlgMLDSA87, keyID, mlKp.PublicKeyB64())
	slhFp := sigenvelope.PublicKeyFingerprint(witness.AlgSLHDSASHA2256, keyID, pubB64)
	return &Platform{
		Env: &witness.PublicKeyEnvelope{
			V: 1, Kind: witness.PublicKeyEnvelopeKind, KeyID: keyID, KeyType: "platform", Profile: witness.ProfileRoot,
			CreatedAt: now.Format(time.RFC3339), NotBefore: now.Add(-time.Hour).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
			Keys: []witness.PublicKeyMaterial{
				{Alg: witness.AlgMLDSA87, PublicKeyB64: mlKp.PublicKeyB64(), PublicKeyFingerprint: mlFp},
				{Alg: witness.AlgSLHDSASHA2256, PublicKeyB64: pubB64, PublicKeyFingerprint: slhFp},
			},
		},
		mlKp:      mlKp,
		slhSk:     &skVal,
		slhPubB64: pubB64,
	}
}

func (p *Platform) WriteEnv(t testing.TB, dir string) string {
	t.Helper()
	raw, err := json.Marshal(p.Env)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "platform.pub.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (p *Platform) SignManifest(t testing.TB, witnessEnv *witness.PublicKeyEnvelope) []byte {
	t.Helper()
	now := time.Now().UTC()
	return p.SignManifestWindow(t, witnessEnv, now.Add(-time.Hour), now.Add(24*time.Hour))
}

func (p *Platform) SignManifestWindow(t testing.TB, witnessEnv *witness.PublicKeyEnvelope, notBefore, expires time.Time) []byte {
	t.Helper()
	envRaw, err := json.Marshal(witnessEnv)
	if err != nil {
		t.Fatal(err)
	}
	envCanonical, err := canonicaljson.CanonicalizeV1(envRaw)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	payload := map[string]any{
		"kind": "witness.public_key_manifest", "schema_version": 1,
		"artifact_version":  "2026.09.03.1",
		"artifact_hash":     sigenvelope.SHA256Prefixed(envCanonical),
		"key_id":            witnessEnv.KeyID,
		"signature_profile": witness.ProfileRoot,
		"created_at":        now.Format(time.RFC3339),
		"not_before":        notBefore.UTC().Format(time.RFC3339),
		"expires_at":        expires.UTC().Format(time.RFC3339),
		"critical":          true,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	canonicalPayload, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		t.Fatal(err)
	}
	payloadSHA := sigenvelope.SHA256Prefixed(canonicalPayload)

	mlFp := sigenvelope.PublicKeyFingerprint(witness.AlgMLDSA87, p.Env.KeyID, p.mlKp.PublicKeyB64())
	in := sigenvelope.SignatureInput("witness.public_key_manifest", witness.ProfileRoot, witness.AlgMLDSA87, p.Env.KeyID, mlFp, payloadSHA)
	sig, err := crypto.Sign(p.mlKp, []byte(in))
	if err != nil {
		t.Fatal(err)
	}
	slhFp := sigenvelope.PublicKeyFingerprint(witness.AlgSLHDSASHA2256, p.Env.KeyID, p.slhPubB64)
	in2 := sigenvelope.SignatureInput("witness.public_key_manifest", witness.ProfileRoot, witness.AlgSLHDSASHA2256, p.Env.KeyID, slhFp, payloadSHA)
	sig2, err := p.slhSk.Sign(rand.Reader, []byte(in2), nil)
	if err != nil {
		t.Fatal(err)
	}
	sigs := []witness.SignatureEntry{
		{SignatureProfile: witness.ProfileRoot, Alg: witness.AlgMLDSA87, KeyID: p.Env.KeyID, PublicKeyFingerprint: mlFp,
			SignatureInputSHA256: sigenvelope.SHA256Prefixed([]byte(in)), SigB64: base64.StdEncoding.EncodeToString(sig)},
		{SignatureProfile: witness.ProfileRoot, Alg: witness.AlgSLHDSASHA2256, KeyID: p.Env.KeyID, PublicKeyFingerprint: slhFp,
			SignatureInputSHA256: sigenvelope.SHA256Prefixed([]byte(in2)), SigB64: base64.StdEncoding.EncodeToString(sig2)},
	}
	bundle := map[string]any{
		"artifact_kind":     "witness.public_key_manifest",
		"payload":           json.RawMessage(canonicalPayload),
		"payload_sha256":    payloadSHA,
		"canonicalization":  witness.CanonicalizationV1,
		"signature_profile": witness.ProfileRoot,
		"signatures":        sigs,
	}
	out, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

const (
	rollbackOrFork = "witness bookmark rollback or fork"
	codeRollback   = "rollback"
	codeFork       = "fork"
)

type row struct {
	ordinal int64
	hash    string
	receipt witness.WitnessReceipt
}

type Witness struct {
	Env      *witness.PublicKeyEnvelope
	KeyID    string
	kp       *crypto.KeyPair
	server   *httptest.Server
	manifest []byte

	mu        sync.Mutex
	rows      map[string]*row
	Bookmarks int
	asked     []int64
	statuses  int
	during    func()

	refuseStatus int
	refuseBody   string
	refuseJSON   bool

	features   []string
	limit      json.RawMessage
	targetHash string
	bodies     [][]byte
	statusDown bool

	strictFirst bool

	refuseNext map[string]any
}

func (w *Witness) RefusesNextWith(code string, receipt *witness.WitnessReceipt) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.refuseNext = map[string]any{"error": "refused by the test", "code": code}
	if receipt != nil {
		w.refuseNext["receipt"] = *receipt
	}
}

func (w *Witness) Rotate(t testing.TB, p *Platform) {
	t.Helper()
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	keyID := "aiii_witness_test_" + kp.Fingerprint()[:16]
	env := &witness.PublicKeyEnvelope{
		V: 1, Kind: witness.PublicKeyEnvelopeKind, KeyID: keyID, KeyType: "witness", Profile: witness.ProfileRoot,
		CreatedAt: now.Format(time.RFC3339), NotBefore: now.Add(-time.Hour).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		Keys: []witness.PublicKeyMaterial{{
			Alg: witness.AlgMLDSA87, PublicKeyB64: kp.PublicKeyB64(),
			PublicKeyFingerprint: sigenvelope.PublicKeyFingerprint(witness.AlgMLDSA87, keyID, kp.PublicKeyB64()),
		}},
	}
	manifest := p.SignManifest(t, env)
	w.mu.Lock()
	defer w.mu.Unlock()
	*w.Env = *env
	w.KeyID, w.kp, w.manifest = keyID, kp, manifest
	w.targetHash = sigenvelope.SHA256Prefixed(envCanonicalOf(env))
}

func (w *Witness) RequireContextForFirstEnrolment(strict bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.strictFirst = strict
}

func (w *Witness) StatusDown(down bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.statusDown = down
}

func (w *Witness) SaysStatus(features []string, limit json.RawMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.features, w.limit = features, limit
}

func (w *Witness) SpeaksContext(n int64) {
	w.SaysStatus([]string{witness.FeatureContextV1}, json.RawMessage(strconv.FormatInt(n, 10)))
}

func (w *Witness) Bodies() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]byte{}, w.bodies...)
}

func (w *Witness) Refuses(status int, body string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.refuseStatus, w.refuseBody, w.refuseJSON = status, body, false
}

func (w *Witness) RefusesWithCode(status int, code, message string) {
	body, err := json.Marshal(map[string]string{"error": message, "code": code})
	if err != nil {
		panic("witnesstest: a refusal of two strings always marshals: " + err.Error())
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.refuseStatus, w.refuseBody, w.refuseJSON = status, string(body), true
}

func (w *Witness) StatusAsks() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.statuses
}

func (w *Witness) BookmarksSeen() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.Bookmarks
}

func (w *Witness) Slowly(fn func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.during = fn
}

func NewWitness(t testing.TB, p *Platform) *Witness {
	t.Helper()
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	keyID := "aiii_witness_test_" + kp.Fingerprint()[:16]
	env := &witness.PublicKeyEnvelope{
		V: 1, Kind: witness.PublicKeyEnvelopeKind, KeyID: keyID, KeyType: "witness", Profile: witness.ProfileRoot,
		CreatedAt: now.Format(time.RFC3339), NotBefore: now.Add(-time.Hour).Format(time.RFC3339), ExpiresAt: now.Add(24 * time.Hour).Format(time.RFC3339),
		Keys: []witness.PublicKeyMaterial{{
			Alg: witness.AlgMLDSA87, PublicKeyB64: kp.PublicKeyB64(),
			PublicKeyFingerprint: sigenvelope.PublicKeyFingerprint(witness.AlgMLDSA87, keyID, kp.PublicKeyB64()),
		}},
	}

	w := &Witness{Env: env, KeyID: keyID, kp: kp, rows: map[string]*row{},
		features: []string{"error_code", "refusal_receipt", witness.FeatureContextV1}, limit: json.RawMessage("131072")}
	w.targetHash = sigenvelope.SHA256Prefixed(envCanonicalOf(env))
	if p != nil {
		w.manifest = p.SignManifest(t, env)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/witness/pubkey/hash", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		current, id := *w.Env, w.KeyID
		w.mu.Unlock()
		writeJSON(rw, map[string]string{"witness_public_key_hash": sigenvelope.SHA256Prefixed(envCanonicalOf(&current)), "key_id": id})
	})
	mux.HandleFunc("/witness/pubkey", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		current := *w.Env
		w.mu.Unlock()
		writeJSON(rw, &current)
	})
	mux.HandleFunc("/witness/pubkey/manifest", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		manifest := w.manifest
		w.mu.Unlock()
		if manifest == nil {
			http.Error(rw, "no manifest", http.StatusNotFound)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write(manifest)
	})
	mux.HandleFunc("/status", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.statuses++
		if w.statusDown {
			w.mu.Unlock()
			http.Error(rw, "status unavailable", http.StatusServiceUnavailable)
			return
		}
		st := map[string]any{"min_periodic_cadence": 0}
		if w.features != nil {
			st["protocol_features"] = w.features
		}
		if w.limit != nil {
			st["max_request_body_bytes"] = w.limit
		}
		w.mu.Unlock()
		writeJSON(rw, st)
	})
	mux.HandleFunc("/witness/bookmark", w.handleBookmark)
	w.server = httptest.NewServer(mux)
	t.Cleanup(w.server.Close)
	return w
}

func (w *Witness) ServesManifest(raw []byte) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.manifest = raw
}

func (w *Witness) URL() string { return w.server.URL }

func (w *Witness) Holds() (ordinal int64, identities int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	ordinal = -1
	for _, st := range w.rows {
		ordinal = st.ordinal
	}
	return ordinal, len(w.rows)
}

func (w *Witness) HeldReceipt() (witness.WitnessReceipt, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, st := range w.rows {
		return st.receipt, true
	}
	return witness.WitnessReceipt{}, false
}

func (w *Witness) Forget() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.rows = map[string]*row{}
}

func (w *Witness) handleBookmark(rw http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		http.Error(rw, "malformed", http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	w.bodies = append(w.bodies, body)
	limit := w.limit
	w.mu.Unlock()
	if n, perr := strconv.ParseInt(strings.TrimSpace(string(limit)), 10, 64); perr == nil && int64(len(body)) > n {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusRequestEntityTooLarge)
		writeJSON(rw, map[string]string{"error": "request too large", "code": "too_large"})
		return
	}
	var req witness.WitnessRequest
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(rw, "malformed", http.StatusBadRequest)
		return
	}
	w.mu.Lock()
	during := w.during
	w.mu.Unlock()
	if during != nil {
		during()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.Bookmarks++
	w.asked = append(w.asked, req.LedgerOrdinal)
	if next := w.refuseNext; next != nil {
		w.refuseNext = nil
		if _, has := next["receipt"]; !has {
			if st, found := w.rows[req.IdentityID]; found {
				next["receipt"] = st.receipt
			}
		}
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusConflict)
		writeJSON(rw, next)
		return
	}
	if w.refuseStatus != 0 {
		if w.refuseJSON {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(w.refuseStatus)
			_, _ = rw.Write([]byte(w.refuseBody))
			return
		}
		http.Error(rw, w.refuseBody, w.refuseStatus)
		return
	}
	input, err := witness.RequestSignatureInputWithContext(req, req.IdentityPublicKey)
	if err != nil {
		http.Error(rw, "malformed context", http.StatusBadRequest)
		return
	}
	if sigenvelope.SHA256Prefixed(input) != req.IdentitySignature.SignatureInputSHA256 {
		http.Error(rw, "identity signature input hash mismatch", http.StatusUnauthorized)
		return
	}
	var identityEnv witness.PublicKeyEnvelope
	if err := json.Unmarshal(req.IdentityPublicKey, &identityEnv); err != nil {
		http.Error(rw, "identity key unparseable", http.StatusBadRequest)
		return
	}
	ml, ok := identityEnv.FindPublicKey(witness.AlgMLDSA87)
	if !ok {
		http.Error(rw, "identity key missing", http.StatusBadRequest)
		return
	}
	pub, err := base64.StdEncoding.DecodeString(ml.PublicKeyB64)
	if err != nil {
		http.Error(rw, "identity key encoding", http.StatusBadRequest)
		return
	}
	sig, err := base64.StdEncoding.DecodeString(req.IdentitySignature.SigB64)
	if err != nil {
		http.Error(rw, "bad sig encoding", http.StatusUnauthorized)
		return
	}
	if err := crypto.Verify(pub, input, sig); err != nil {
		http.Error(rw, "identity signature verification failed", http.StatusUnauthorized)
		return
	}
	var digest string
	if len(req.Context) > 0 {
		var c struct {
			TargetKeyHash string          `json:"target_key_hash"`
			ExpectedHead  json.RawMessage `json:"expected_head"`
		}
		if err := json.Unmarshal(req.Context, &c); err != nil {
			http.Error(rw, "malformed context", http.StatusBadRequest)
			return
		}
		digest, _ = witness.ContextDigest(req.Context)
		st, found := w.rows[req.IdentityID]

		if found && st.ordinal == req.LedgerOrdinal && st.hash == req.LedgerHash && st.receipt.ContextSHA256 == digest {
			writeJSON(rw, st.receipt)
			return
		}
		if c.TargetKeyHash != w.targetHash {
			rw.WriteHeader(http.StatusConflict)
			writeJSON(rw, map[string]any{"error": "the context targets another witness key", "code": "target_key_mismatch"})
			return
		}
		switch {
		case found && st.ordinal == req.LedgerOrdinal && st.hash == req.LedgerHash:
			rw.WriteHeader(http.StatusConflict)
			writeJSON(rw, map[string]any{"error": "the same record under another context", "code": "context_mismatch", "receipt": st.receipt})
			return
		}
		var want any
		if found {
			want = map[string]any{"ledger_ordinal": st.ordinal, "ledger_hash": st.hash}
		}
		wantRaw, _ := json.Marshal(want)
		if !jsonEqual(c.ExpectedHead, wantRaw) {
			rw.WriteHeader(http.StatusConflict)
			ev := map[string]any{"error": "the expected head is not this witness's", "code": "expected_head_mismatch"}
			if found {
				ev["receipt"] = st.receipt
			}
			writeJSON(rw, ev)
			return
		}
		prevOrdinal, prevHash, status := int64(-1), witness.ZeroLedgerHash, http.StatusCreated
		if found {
			prevOrdinal, prevHash, status = st.ordinal, st.hash, http.StatusOK
		}
		receipt := w.signContext(req, prevOrdinal, prevHash, digest)
		w.rows[req.IdentityID] = &row{req.LedgerOrdinal, req.LedgerHash, receipt}
		rw.WriteHeader(status)
		writeJSON(rw, receipt)
		return
	}
	st, found := w.rows[req.IdentityID]
	if !found && w.strictFirst {
		rw.WriteHeader(http.StatusConflict)
		writeJSON(rw, map[string]any{"error": "a first enrolment requires a context", "code": "context_required"})
		return
	}
	if !found {
		receipt := w.sign(req, -1, witness.ZeroLedgerHash)
		w.rows[req.IdentityID] = &row{req.LedgerOrdinal, req.LedgerHash, receipt}
		rw.WriteHeader(http.StatusCreated)
		writeJSON(rw, receipt)
		return
	}
	if st.ordinal == req.LedgerOrdinal && st.hash == req.LedgerHash {
		writeJSON(rw, st.receipt)
		return
	}
	if req.LedgerOrdinal <= st.ordinal {

		code := codeRollback
		if req.LedgerOrdinal == st.ordinal {
			code = codeFork
		}
		rw.WriteHeader(http.StatusConflict)
		writeJSON(rw, map[string]any{"error": rollbackOrFork, "code": code, "receipt": st.receipt})
		return
	}
	receipt := w.sign(req, st.ordinal, st.hash)
	st.ordinal, st.hash, st.receipt = req.LedgerOrdinal, req.LedgerHash, receipt
	writeJSON(rw, receipt)
}

func (w *Witness) sign(req witness.WitnessRequest, prevOrdinal int64, prevHash string) witness.WitnessReceipt {
	return w.signContext(req, prevOrdinal, prevHash, "")
}

func (w *Witness) signContext(req witness.WitnessRequest, prevOrdinal int64, prevHash, digest string) witness.WitnessReceipt {
	receipt := witness.WitnessReceipt{
		ContextSHA256:                  digest,
		IdentityID:                     req.IdentityID,
		PreviousWitnessedLedgerOrdinal: prevOrdinal,
		PreviousWitnessedLedgerHash:    prevHash,
		LedgerOrdinal:                  req.LedgerOrdinal,
		LedgerHash:                     req.LedgerHash,
		WitnessedAt:                    time.Now().UTC().Format(time.RFC3339),
	}
	input := witness.ReceiptSignatureInput(receipt)
	sig, err := crypto.Sign(w.kp, input)
	if err != nil {
		panic("witnesstest: signing a receipt cannot fail: " + err.Error())
	}
	wm, _ := w.Env.FindPublicKey(witness.AlgMLDSA87)
	receipt.WitnessSignature = witness.SignatureEntry{
		SignatureProfile:     witness.ProfileFast,
		Alg:                  witness.AlgMLDSA87,
		KeyID:                w.KeyID,
		PublicKeyFingerprint: wm.PublicKeyFingerprint,
		SignatureInputSHA256: sigenvelope.SHA256Prefixed(input),
		SigB64:               base64.StdEncoding.EncodeToString(sig),
	}
	return receipt
}

func envCanonicalOf(env *witness.PublicKeyEnvelope) []byte {
	raw, err := json.Marshal(env)
	if err != nil {
		panic(err)
	}
	c, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		panic(err)
	}
	return c
}

func jsonEqual(a, b json.RawMessage) bool {
	ca, err1 := canonicaljson.CanonicalizeV1(a)
	cb, err2 := canonicaljson.CanonicalizeV1(b)
	return err1 == nil && err2 == nil && string(ca) == string(cb)
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(v)
}

func DecodeB64(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

func (w *Witness) AskedOrdinals() []int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]int64(nil), w.asked...)
}
