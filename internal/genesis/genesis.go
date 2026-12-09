package genesis

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/fileperm"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

var (
	birthSign      = crypto.SignB64
	birthSaveKey   = crypto.SaveKeyPair
	birthNewLedger = ledger.NewForBirth
)

type BirthRefused struct {
	Field string
	Kind  secretscreen.Kind
}

func (e *BirthRefused) Error() string {
	return "the birth was refused before anything was signed: its record would have held " + secretscreen.Hit{Field: e.Field, Kind: e.Kind}.String()
}

func (e *BirthRefused) Is(target error) bool { return target == secretscreen.ErrRefused }

type BirthConfig struct {
	Name string

	Ring0Bundle []byte
	Root        *sigenvelope.PublicKeyEnvelope

	KeyPath    string
	LedgerPath string
	DBPath     string
	ModelID    string
	Held       secretscreen.HeldSet
}

type BirthResult struct {
	Name        string
	Fingerprint string
	KeyPair     *crypto.KeyPair
	Ledger      *ledger.Ledger
	BirthEvent  *ledger.Event
}

func Birth(cfg *BirthConfig) (*BirthResult, error) {

	if cfg == nil {
		return nil, fmt.Errorf("birth configuration is required")
	}
	if len(cfg.Ring0Bundle) == 0 {
		return nil, fmt.Errorf("signed Ring 0 platform bundle is required")
	}
	if cfg.Root == nil {
		return nil, fmt.Errorf("trust root is required to verify the Ring 0 bundle at the mint")
	}
	if cfg.KeyPath == "" || cfg.LedgerPath == "" || cfg.DBPath == "" {
		return nil, fmt.Errorf("key, ledger, and db paths are required")
	}

	for _, p := range []string{cfg.LedgerPath, cfg.KeyPath, cfg.DBPath} {
		if _, err := os.Stat(p); err == nil {
			return nil, fmt.Errorf("refusing to birth over existing artifact %s — an identity already lives here (or a partial birth needs cleanup by hand)", p)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("cannot inspect birth path %s: %w", p, err)
		}
	}
	if artifact, err := ledger.RecordArtifact(cfg.LedgerPath); err != nil {
		return nil, fmt.Errorf("inspect birth record: %w", err)
	} else if artifact != "" {
		return nil, fmt.Errorf("%w: %s", ledger.ErrRecordExists, artifact)
	}

	var created []string
	defer func() {
		if r := recover(); r != nil {
			for _, p := range created {
				os.Remove(p)
			}
			panic(r)
		}
	}()
	cleanup := func(primary error) error {
		for _, p := range created {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				primary = errors.Join(primary, fmt.Errorf("remove partial birth artifact %s: %w", p, err))
			}
		}
		return primary
	}

	ring0Text, err := verifyBundle(cfg.Ring0Bundle, cfg.Root, "ring0.bundle")
	if err != nil {
		return nil, fmt.Errorf("Ring 0 bundle verification failed — refusing to birth under an unsigned or forged constitution: %w", err)
	}

	var envMeta struct {
		PayloadSHA256 string `json:"payload_sha256"`
	}
	if err := sigenvelope.Decode(cfg.Ring0Bundle, &envMeta); err != nil {
		return nil, fmt.Errorf("read verified Ring 0 envelope metadata: %w", err)
	}
	ring0Provenance := "platform_bundle"
	ring0BundleB64 := base64.StdEncoding.EncodeToString(cfg.Ring0Bundle)
	ring0BundleSHA := envMeta.PayloadSHA256

	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		return nil, fmt.Errorf("keypair generation failed: %w", err)
	}

	payload := BirthAttestationPayload{
		Name:                  cfg.Name,
		Ring0Content:          ring0Text,
		Ring0Provenance:       ring0Provenance,
		Ring0BundleB64:        ring0BundleB64,
		Ring0BundlePayloadSHA: ring0BundleSHA,
		Ring0SigAlg:           crypto.SigAlg,
		PublicKey:             kp.PublicKeyB64(),
		PublicKeyAlg:          crypto.SigAlg,
		Fingerprint:           kp.Fingerprint(),
	}

	if err := screenBirthPayload(payload, cfg.ModelID, cfg.Held); err != nil {
		return nil, err
	}

	identityRing0Sig, err := birthSign(kp, []byte(ring0Text))
	if err != nil {
		return nil, fmt.Errorf("Ring 0 identity signing failed: %w", err)
	}
	payload.Ring0IdentitySig = identityRing0Sig
	for _, p := range []string{cfg.KeyPath, cfg.LedgerPath, cfg.DBPath} {
		if err := fileperm.MkdirOwnerOnlyIfAbsent(filepath.Dir(p)); err != nil {
			return nil, fmt.Errorf("cannot create directory for %s: %w", p, err)
		}
	}

	published, err := birthSaveKey(kp, cfg.KeyPath)
	if published {
		created = append(created, cfg.KeyPath)
	}
	if err != nil {
		return nil, cleanup(fmt.Errorf("key save failed: %w", err))
	}

	l, err := birthNewLedger(cfg.LedgerPath)
	if err != nil {
		return nil, cleanup(fmt.Errorf("ledger creation failed: %w", err))
	}
	created = append(created, cfg.LedgerPath)
	failLedger := func(primary error) error {
		if err := l.Close(); err != nil {
			primary = errors.Join(primary, fmt.Errorf("close partial ledger: %w", err))
		}
		return cleanup(primary)
	}
	if cfg.ModelID != "" {
		l.SetModelID(cfg.ModelID)
	}

	evt, err := l.Append(
		ledger.EventRing0Genesis,
		0,
		payload,
		kp,
	)
	if err != nil {
		return nil, failLedger(fmt.Errorf("birth attestation failed: %w", err))
	}

	return &BirthResult{
		Name:        cfg.Name,
		Fingerprint: kp.Fingerprint(),
		KeyPair:     kp,
		Ledger:      l,
		BirthEvent:  evt,
	}, nil
}

func screenBirthPayload(payload BirthAttestationPayload, modelID string, held secretscreen.HeldSet) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("the birth's record could not be prepared for its screen: %w", err)
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return fmt.Errorf("the birth's record could not be prepared for its screen: %w", err)
	}
	if modelID != "" {
		model, err := json.Marshal(modelID)
		if err != nil {
			return fmt.Errorf("the birth's record could not be prepared for its screen: %w", err)
		}
		members["model_id"] = model
	}
	joined, err := json.Marshal(members)
	if err != nil {
		return fmt.Errorf("the birth's record could not be prepared for its screen: %w", err)
	}
	canonical, err := canonicaljson.CanonicalizeV1(joined)
	if err != nil {
		return fmt.Errorf("the birth's record is not canonical JSON: %w", err)
	}
	_, hits, err := secretscreen.Screen(ledger.EventRing0Genesis, canonical, held)
	var refused *secretscreen.RefusedError
	switch {
	case errors.As(err, &refused):
		return &BirthRefused{Field: refused.Field, Kind: refused.Kind}
	case err != nil:
		return fmt.Errorf("the birth's screen could not run: %w", err)
	case len(hits) > 0:
		return &BirthRefused{Field: hits[0].Field, Kind: hits[0].Kind}
	}
	return nil
}

type BirthAttestationPayload struct {
	Name                  string `json:"name,omitempty"`
	Ring0Content          string `json:"ring0_content"`
	Ring0Provenance       string `json:"ring0_provenance"`
	Ring0BundleB64        string `json:"ring0_bundle_b64"`
	Ring0BundlePayloadSHA string `json:"ring0_bundle_payload_sha"`
	Ring0IdentitySig      string `json:"ring0_identity_sig"`
	Ring0SigAlg           string `json:"ring0_sig_alg"`
	PublicKey             string `json:"public_key"`
	PublicKeyAlg          string `json:"public_key_alg"`
	Fingerprint           string `json:"fingerprint"`
}

func VerifySelfContained(ledgerPath string) (int, string, error) {
	return VerifySelfContainedWith(ledgerPath, nil)
}

func VerifiedReport(events int, fingerprint, witness string) string {
	return fmt.Sprintf("VERIFIED: %d events, identity %s — gold envelope, self-contained; %s\n", events, fingerprint, witness)
}

func RefusedReport(err error, witness string) string {
	if witness == "" {
		return fmt.Sprintf("NOT VERIFIED: %v\n", err)
	}
	return fmt.Sprintf("NOT VERIFIED: %v\nwitness: %s\n", err, witness)
}

func VerifySelfContainedWith(ledgerPath string, heads ledger.HeadVerifier) (int, string, error) {
	return VerifySelfContainedVisiting(ledgerPath, heads, nil)
}

func VerifySelfContainedVisiting(ledgerPath string, heads ledger.HeadVerifier, visitFor func(fingerprint string) func(*ledger.Event) error) (int, string, error) {

	pub, fingerprint, err := NamedKey(ledgerPath)
	if err != nil {
		return 0, "", &ledger.VerifyFailure{Requirement: err.Error(), Err: err}
	}

	var visit func(*ledger.Event) error
	if visitFor != nil {
		visit = visitFor(fingerprint)
	}
	n, err := ledger.VerifyChainVisiting(ledgerPath, pub, heads, visit)
	if err != nil {
		return 0, "", err
	}
	return n, fingerprint, nil
}

func RecordUnread(err error) bool {
	var pathErr *os.PathError
	var errno syscall.Errno
	return errors.As(err, &pathErr) || errors.As(err, &errno)
}

func NamedKey(ledgerPath string) (pub []byte, fingerprint string, err error) {

	var first *ledger.Event
	if err := ledger.Stream(ledgerPath, func(evt *ledger.Event) error {
		e := *evt
		first = &e
		return ledger.ErrStop
	}); err != nil {
		return nil, "", fmt.Errorf("read ledger: %w", err)
	}
	return chainKey(first)
}

func ChainKey(first *ledger.Event) ([]byte, string, error) {
	pub, fingerprint, err := chainKey(first)
	if err != nil {
		return nil, "", &ledger.VerifyFailure{Requirement: err.Error(), Err: err}
	}
	return pub, fingerprint, nil
}

func chainKey(first *ledger.Event) (pub []byte, fingerprint string, err error) {
	if first == nil {
		return nil, "", fmt.Errorf("empty ledger")
	}
	var payload BirthAttestationPayload
	if first.Type != ledger.EventRing0Genesis {
		return nil, "", fmt.Errorf("first event is %s, not ring0.genesis — not a birth-headed chain", first.Type)
	}
	if err := json.Unmarshal(first.Payload, &payload); err != nil {
		return nil, "", fmt.Errorf("parse birth attestation: %w", err)
	}
	if payload.PublicKey == "" {
		return nil, "", fmt.Errorf("genesis carries no public key — chain is not self-contained")
	}
	pub, err = base64.StdEncoding.DecodeString(payload.PublicKey)
	if err != nil {
		return nil, "", fmt.Errorf("genesis public key: %w", err)
	}
	if !crypto.VerifyFingerprint(pub, payload.Fingerprint) {
		return nil, "", fmt.Errorf("genesis public key does not match its claimed fingerprint %s", payload.Fingerprint)
	}
	return pub, payload.Fingerprint, nil
}
