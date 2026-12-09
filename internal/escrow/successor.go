package escrow

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
)

const SuccessorPendingFileName = "successor-pending.json"

const successorClaimedFileName = "successor-claimed.json"

const successorEnvelopeKind = "aii.successor_key"

func SuccessorPendingPath(identityKeyPath string) string {
	return filepath.Join(filepath.Dir(identityKeyPath), SuccessorPendingFileName)
}

func successorClaimedPath(identityKeyPath string) string {
	return filepath.Join(filepath.Dir(identityKeyPath), successorClaimedFileName)
}

type successorEnvelope struct {
	Kind        string `json:"kind"`
	Algorithm   string `json:"algorithm"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
}

func envelopeOf(pub []byte) ([]byte, error) {
	raw, err := json.Marshal(successorEnvelope{
		Kind:        successorEnvelopeKind,
		Algorithm:   crypto.SigAlg,
		PublicKey:   base64.StdEncoding.EncodeToString(pub),
		Fingerprint: crypto.PublicKeyFingerprint(pub),
	})
	if err != nil {
		return nil, err
	}
	return canonicaljson.CanonicalizeV1(raw)
}

func SuccessorEnvelope(successorKeyFile []byte) ([]byte, error) {
	kp, err := crypto.ParseKeyPair(successorKeyFile)
	if err != nil {
		return nil, fmt.Errorf("the successor key: %w", err)
	}
	return envelopeOf(kp.PublicKey)
}

var ErrSuccessorUnreadable = errors.New("the successor set aside for the record does not read")

func SuccessorCommitment(file []byte) (string, error) {
	var e successorEnvelope
	if err := canonicaljson.DecodeStrict(file, &e); err != nil {
		return "", fmt.Errorf("%w: %v", ErrSuccessorUnreadable, err)
	}
	if e.Kind != successorEnvelopeKind || e.Algorithm != crypto.SigAlg {
		return "", fmt.Errorf("%w: kind %q, algorithm %q", ErrSuccessorUnreadable, e.Kind, e.Algorithm)
	}
	pub, err := base64.StdEncoding.Strict().DecodeString(e.PublicKey)
	if err != nil || len(pub) == 0 {
		return "", fmt.Errorf("%w: the public key does not decode", ErrSuccessorUnreadable)
	}
	if err := crypto.ParsePublicKey(pub); err != nil {
		return "", fmt.Errorf("%w: %v", ErrSuccessorUnreadable, err)
	}
	if !crypto.VerifyFingerprint(pub, e.Fingerprint) {
		return "", fmt.Errorf("%w: its fingerprint is not its key's", ErrSuccessorUnreadable)
	}
	env, err := envelopeOf(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(env)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func SetSuccessorAside(successorKeyFile []byte, identityKeyPath string) (bool, error) {
	env, err := SuccessorEnvelope(successorKeyFile)
	if err != nil {
		return false, err
	}
	return PublishReplacing(append(env, '\n'), SuccessorPendingPath(identityKeyPath))
}

type SuccessorClaim struct {
	Commitment string
	path       string
}

func (c *SuccessorClaim) Recorded() error {
	if err := os.Remove(c.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func TakeSuccessor(identityKeyPath string, recorded func(commitment string) (bool, error)) (*SuccessorClaim, error) {
	pending, claimed := SuccessorPendingPath(identityKeyPath), successorClaimedPath(identityKeyPath)
	_, err := os.Lstat(claimed)
	switch {
	case err == nil:

		if _, err := os.Lstat(pending); err == nil {
			if err := os.Remove(claimed); err != nil {
				return nil, err
			}
			if err := os.Rename(pending, claimed); err != nil {
				return nil, notTaken(err)
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Rename(pending, claimed); err != nil {
			return nil, notTaken(err)
		}
	default:
		return nil, err
	}
	file, err := readBounded(claimed)
	if err != nil {
		return nil, err
	}
	commitment, err := SuccessorCommitment(file)
	if err != nil {
		return nil, err
	}
	claim := &SuccessorClaim{Commitment: commitment, path: claimed}
	done, err := recorded(commitment)
	if err != nil {
		return nil, err
	}
	if done {
		return nil, claim.Recorded()
	}
	return claim, nil
}

func notTaken(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	const most = 64 << 10
	b, err := io.ReadAll(io.LimitReader(f, most+1))
	if err != nil {
		return nil, err
	}
	if len(b) > most {
		return nil, fmt.Errorf("%w: larger than any successor envelope", ErrSuccessorUnreadable)
	}
	return b, nil
}

func SuccessorSetAside(identityKeyPath string) (string, error) {
	for _, p := range []string{SuccessorPendingPath(identityKeyPath), successorClaimedPath(identityKeyPath)} {
		file, err := readBounded(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		return SuccessorCommitment(file)
	}
	return "", nil
}
