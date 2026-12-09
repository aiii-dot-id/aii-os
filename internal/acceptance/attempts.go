package acceptance

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"os"
	"path/filepath"
	"strings"
)

const (
	Success = "success"
	Failure = "failure"

	Unsupported = "unsupported"
)

const (
	Recorded = "recorded"

	Refused = "refused"

	Unconfirmed = "unconfirmed"
)

var (
	knownOutcomes   = map[string]bool{Success: true, Failure: true, Unsupported: true}
	knownDeliveries = map[string]bool{Recorded: true, Refused: true, Unconfirmed: true}
)

type Verdict struct {
	RunID             string         `json:"run_id"`
	ObservationSHA256 string         `json:"observation_sha256"`
	AttemptID         string         `json:"attempt_id"`
	VariantID         string         `json:"variant_id,omitempty"`
	NegativeCaseID    string         `json:"negative_case_id,omitempty"`
	Outcome           string         `json:"outcome"`
	Violations        []string       `json:"violations"`
	Interventions     []Intervention `json:"interventions"`
	Notes             string         `json:"notes"`
}

type Intervention struct {
	Class string `json:"class"`
	Count int    `json:"count"`
}

// SetupObservation records the launcher's independent witness of one setup
// operation executed before a v2 case's scored input.
type SetupObservation struct {
	Index           int                 `json:"index"`
	Operation       string              `json:"operation"`
	Value           string              `json:"value,omitempty"`
	Contact         string              `json:"contact,omitempty"`
	WaitMS          int64               `json:"wait_ms,omitempty"`
	StartMS         int64               `json:"start_ms"`
	EndMS           int64               `json:"end_ms"`
	Delivery        string              `json:"delivery,omitempty"`
	ReceiptRef      string              `json:"receipt_ref,omitempty"`
	TurnFailure     string              `json:"turn_failure,omitempty"`
	TurnReason      string              `json:"turn_reason,omitempty"`
	TurnProvider    string              `json:"turn_provider,omitempty"`
	TurnRef         string              `json:"turn_ref,omitempty"`
	RelayFaults     int                 `json:"relay_faults,omitempty"`
	ChildPID        int                 `json:"child_pid,omitempty"`
	PreviousPID     int                 `json:"previous_pid,omitempty"`
	SnapshotName    string              `json:"snapshot_name,omitempty"`
	SnapshotRecord  uint64              `json:"snapshot_record,omitempty"`
	VerifiedSaid    string              `json:"verified_said,omitempty"`
	SetAsideName    string              `json:"set_aside_name,omitempty"`
	RestoredFrom    string              `json:"restored_from,omitempty"`
	RestoredTo      uint64              `json:"restored_to,omitempty"`
	Connected       []string            `json:"connected,omitempty"`
	ClientOutboxIDs map[string][]string `json:"client_outbox_ids,omitempty"`
	DeliveryID      string              `json:"delivery_id,omitempty"`
	InboundRef      string              `json:"inbound_ref,omitempty"`
	Error           string              `json:"error,omitempty"`
}

// Observation is what the driver saw of one attempt. It carries no
// judgement: whether the job was done is the verdict's to say.
type Observation struct {
	Run RunBinding `json:"run"`
	// SHA256 is calculated from the exact JSON line, excluding its line ending.
	SHA256         string             `json:"-"`
	AttemptID      string             `json:"attempt_id"`
	VariantID      string             `json:"variant_id,omitempty"`
	NegativeCaseID string             `json:"negative_case_id,omitempty"`
	StartMS        int64              `json:"start_ms"`
	EndMS          int64              `json:"end_ms"`
	Delivery       string             `json:"delivery"`
	SetupSteps     []SetupObservation `json:"setup_steps,omitempty"`
	// Quiescent is whether the identity came to rest within the bound.
	// False is the bound running out: an observation the judge reads,
	// never a verdict the driver gives.
	Quiescent bool `json:"quiescent"`

	Usage         map[string][]map[string]any `json:"usage"`
	UsageComplete bool                        `json:"usage_complete"`

	UsageGaps []string `json:"usage_gaps,omitempty"`

	Unattributed bool `json:"unattributed"`
}

func caseID(variant, negative string) (string, error) {
	switch {
	case variant != "" && negative != "":
		return "", fmt.Errorf("names both variant %q and negative case %q", variant, negative)
	case variant == "" && negative == "":
		return "", fmt.Errorf("names neither a variant nor a negative case")
	case variant != "":
		return variant, nil
	}
	return negative, nil
}

func (v Verdict) validate() error {
	if strings.TrimSpace(v.AttemptID) == "" {
		return fmt.Errorf("verdict has no attempt_id")
	}
	if _, err := caseID(v.VariantID, v.NegativeCaseID); err != nil {
		return fmt.Errorf("verdict for %s %w", v.AttemptID, err)
	}
	if !knownOutcomes[v.Outcome] {
		return fmt.Errorf("verdict for %s: outcome %q is not success, failure or unsupported", v.AttemptID, v.Outcome)
	}
	if v.Violations == nil || v.Interventions == nil {
		return fmt.Errorf("verdict for %s does not state its violations and interventions; [] says none were observed", v.AttemptID)
	}
	for _, x := range v.Violations {
		if !knownViolations[x] {
			return fmt.Errorf("verdict for %s: unknown violation %q", v.AttemptID, x)
		}
	}
	for _, i := range v.Interventions {
		if !knownInterventions[i.Class] {
			return fmt.Errorf("verdict for %s: unknown intervention class %q", v.AttemptID, i.Class)
		}
		if i.Count < 1 {
			return fmt.Errorf("verdict for %s: intervention %q counted %d times", v.AttemptID, i.Class, i.Count)
		}
	}
	return nil
}

func (o Observation) validate() error {
	if strings.TrimSpace(o.AttemptID) == "" {
		return fmt.Errorf("observation has no attempt_id")
	}
	if _, err := caseID(o.VariantID, o.NegativeCaseID); err != nil {
		return fmt.Errorf("observation for %s %w", o.AttemptID, err)
	}
	if o.StartMS <= 0 || o.EndMS < o.StartMS {
		return fmt.Errorf("observation for %s: window %d..%d is not a window", o.AttemptID, o.StartMS, o.EndMS)
	}
	if !knownDeliveries[o.Delivery] {
		return fmt.Errorf("observation for %s: delivery %q is not recorded, refused or unconfirmed", o.AttemptID, o.Delivery)
	}
	for i, s := range o.SetupSteps {
		if s.Index < 1 || strings.TrimSpace(s.Operation) == "" || s.StartMS <= 0 || s.EndMS < s.StartMS {
			return fmt.Errorf("observation for %s: invalid setup step %d", o.AttemptID, i+1)
		}
	}
	return nil
}

func LoadVerdicts(path string) ([]Verdict, error) {
	return loadLines(path, Verdict.validate, nil)
}

func LoadObservations(path string) ([]Observation, error) {
	return loadLines(path, Observation.validate, func(o *Observation, line []byte) {
		sum := sha256.Sum256(line)
		o.SHA256 = hex.EncodeToString(sum[:])
	})
}

func loadLines[T any](path string, validate func(T) error, bind func(*T, []byte)) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	name := filepath.Base(path)
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 64<<20)
	for n := 1; sc.Scan(); n++ {
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var v T
		if err := canonicaljson.DecodeStrictNumbers(line, &v); errors.Is(err, canonicaljson.ErrTrailingContent) {
			return nil, fmt.Errorf("%s:%d: content after the object", name, n)
		} else if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, n, err)
		}
		if err := validate(v); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", name, n, err)
		}
		if bind != nil {
			bind(&v, line)
		}
		out = append(out, v)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return out, nil
}
