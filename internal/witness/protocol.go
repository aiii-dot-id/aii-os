package witness

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
)

const (
	HashPrefixSHA256 = "sha256:"

	ZeroLedgerHash = "0000000000000000000000000000000000000000000000000000000000000000"

	CanonicalizationV1 = sigenvelope.CanonicalizationV1
	ProfileRoot        = crypto.ProfileRoot
	AlgMLDSA87         = crypto.SigAlg
	AlgSLHDSASHA2256   = crypto.SLHAlg

	ProfileFast = "AIII-PQ-SIGNATURE-V1-FAST"

	PublicKeyEnvelopeKind = "aiii.server_key.public"

	StatusCreated  = 201
	StatusOK       = 200
	StatusConflict = 409
)

type PublicKeyMaterial = sigenvelope.PublicKeyMaterial

type PublicKeyEnvelope = sigenvelope.PublicKeyEnvelope

type SignatureEntry struct {
	SignatureProfile     string `json:"signature_profile,omitempty"`
	Alg                  string `json:"alg"`
	KeyID                string `json:"key_id"`
	PublicKeyFingerprint string `json:"public_key_fingerprint"`
	SignatureInputSHA256 string `json:"signature_input_sha256"`
	SigB64               string `json:"sig_b64"`
}

type WitnessRequest struct {
	IdentityID        string          `json:"identity_id"`
	IdentityPublicKey json.RawMessage `json:"identity_public_key"`
	LedgerOrdinal     int64           `json:"ledger_ordinal"`
	LedgerHash        string          `json:"ledger_hash"`
	IdentitySignature SignatureEntry  `json:"identity_signature"`

	Context json.RawMessage `json:"context,omitempty"`
}

type WitnessReceipt struct {
	IdentityID                     string         `json:"identity_id"`
	PreviousWitnessedLedgerOrdinal int64          `json:"previous_witnessed_ledger_ordinal"`
	PreviousWitnessedLedgerHash    string         `json:"previous_witnessed_ledger_hash"`
	LedgerOrdinal                  int64          `json:"ledger_ordinal"`
	LedgerHash                     string         `json:"ledger_hash"`
	WitnessedAt                    string         `json:"witnessed_at"`
	WitnessSignature               SignatureEntry `json:"witness_signature"`
	ContextSHA256                  string         `json:"context_sha256,omitempty"`
}

type WitnessStatus struct {
	MinPeriodicCadence int64 `json:"min_periodic_cadence"`

	ProtocolFeatures    []string        `json:"protocol_features"`
	MaxRequestBodyBytes json.RawMessage `json:"max_request_body_bytes"`
}

const FeatureContextV1 = "context_v1"

func (s *WitnessStatus) Speaks(feature string) bool {
	if s == nil {
		return false
	}
	for _, f := range s.ProtocolFeatures {
		if f == feature {
			return true
		}
	}
	return false
}

func (s *WitnessStatus) RequestLimit() (int64, bool) {
	if s == nil {
		return 0, false
	}
	raw := strings.TrimSpace(string(s.MaxRequestBodyBytes))
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 || n > operationMaxRequestBytes {
		return 0, false
	}
	return n, true
}

func RequestSignatureInput(req WitnessRequest, canonicalPublicKey []byte) []byte {
	return []byte(fmt.Sprintf("AIII-WITNESS-REQUEST\nidentity_id:%s\nidentity_public_key:%s\nledger_ordinal:%d\nledger_hash:%s\n",
		req.IdentityID,
		string(canonicalPublicKey),
		req.LedgerOrdinal,
		req.LedgerHash))
}

func RequestSignatureInputWithContext(req WitnessRequest, canonicalPublicKey []byte) ([]byte, error) {
	input := RequestSignatureInput(req, canonicalPublicKey)
	if len(req.Context) == 0 {
		return input, nil
	}
	digest, err := ContextDigest(req.Context)
	if err != nil {
		return nil, fmt.Errorf("the request's context: %w", err)
	}
	return append(input, []byte("context_sha256:"+digest+"\n")...), nil
}

func ReceiptSignatureInput(receipt WitnessReceipt) []byte {
	input := fmt.Sprintf("AIII-WITNESS-RECEIPT\nidentity_id:%s\nprevious_witnessed_ledger_ordinal:%d\nprevious_witnessed_ledger_hash:%s\nledger_ordinal:%d\nledger_hash:%s\nwitnessed_at:%s\n",
		receipt.IdentityID,
		receipt.PreviousWitnessedLedgerOrdinal,
		receipt.PreviousWitnessedLedgerHash,
		receipt.LedgerOrdinal,
		receipt.LedgerHash,
		receipt.WitnessedAt)
	if receipt.ContextSHA256 != "" {
		input += "context_sha256:" + receipt.ContextSHA256 + "\n"
	}
	return []byte(input)
}

func IdentityIDMaterial(mlDsaFingerprint, canonicalKeyHash string) string {
	return fmt.Sprintf("AIII-WITNESS-IDENTITY-ID\nidentity_public_key_fingerprint:%s\nidentity_public_key_hash:%s\n",
		mlDsaFingerprint, canonicalKeyHash)
}
