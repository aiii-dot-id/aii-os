package updates

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/version"
)

const (
	rollbackCauseUnfinishedUpdate  = "unfinished_update"
	rollbackCauseUnrecordedFailure = "unrecorded_failure"
)

type noteFailedOutcome int

const (
	failedBarNone noteFailedOutcome = iota
	failedBarWritten
	failedBarRenamed
	failedBarRenamedUnsynced
	failedBarUnrecorded
)

func compareFailedOrder(a, b failedUpdate) int {
	va, vb := version.Valid(a.Version), version.Valid(b.Version)
	switch {
	case va && vb:
		if cmp := version.Compare(a.Version, b.Version); cmp != 0 {
			return cmp
		}
	case va && !vb:
		return 1
	case !va && vb:
		return -1
	default:
		if a.Version != b.Version {
			if a.Version > b.Version {
				return 1
			}
			return -1
		}
	}
	if a.At.After(b.At) {
		return 1
	}
	if b.At.After(a.At) {
		return -1
	}
	return 0
}

func mergeFailedBars(entries ...failedUpdate) (failedUpdate, []failedUpdate) {
	byVer := map[string]failedUpdate{}
	for _, raw := range entries {
		if raw.Version == "" {
			continue
		}
		clean := failedUpdate{
			Version:   raw.Version,
			NewSHA256: raw.NewSHA256,
			At:        raw.At,
			Cause:     raw.Cause,
		}
		prev, ok := byVer[clean.Version]
		if !ok {
			byVer[clean.Version] = clean
			continue
		}

		if clean.At.After(prev.At) || (prev.At.IsZero() && !clean.At.IsZero()) {
			if clean.NewSHA256 == "" {
				clean.NewSHA256 = prev.NewSHA256
			}
			if clean.Cause == "" {
				clean.Cause = prev.Cause
			}
			byVer[clean.Version] = clean
			continue
		}
		if prev.NewSHA256 == "" && clean.NewSHA256 != "" {
			prev.NewSHA256 = clean.NewSHA256
		}
		if prev.Cause == "" && clean.Cause != "" {
			prev.Cause = clean.Cause
		}
		byVer[clean.Version] = prev
	}
	if len(byVer) == 0 {
		return failedUpdate{}, nil
	}
	flat := make([]failedUpdate, 0, len(byVer))
	for _, e := range byVer {
		flat = append(flat, e)
	}
	sort.Slice(flat, func(i, j int) bool {
		return compareFailedOrder(flat[i], flat[j]) > 0
	})
	primary := flat[0]
	if len(flat) > 1 {
		primary.Also = append([]failedUpdate(nil), flat[1:]...)
	}
	return primary, flat
}

func flattenFailedUpdate(f failedUpdate) []failedUpdate {
	var out []failedUpdate
	if f.Version != "" {
		out = append(out, failedUpdate{
			Version:   f.Version,
			NewSHA256: f.NewSHA256,
			At:        f.At,
			Cause:     f.Cause,
		})
	}
	for _, a := range f.Also {
		if a.Version != "" {
			out = append(out, failedUpdate{
				Version:   a.Version,
				NewSHA256: a.NewSHA256,
				At:        a.At,
				Cause:     a.Cause,
			})
		}
	}
	for _, cf := range f.CarriedFailed {
		if cf.Version != "" {
			out = append(out, failedUpdate{
				Version:   cf.Version,
				NewSHA256: cf.NewSHA256,
				At:        cf.At,
				Cause:     cf.Cause,
			})
		}
	}
	_, flat := mergeFailedBars(out...)
	return flat
}

var readFailedFile = atomicfile.ReadFile

func (t target) readFailedEntries() (entries []failedUpdate, corrupt bool, present bool, readErr error) {
	if t.failed == "" {
		return nil, false, false, nil
	}
	raw, err := readFailedFile(t.failed)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, false, nil
	}
	if err != nil {
		return nil, false, true, err
	}
	var f failedUpdate
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, true, true, nil
	}
	return flattenFailedUpdate(f), false, true, nil
}

func (t target) barCoveredByHighest(ver string) bool {
	if ver == "" || !version.Valid(ver) {
		return false
	}
	h, ok := t.readHighest()
	return ok && version.Compare(h.Version, ver) > 0
}

func (t target) uncoveredBars(bars []failedUpdate) []failedUpdate {
	var out []failedUpdate
	for _, b := range bars {
		if b.Version == "" || t.barCoveredByHighest(b.Version) {
			continue
		}
		out = append(out, b)
	}
	_, flat := mergeFailedBars(out...)
	return flat
}

func (t target) retainedBarsOf(pend updatePending) ([]failedUpdate, error) {
	var bars []failedUpdate
	bars = append(bars, pend.CarriedFailed...)
	if pend.Version != "" && pend.Phase != phaseAbortedPrePublish {
		have, err := readImageHash(t.path)
		if err != nil {
			return nil, fmt.Errorf("cannot verify installed image %s against retained update record %s: %w", t.path, t.record, err)
		}
		if have != pend.NewSHA256 {
			cause := rollbackCauseUnfinishedUpdate
			if pend.rollbackCommitted() {
				cause = rollbackCauseUnrecordedFailure
			}
			bars = append(bars, failedUpdate{
				Version:   pend.Version,
				NewSHA256: pend.NewSHA256,
				At:        pend.At,
				Cause:     cause,
			})
		}
	}
	_, flat := mergeFailedBars(bars...)
	return flat, nil
}

func (t target) retainedBarsFromRecord() (bars []failedUpdate, present bool, err error) {
	if t.record == "" || t.hasBackupOrRefusal() {
		return nil, false, nil
	}
	pend, ok, rerr := readRecord(t.record)
	if !ok {
		return nil, false, nil
	}
	if rerr != nil {
		return nil, true, rerr
	}
	bars, herr := t.retainedBarsOf(pend)
	return bars, true, herr
}

func (t target) writeFailedMerged(newBars []failedUpdate) error {
	if t.failed == "" {
		return errors.New("no failed-release record path")
	}
	existing, corrupt, _, readErr := t.readFailedEntries()
	if readErr != nil {
		return fmt.Errorf("read existing failed-release record %s before merge: %w", t.failed, readErr)
	}
	if corrupt {
		existing = nil
	}
	all := make([]failedUpdate, 0, len(existing)+len(newBars))
	all = append(all, existing...)
	all = append(all, newBars...)
	uncovered := t.uncoveredBars(all)
	if len(uncovered) == 0 {
		_ = os.Remove(t.failed)
		return nil
	}
	primary, _ := mergeFailedBars(uncovered...)
	raw, err := json.Marshal(primary)
	if err != nil {
		return err
	}
	return writeFailedFile(t.failed, raw, 0o644)
}

func (t target) pruneCoveredFailed() {
	if t.failed == "" {
		return
	}
	entries, corrupt, present, readErr := t.readFailedEntries()
	if !present || readErr != nil || corrupt {
		return
	}
	remaining := t.uncoveredBars(entries)
	if len(remaining) == len(entries) {
		return
	}
	if len(remaining) == 0 {
		_ = os.Remove(t.failed)
		return
	}
	primary, _ := mergeFailedBars(remaining...)
	if raw, err := json.Marshal(primary); err == nil {
		_ = writeFailedFile(t.failed, raw, 0o644)
	}
}

func canRenameRecordToFailed(t target, pend updatePending) bool {
	if t.record == "" || t.failed == "" || pend.Version == "" {
		return false
	}
	covered := map[string]bool{pend.Version: true}
	for _, cf := range t.uncoveredBars(pend.CarriedFailed) {
		if version.Valid(cf.Version) && version.Valid(pend.Version) && version.Compare(cf.Version, pend.Version) > 0 {
			return false
		}
		covered[cf.Version] = true
	}
	existing, corrupt, present, readErr := t.readFailedEntries()
	if readErr != nil {
		return false
	}
	if !present || corrupt {
		return true
	}
	for _, e := range t.uncoveredBars(existing) {
		if !covered[e.Version] {
			return false
		}
		if version.Valid(e.Version) && version.Valid(pend.Version) && version.Compare(e.Version, pend.Version) > 0 {
			return false
		}
	}
	return true
}

func (r recovery) recordFailedOutcome(pend updatePending, allowRename bool) noteFailedOutcome {
	if r.tgt.failed == "" {
		return failedBarNone
	}
	var bars []failedUpdate
	bars = append(bars, pend.CarriedFailed...)
	if pend.Version != "" {
		at := time.Now().UTC()
		bars = append(bars, failedUpdate{
			Version:   pend.Version,
			NewSHA256: pend.NewSHA256,
			At:        at,
		})
	}
	uncovered := r.tgt.uncoveredBars(bars)
	if len(uncovered) == 0 {
		return failedBarNone
	}
	writeErr := r.tgt.writeFailedMerged(uncovered)
	if writeErr == nil {
		return failedBarWritten
	}
	if allowRename && canRenameRecordToFailed(r.tgt, pend) {
		if rerr := os.Rename(r.record, r.tgt.failed); rerr == nil {
			if serr := syncDirFunc(filepath.Dir(r.tgt.failed)); serr != nil {
				logsink.Warn("updates.error", "the rollback could not write %s (%v) and renamed %s into its place, but syncing the directory failed (%v) — %s stands in the current view while durability across power loss is unproven", r.tgt.failed, writeErr, r.record, serr, r.tgt.failed)
				return failedBarRenamedUnsynced
			}
			logsink.Warn("updates.decision", "the rollback could not write %s (%v) — renamed %s into %s in place so %s stays blocked", r.tgt.failed, writeErr, r.record, r.tgt.failed, pend.Version)
			return failedBarRenamed
		}
	}
	logsink.Warn("updates.error", "the rollback could not record which release it undid at %s (%v) — keeping %s on disk until %s can be written or a newer release is verified", r.tgt.failed, writeErr, r.record, r.tgt.failed)
	return failedBarUnrecorded
}

func (r recovery) settleNoBackupRecord() {
	pend, present, err := readRecord(r.record)
	if !present || err != nil {
		return
	}
	bars, herr := r.tgt.retainedBarsOf(pend)
	if herr != nil {
		logsink.Warn("updates.refusal", "retained update record %s left untouched: %v", r.record, herr)
		return
	}
	r.settleBars(bars)
}

func (r recovery) settleCarriedBarsOnly(pend updatePending) {
	r.settleBars(pend.CarriedFailed)
}

func (r recovery) settleBars(bars []failedUpdate) {
	uncovered := r.tgt.uncoveredBars(bars)
	if len(uncovered) == 0 {
		if len(bars) > 0 {
			logsink.Info("updates.decision", "retiring retained update record %s — every carried failed release is below the verified floor", r.record)
		}
		_ = os.Remove(r.record)
		return
	}

	existing, corrupt, _, readErr := r.tgt.readFailedEntries()
	if readErr == nil && !corrupt && len(existing) > 0 {
		have := make(map[string]bool, len(existing))
		for _, e := range existing {
			have[e.Version] = true
		}
		allPresent := true
		for _, u := range uncovered {
			if !have[u.Version] {
				allPresent = false
				break
			}
		}
		if allPresent {
			_ = os.Remove(r.record)
			return
		}
	}
	if err := r.tgt.writeFailedMerged(uncovered); err == nil {
		_ = os.Remove(r.record)
		return
	}

}
