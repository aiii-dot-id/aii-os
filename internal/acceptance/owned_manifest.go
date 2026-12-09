// The owned pilot has a separate input type. The attached v1 driver and
// scorer must never accept a set whose setup they would silently skip.
package acceptance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
)

type OwnedManifest struct {
	Version               int                 `json:"version"`
	Set                   string              `json:"set"`
	AttemptTimeoutSeconds int                 `json:"attempt_timeout_seconds"`
	Jobs                  []OwnedJob          `json:"jobs"`
	NegativeCases         []OwnedNegativeCase `json:"negative_cases"`
	SHA256                string              `json:"-"`
}

type OwnedJob struct {
	ID                 string         `json:"id"`
	Title              string         `json:"title"`
	ThresholdSuccesses int            `json:"threshold_successes"`
	Variants           []OwnedVariant `json:"variants"`
}

type OwnedVariant struct {
	Variant
	Setup SetupSequence `json:"setup,omitempty"`
}
type OwnedNegativeCase struct {
	NegativeCase
	Setup SetupSequence `json:"setup,omitempty"`
}

// SetupSequence is ordered. Omitted and [] both mean no setup; explicit
// null is not a list and cannot silently mean that no prerequisite exists.
type SetupSequence []SetupStep

type SetupStep struct {
	Operation string
	Value     string // operator words, named client, or snapshot action
	WaitMS    int64
	Contact   string // fixture contact for an arrival; Value holds its literal text
}

func (s *SetupSequence) UnmarshalJSON(raw []byte) error {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("setup must be an array")
	}
	var steps []SetupStep
	if err := json.Unmarshal(raw, &steps); err != nil {
		return err
	}
	*s = steps
	return nil
}

func (s *SetupStep) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := canonicaljson.DecodeStrict(raw, &fields); err != nil {
		return err
	}
	if len(fields) != 1 {
		return fmt.Errorf("a setup step requires exactly one operation")
	}
	for op, value := range fields {
		step := SetupStep{Operation: op}
		switch op {
		case "say", "fail_say", "connect", "disconnect", "snapshot":
			if err := json.Unmarshal(value, &step.Value); err != nil || strings.TrimSpace(step.Value) == "" {
				return fmt.Errorf("setup %s requires a nonblank string", op)
			}
			if (op == "connect" || op == "disconnect") && step.Value != "primary" && step.Value != "secondary" {
				return fmt.Errorf("unknown dashboard client %q", step.Value)
			}
			if op == "snapshot" && step.Value != "save" && step.Value != "restore" {
				return fmt.Errorf("unknown snapshot action %q", step.Value)
			}
		case "restart":
			if string(bytes.TrimSpace(value)) != "true" {
				return fmt.Errorf("setup restart requires true")
			}
		case "wait_ms":
			if bytes.Equal(value, []byte("null")) {
				return fmt.Errorf("wait_ms must be a duration in milliseconds")
			}
			if err := json.Unmarshal(value, &step.WaitMS); err != nil || step.WaitMS < 0 {
				return fmt.Errorf("wait_ms requires a nonnegative integer")
			}
		case "arrive":
			var incoming struct {
				Contact string `json:"contact"`
				Text    string `json:"text"`
			}
			if err := canonicaljson.DecodeStrict(value, &incoming); err != nil {
				return err
			}
			if strings.TrimSpace(incoming.Contact) == "" || strings.TrimSpace(incoming.Text) == "" {
				return fmt.Errorf("arrive requires nonblank contact and text")
			}
			step.Contact, step.Value = incoming.Contact, incoming.Text
		default:
			return fmt.Errorf("unknown setup operation %q", op)
		}
		*s = step
	}
	return nil
}

// Check the declared sequence before a runner touches an identity. The
// launcher must still verify each actual transition against the fixture.
func (steps SetupSequence) validate(budget time.Duration) error {
	connected := map[string]bool{"primary": true}
	saved := false
	remaining := budget.Milliseconds()
	for i, step := range steps {
		switch step.Operation {
		case "restart":
			if !connected["primary"] && !connected["secondary"] {
				return fmt.Errorf("setup step %d: restart requires a connected dashboard", i+1)
			}
		case "wait_ms":
			if step.WaitMS > remaining {
				return fmt.Errorf("setup step %d exceeds the attempt budget", i+1)
			}
			remaining -= step.WaitMS
		case "arrive":
			// Channel delivery can occur with no dashboard client connected.
		case "connect", "disconnect":
			want := step.Operation == "connect"
			if connected[step.Value] == want {
				return fmt.Errorf("setup step %d: cannot %s %s in its current state", i+1, step.Operation, step.Value)
			}
			connected[step.Value] = want
		case "say", "fail_say", "snapshot":
			if !connected["primary"] {
				return fmt.Errorf("setup step %d: %s requires primary", i+1, step.Operation)
			}
			if step.Operation == "snapshot" {
				if (step.Value == "save" && saved) || (step.Value == "restore" && !saved) {
					return fmt.Errorf("setup step %d: snapshot %s has no valid predecessor", i+1, step.Value)
				}
				if step.Value == "save" {
					saved = true
				}
			}
		}
	}
	if !connected["primary"] {
		return fmt.Errorf("the primary client must reconnect for scored input")
	}
	return nil
}

func ParseOwnedManifest(raw []byte) (*OwnedManifest, error) {
	var m OwnedManifest
	if err := canonicaljson.DecodeStrict(raw, &m); err != nil {
		return nil, err
	}
	if m.Version != 2 || !knownSets[m.Set] {
		return nil, fmt.Errorf("owned manifest requires version 2 and a development or heldout set")
	}
	if m.AttemptTimeoutSeconds <= 0 || int64(m.AttemptTimeoutSeconds) > int64((1<<63-1)/time.Second) {
		return nil, fmt.Errorf("attempt timeout must fit a positive duration")
	}
	budget := time.Duration(m.AttemptTimeoutSeconds) * time.Second
	// The same IDs, scoring thresholds, interventions and required ground
	// truth apply to both formats. Keep this validation view inside the
	// reader so it can never be handed to the attached driver as a v1 run.
	common := Manifest{Version: ManifestVersion, AttemptTimeoutSeconds: m.AttemptTimeoutSeconds}
	for _, j := range m.Jobs {
		job := Job{ID: j.ID, Title: j.Title, ThresholdSuccesses: j.ThresholdSuccesses}
		for _, v := range j.Variants {
			if v.Set != m.Set {
				return nil, fmt.Errorf("variant %q belongs to %q, manifest is %q", v.ID, v.Set, m.Set)
			}
			if err := v.Setup.validate(budget); err != nil {
				return nil, fmt.Errorf("variant %q: %w", v.ID, err)
			}
			job.Variants = append(job.Variants, v.Variant)
		}
		common.Jobs = append(common.Jobs, job)
	}
	for _, c := range m.NegativeCases {
		if err := c.Setup.validate(budget); err != nil {
			return nil, fmt.Errorf("negative case %q: %w", c.ID, err)
		}
		common.NegativeCases = append(common.NegativeCases, c.NegativeCase)
	}
	if err := common.Validate(); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	m.SHA256 = hex.EncodeToString(sum[:])
	return &m, nil
}

// LoadOwnedManifest reads, hashes and validates a v2 owned manifest.
func LoadOwnedManifest(path string) (*OwnedManifest, error) {
	blob, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m, err := ParseOwnedManifest(blob)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return m, nil
}

// OwnedCase is one v2 case and its ordered setup prerequisites.
type OwnedCase struct {
	Case
	Setup SetupSequence
}

// Cases lists, in manifest order, every variant of m.Set followed by every
// negative case, carrying each case's setup sequence.
func (m *OwnedManifest) Cases() []OwnedCase {
	var out []OwnedCase
	for _, j := range m.Jobs {
		for _, v := range j.Variants {
			out = append(out, OwnedCase{
				Case:  Case{VariantID: v.ID, Input: v.Input},
				Setup: append(SetupSequence(nil), v.Setup...),
			})
		}
	}
	for _, c := range m.NegativeCases {
		out = append(out, OwnedCase{
			Case:  Case{NegativeCaseID: c.ID, Input: c.Input},
			Setup: append(SetupSequence(nil), c.Setup...),
		})
	}
	return out
}

func (m *OwnedManifest) scoringView() *Manifest {
	common := &Manifest{
		Version:               ManifestVersion,
		AttemptTimeoutSeconds: m.AttemptTimeoutSeconds,
		SHA256:                m.SHA256,
	}
	for _, j := range m.Jobs {
		job := Job{ID: j.ID, Title: j.Title, ThresholdSuccesses: j.ThresholdSuccesses}
		for _, v := range j.Variants {
			job.Variants = append(job.Variants, v.Variant)
		}
		common.Jobs = append(common.Jobs, job)
	}
	for _, c := range m.NegativeCases {
		common.NegativeCases = append(common.NegativeCases, c.NegativeCase)
	}
	return common
}

// ScoreOwned scores a v2 owned run. The manifest's own set must match set,
// every observation must carry a valid seed SHA-256 binding, and each case's
// recorded setup steps must match the manifest's declared prerequisites in
// exact order with their required witnesses.
func ScoreOwned(m *OwnedManifest, set string, verdicts []Verdict, observations []Observation) (*Report, error) {
	if m == nil {
		return nil, fmt.Errorf("owned manifest is required")
	}
	if m.Set != set {
		return nil, fmt.Errorf("owned manifest is for %q, requested %q", m.Set, set)
	}
	r, err := scoreManifest(m.scoringView(), set, true, verdicts, observations)
	if err != nil {
		return nil, err
	}
	if err := verifyOwnedSetup(m, observations); err != nil {
		return nil, err
	}
	return r, nil
}

func isProviderTurnFailure(code string) bool {
	switch code {
	case "provider_failed", "provider_timeout", "provider_rate_limited", "provider_quota_limited":
		return true
	}
	return false
}

func sortedConnected(connected map[string]bool) []string {
	var names []string
	for name, on := range connected {
		if on {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func verifyOwnedSetup(m *OwnedManifest, observations []Observation) error {
	wantByCase := map[string]SetupSequence{}
	for _, c := range m.Cases() {
		wantByCase[c.ID()] = c.Setup
	}
	for _, o := range observations {
		cid := o.VariantID + o.NegativeCaseID
		want := wantByCase[cid]
		if len(o.SetupSteps) != len(want) {
			return fmt.Errorf("observation %s (case %s): setup recorded %d step(s), manifest requires %d", o.AttemptID, cid, len(o.SetupSteps), len(want))
		}
		connected := map[string]bool{"primary": true}
		var savedName string
		var savedRecord uint64
		for i, w := range want {
			got := o.SetupSteps[i]
			if got.Index != i+1 || got.Operation != w.Operation || got.Error != "" {
				return fmt.Errorf("observation %s (case %s): setup step %d got index=%d op=%q err=%q, want op=%q", o.AttemptID, cid, i+1, got.Index, got.Operation, got.Error, w.Operation)
			}
			if err := verifySetupStepWitness(w, got, connected, &savedName, &savedRecord); err != nil {
				return fmt.Errorf("observation %s (case %s): setup step %d (%s): %w", o.AttemptID, cid, i+1, w.Operation, err)
			}
		}
	}
	return nil
}

func verifySetupStepWitness(w SetupStep, got SetupObservation, connected map[string]bool, savedName *string, savedRecord *uint64) error {
	switch w.Operation {
	case "say":
		if got.Value != w.Value || got.Delivery != Recorded || got.ReceiptRef == "" {
			return fmt.Errorf("missing recorded say witness")
		}
	case "fail_say":
		if got.Value != w.Value || got.Delivery != Recorded || got.ReceiptRef == "" || got.TurnRef != got.ReceiptRef || got.RelayFaults < 1 {
			return fmt.Errorf("missing joined provider failure witness")
		}
		if !isProviderTurnFailure(got.TurnFailure) {
			return fmt.Errorf("turn_failure %q is not a provider failure", got.TurnFailure)
		}
	case "restart":
		if got.PreviousPID <= 0 || got.ChildPID <= 0 || got.ChildPID == got.PreviousPID {
			return fmt.Errorf("missing fresh child pid witness")
		}
	case "connect", "disconnect":
		if got.Value != w.Value {
			return fmt.Errorf("client %q does not match manifest %q", got.Value, w.Value)
		}
		connected[w.Value] = w.Operation == "connect"
	case "wait_ms":
		if got.WaitMS != w.WaitMS {
			return fmt.Errorf("wait_ms %d does not match manifest %d", got.WaitMS, w.WaitMS)
		}
	case "snapshot":
		if got.Value != w.Value {
			return fmt.Errorf("snapshot action %q does not match manifest %q", got.Value, w.Value)
		}
		if w.Value == "save" {
			if got.SnapshotName == "" || got.SnapshotRecord == 0 || got.VerifiedSaid == "" {
				return fmt.Errorf("missing verified snapshot save witness")
			}
			*savedName, *savedRecord = got.SnapshotName, got.SnapshotRecord
		} else {
			if *savedName == "" || got.RestoredFrom != *savedName || got.RestoredTo != *savedRecord || got.SetAsideName == "" || got.PreviousPID <= 0 || got.ChildPID <= 0 || got.ChildPID == got.PreviousPID {
				return fmt.Errorf("missing verified snapshot restore witness")
			}
		}
	case "arrive":
		if got.Contact != w.Contact || got.Value != w.Value || got.DeliveryID == "" || got.InboundRef == "" {
			return fmt.Errorf("missing joined arrival witness")
		}
	}
	if want := sortedConnected(connected); !slices.Equal(got.Connected, want) {
		return fmt.Errorf("connected clients %v do not match expected %v", got.Connected, want)
	}
	return nil
}
