package continuity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/store"
)

type RestoreAssertion map[string]any

func (r *Runtime) AssertRestores(cfg Settings, native *RestoreSettlement, settledBefore bool, write func(RestoreAssertion) error) error {
	if r.w.Safe() {
		return nil
	}
	st := r.w.Store()
	said, err := st.RestoreAssertions()
	if err != nil {
		return fmt.Errorf("what the record says of restores could not be read, so none is asserted now: %w", err)
	}
	if native != nil && native.RestoreID != "" {
		if !saysID(said, native.RestoreID) {
			when := "first_start"
			if settledBefore {
				when = "later"
			}
			a := nativeAssertion(*native, when)
			if err := write(a); err != nil {
				return fmt.Errorf("the restore's assertion could not be appended; its settlement stays for the next start: %w", err)
			}
			said = append(said, assertionKey(a))
		}
	}

	sets, err := readSetAsideSets(cfg)
	if err != nil {
		return fmt.Errorf("what is kept aside does not read whole, so no restore found there is asserted now: %w", err)
	}
	for _, set := range sets {
		if set.Record.SetAsideAt == "" {
			continue
		}

		if set.Record.PutBackAt != "" {
			continue
		}
		if named(said, set) {
			continue
		}
		a := r.laterAssertion(cfg, set)
		if err := write(a); err != nil {
			return fmt.Errorf("a restore found in %s could not be asserted: %w", set.Name, err)
		}
		said = append(said, assertionKey(a))
	}

	if len(sets) == 0 {
		if last, ok, err := st.LastRestore(); err == nil && ok && !saysSettled(said, last.At) {
			if err := write(plainAssertion(last)); err != nil {
				return fmt.Errorf("the last restore could not be asserted: %w", err)
			}
		}
	}

	if native != nil {
		return r.RestoreAsserted(cfg)
	}
	return nil
}

func saysID(said []store.RestoreAssertion, id string) bool {
	for _, a := range said {
		if a.RestoreID == id {
			return true
		}
	}
	return false
}

func saysSettled(said []store.RestoreAssertion, at time.Time) bool {
	for _, a := range said {
		if t, err := time.Parse(time.RFC3339Nano, a.SettledAt); err == nil && t.Equal(at) {
			return true
		}
	}
	return false
}

func named(said []store.RestoreAssertion, set SetAside) bool {
	if set.Record.RestoreID != "" {
		return saysID(said, set.Record.RestoreID)
	}
	for _, a := range said {
		if a.SetAside == set.Name && a.SetAsideAt == set.Record.SetAsideAt && a.Identity == set.Record.Identity &&
			a.SourceName == set.Record.RestoredFrom && a.RestoredTo == set.Record.RestoredTo &&
			a.WasThrough == set.Record.WasThrough && a.Witnessed == set.Record.Witnessed {
			return true
		}
	}
	return false
}

func nativeAssertion(s RestoreSettlement, when string) RestoreAssertion {
	return assertion(restoreFields{id: s.RestoreID, source: s.Source, name: s.Name, digest: s.SourceDigest, setAside: s.SetAside,
		rec: s.Record, settledAt: s.At.UTC().Format(time.RFC3339Nano), said: when})
}

func (r *Runtime) laterAssertion(cfg Settings, set SetAside) RestoreAssertion {
	source := SourceSnapshot
	if setAsideNameRe.MatchString(set.Record.RestoredFrom) {
		source = SourceSetAside
	}
	return assertion(restoreFields{id: set.Record.RestoreID, source: source, name: set.Record.RestoredFrom,
		digest: r.sourceDigest(cfg, RestoreRequest{Source: source, Name: set.Record.RestoredFrom}), setAside: set.Name, rec: set.Record, said: "later"})
}

func plainAssertion(last store.Restore) RestoreAssertion {
	return assertion(restoreFields{source: last.Source, settledAt: last.At.UTC().Format(time.RFC3339Nano), said: "unbound", rec: RestoreRecord{Witnessed: -1}})
}

type restoreFields struct {
	id, source, name, digest, setAside, settledAt, said string
	rec                                                 RestoreRecord
}

func assertion(f restoreFields) RestoreAssertion {
	key := f.id
	if key == "" {
		sum := sha256.Sum256([]byte(strings.Join([]string{f.setAside, f.rec.SetAsideAt, f.rec.Identity, f.name, f.settledAt}, "\x00")))
		key = hex.EncodeToString(sum[:8])
	}
	restore := map[string]any{"source": f.source, "said": f.said, "restored_to": f.rec.RestoredTo, "was_through": f.rec.WasThrough, "witnessed": f.rec.Witnessed}
	for k, v := range map[string]string{"restore_id": f.id, "source_name": f.name, "source_digest": f.digest, "set_aside": f.setAside,
		"set_aside_at": f.rec.SetAsideAt, "identity": f.rec.Identity, "settled_at": f.settledAt} {
		if v != "" {
			restore[k] = v
		}
	}
	return RestoreAssertion{"id": "exp_restore_" + strings.TrimPrefix(key, "rid_"), "content": restoreWords(f), "category": "observation",
		"provenance": "system", "unmetabolized": true, "restore": restore}
}

func restoreWords(f restoreFields) string {
	if f.said == "unbound" {
		return "An earlier version of AII OS restored your record. What it put back cannot be shown here."
	}
	said := "Your operator restored your record"
	if f.name != "" {
		said += " from " + f.name
	}
	said += fmt.Sprintf(": it was put back to record %d.", f.rec.RestoredTo)
	if f.rec.WasThrough > 0 {
		said += fmt.Sprintf(" What you had lived after it, through record %d, is kept aside, whole.", f.rec.WasThrough)
	}
	if f.name != "" && f.digest == "" {
		said += " The copy it was put back from can't be read on this computer now, so what it held can't be checked here."
	}
	if f.said == "later" {
		said += " This was written down later, by a start that found the restore."
	}
	return said
}

func assertionKey(a RestoreAssertion) store.RestoreAssertion {
	m, _ := a["restore"].(map[string]any)
	str := func(k string) string { v, _ := m[k].(string); return v }
	u := func(k string) uint64 { v, _ := m[k].(uint64); return v }
	w, _ := m["witnessed"].(int64)
	return store.RestoreAssertion{RestoreID: str("restore_id"), SetAside: str("set_aside"), SetAsideAt: str("set_aside_at"),
		Identity: str("identity"), SourceName: str("source_name"), RestoredTo: u("restored_to"), WasThrough: u("was_through"),
		Witnessed: w, SettledAt: str("settled_at")}
}
