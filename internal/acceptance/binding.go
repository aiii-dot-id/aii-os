package acceptance

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// RunBinding records which run produced an observation. A held-out seal
// names the independently frozen artifact. Development never takes that seal.
type RunBinding struct {
	ID                string `json:"id"`
	Set               string `json:"set"`
	ManifestSHA256    string `json:"manifest_sha256"`
	CandidateCommit   string `json:"candidate_commit"`
	BinarySHA256      string `json:"binary_sha256"`
	SeedSHA256        string `json:"seed_sha256,omitempty"`
	HeldoutSealSHA256 string `json:"heldout_seal_sha256,omitempty"`
}

func hexDigest(s string, size int) bool {
	if len(s) != 2*size || s != strings.ToLower(s) {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (r RunBinding) Validate() error {
	switch {
	case strings.TrimSpace(r.ID) == "":
		return fmt.Errorf("missing run id")
	case !knownSets[r.Set]:
		return fmt.Errorf("unknown run set %q", r.Set)
	case !hexDigest(r.ManifestSHA256, sha256.Size):
		return fmt.Errorf("missing or invalid manifest SHA-256")
	case !hexDigest(r.CandidateCommit, 20) && !hexDigest(r.CandidateCommit, 32):
		return fmt.Errorf("candidate commit must be a full Git object id")
	case !hexDigest(r.BinarySHA256, sha256.Size):
		return fmt.Errorf("missing or invalid binary SHA-256")
	case r.SeedSHA256 != "" && !hexDigest(r.SeedSHA256, sha256.Size):
		return fmt.Errorf("invalid seed SHA-256")
	case r.Set == Heldout && !hexDigest(r.HeldoutSealSHA256, sha256.Size):
		return fmt.Errorf("held-out run requires its frozen seal SHA-256")
	case r.Set == Development && r.HeldoutSealSHA256 != "":
		return fmt.Errorf("development run cannot carry a held-out seal")
	}
	return nil
}

// checkBindings runs after the case/attempt join has proved one-to-one coverage.
func checkBindings(m *Manifest, set string, requireSeed bool, attempts map[string][]attempt) (RunBinding, error) {
	var run RunBinding
	for _, pairs := range attempts {
		a := pairs[0]
		o, v := a.observation, a.verdict
		if err := o.Run.Validate(); err != nil {
			return run, fmt.Errorf("observation %s: %w", o.AttemptID, err)
		}
		if requireSeed && !hexDigest(o.Run.SeedSHA256, sha256.Size) {
			return run, fmt.Errorf("observation %s: owned run requires a seed SHA-256 binding", o.AttemptID)
		}
		if !requireSeed && o.Run.SeedSHA256 != "" {
			return run, fmt.Errorf("observation %s: attached v1 run cannot carry a seed SHA-256", o.AttemptID)
		}
		if o.Run.Set != set || o.Run.ManifestSHA256 != m.SHA256 {
			return run, fmt.Errorf("observation %s belongs to a different frozen manifest or set", o.AttemptID)
		}
		if run.ID != "" && o.Run != run {
			return run, fmt.Errorf("observation %s belongs to a different run or candidate", o.AttemptID)
		}
		if v.RunID != o.Run.ID || !hexDigest(o.SHA256, sha256.Size) || v.ObservationSHA256 != o.SHA256 {
			return run, fmt.Errorf("verdict %s must name its run and the exact observation SHA-256", v.AttemptID)
		}
		run = o.Run
	}
	if run.ID == "" {
		return run, fmt.Errorf("no bound observations")
	}
	return run, nil
}
