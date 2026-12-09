package genesis

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
)

var ErrRing5KeyRevoked = errors.New("The Ring 5 key served to this identity has been revoked by the platform: retry once the current chain is reachable.")

//go:embed ring5_revoked_keys.json
var shippedRing5RevokedKeysJSON []byte

type ring5RevokedKeysDoc struct {
	RevokedKeyIDs []string `json:"revoked_key_ids"`
}

var shippedRing5RevokedKeys = sync.OnceValue(func() map[string]struct{} {
	keys, err := ParseRing5RevokedKeys(shippedRing5RevokedKeysJSON)
	if err != nil {
		panic(fmt.Sprintf("genesis: embedded Ring 5 revoked key list invalid — broken build: %v", err))
	}
	set := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		set[k] = struct{}{}
	}
	return set
})

func ShippedRing5RevokedKeys() []string {
	set := shippedRing5RevokedKeys()
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func ParseRing5RevokedKeys(raw []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var doc ring5RevokedKeysDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse ring5_revoked_keys.json: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse ring5_revoked_keys.json: unexpected trailing content")
	}
	if doc.RevokedKeyIDs == nil {
		return nil, fmt.Errorf("ring5_revoked_keys.json: revoked_key_ids array is required")
	}
	seen := make(map[string]struct{}, len(doc.RevokedKeyIDs))
	out := make([]string, 0, len(doc.RevokedKeyIDs))
	for _, k := range doc.RevokedKeyIDs {
		if err := validateRing5KeyID(k); err != nil {
			return nil, fmt.Errorf("ring5_revoked_keys.json: %w", err)
		}
		if _, dup := seen[k]; dup {
			return nil, fmt.Errorf("ring5_revoked_keys.json: duplicate key_id %s", k)
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	slices.Sort(out)
	return out, nil
}

func validateRing5KeyID(k string) error {
	suffix, ok := strings.CutPrefix(k, "aiii_ring5_")
	if !ok || suffix == "" || strings.TrimSpace(k) != k || strings.ContainsAny(k, " \t\r\n") {
		return fmt.Errorf("invalid Ring 5 key_id %q: expected aiii_ring5_<id>", k)
	}
	return nil
}

func CheckRing5RevokedKeyCut(previousShipped, candidateShipped []string, live Ring5ManifestRetirement) error {
	if err := validateRing5KeyID(live.KeyID); err != nil {
		return fmt.Errorf("live manifest active key_id: %w", err)
	}
	prevSet, err := keyIDSet("previous shipped", previousShipped)
	if err != nil {
		return err
	}
	candSet, err := keyIDSet("candidate shipped", candidateShipped)
	if err != nil {
		return err
	}
	liveSet := make(map[string]struct{}, len(live.RevokedKeyIDs))
	for _, k := range live.RevokedKeyIDs {
		if err := validateRing5KeyID(k); err != nil {
			return fmt.Errorf("live manifest revoked_key_ids: %w", err)
		}
		liveSet[k] = struct{}{}
	}
	if _, ok := prevSet[live.KeyID]; ok {
		return fmt.Errorf("active Ring 5 key_id %s was already revoked in the previous release's shipped list", live.KeyID)
	}
	if _, ok := liveSet[live.KeyID]; ok {
		return fmt.Errorf("live Ring 5 manifest revokes its own active key_id %s", live.KeyID)
	}
	if _, ok := candSet[live.KeyID]; ok {
		return fmt.Errorf("candidate Ring 5 revoked key list includes the live active key_id %s", live.KeyID)
	}

	expected := make(map[string]struct{}, len(prevSet)+len(liveSet))
	for k := range prevSet {
		expected[k] = struct{}{}
		if _, ok := candSet[k]; !ok {
			return fmt.Errorf("candidate Ring 5 revoked key list dropped previously shipped key_id %s", k)
		}
	}
	for k := range liveSet {
		expected[k] = struct{}{}
		if _, ok := candSet[k]; !ok {
			return fmt.Errorf("candidate Ring 5 revoked key list omits live manifest revoked key_id %s", k)
		}
	}
	for k := range candSet {
		if _, ok := expected[k]; !ok {
			return fmt.Errorf("candidate Ring 5 revoked key list carries extra key_id %s not revoked by the previous release or live manifest", k)
		}
	}
	return nil
}

func keyIDSet(label string, list []string) (map[string]struct{}, error) {
	set := make(map[string]struct{}, len(list))
	for _, k := range list {
		if err := validateRing5KeyID(k); err != nil {
			return nil, fmt.Errorf("%s list: %w", label, err)
		}
		if _, dup := set[k]; dup {
			return nil, fmt.Errorf("%s list: duplicate key_id %s", label, k)
		}
		set[k] = struct{}{}
	}
	return set, nil
}

var (
	revokedRing5KeysTestMu sync.RWMutex
	revokedRing5KeysTest   map[string]struct{}
)

func AddRevokedRing5KeysForTest(keyIDs ...string) (restore func()) {
	if !testing.Testing() {
		panic("genesis: AddRevokedRing5KeysForTest called outside a test binary")
	}
	revokedRing5KeysTestMu.Lock()
	prev := revokedRing5KeysTest
	next := make(map[string]struct{}, len(prev)+len(keyIDs))
	for k := range prev {
		next[k] = struct{}{}
	}
	for _, k := range keyIDs {
		next[k] = struct{}{}
	}
	revokedRing5KeysTest = next
	revokedRing5KeysTestMu.Unlock()
	return func() {
		revokedRing5KeysTestMu.Lock()
		revokedRing5KeysTest = prev
		revokedRing5KeysTestMu.Unlock()
	}
}

func isRevokedRing5Key(keyID string) bool {
	if _, ok := shippedRing5RevokedKeys()[keyID]; ok {
		return true
	}
	revokedRing5KeysTestMu.RLock()
	_, ok := revokedRing5KeysTest[keyID]
	revokedRing5KeysTestMu.RUnlock()
	return ok
}
