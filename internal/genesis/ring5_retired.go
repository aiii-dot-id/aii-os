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

var ErrRing5Superseded = errors.New("The Ring 5 bundle served to this identity has been replaced by the platform: retry once the current bundle is reachable.")

//go:embed ring5_retired.json
var shippedRing5RetiredJSON []byte

type ring5RetiredFloor struct {
	RetiredArtifactHashes []string `json:"retired_artifact_hashes"`
}

type Ring5ManifestRetirement struct {
	ManifestSHA256           string   `json:"manifest_sha256"`
	ArtifactVersion          string   `json:"artifact_version"`
	ArtifactHash             string   `json:"artifact_hash"`
	KeyID                    string   `json:"key_id"`
	SupersedesArtifactHashes []string `json:"supersedes_artifact_hashes"`
	RevokedArtifactHashes    []string `json:"revoked_artifact_hashes"`
	RevokedKeyIDs            []string `json:"revoked_key_ids"`
}

var shippedRing5Retired = sync.OnceValue(func() map[string]struct{} {
	hashes, err := ParseRing5RetiredFloor(shippedRing5RetiredJSON)
	if err != nil {
		panic(fmt.Sprintf("genesis: embedded Ring 5 retired artifact list invalid — broken build: %v", err))
	}
	set := make(map[string]struct{}, len(hashes))
	for _, h := range hashes {
		set[h] = struct{}{}
	}
	return set
})

func ShippedRing5RetiredHashes() []string {
	set := shippedRing5Retired()
	out := make([]string, 0, len(set))
	for h := range set {
		out = append(out, h)
	}
	slices.Sort(out)
	return out
}

func ParseRing5RetiredFloor(raw []byte) ([]string, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var doc ring5RetiredFloor
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("parse ring5_retired.json: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse ring5_retired.json: unexpected trailing content")
	}
	if doc.RetiredArtifactHashes == nil {
		return nil, fmt.Errorf("ring5_retired.json: retired_artifact_hashes array is required")
	}
	seen := make(map[string]struct{}, len(doc.RetiredArtifactHashes))
	out := make([]string, 0, len(doc.RetiredArtifactHashes))
	for _, h := range doc.RetiredArtifactHashes {
		if err := validateSHA256Prefixed(h); err != nil {
			return nil, fmt.Errorf("ring5_retired.json: %w", err)
		}
		if _, dup := seen[h]; dup {
			return nil, fmt.Errorf("ring5_retired.json: duplicate hash %s", h)
		}
		seen[h] = struct{}{}
		out = append(out, h)
	}
	slices.Sort(out)
	return out, nil
}

func validateSHA256Prefixed(h string) error {
	hexPart, ok := strings.CutPrefix(h, "sha256:")
	if !ok || len(hexPart) != 64 {
		return fmt.Errorf("invalid artifact hash %q: expected sha256:<64 lower-hex chars>", h)
	}
	for i := 0; i < len(hexPart); i++ {
		c := hexPart[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return fmt.Errorf("invalid artifact hash %q: non-lower-hex character", h)
		}
	}
	return nil
}

func CheckRing5RetiredHashCut(previousShipped, candidateShipped []string, live Ring5ManifestRetirement) error {
	if err := validateSHA256Prefixed(live.ArtifactHash); err != nil {
		return fmt.Errorf("live manifest active artifact_hash: %w", err)
	}
	prevSet, err := hashSet("previous shipped", previousShipped)
	if err != nil {
		return err
	}
	candSet, err := hashSet("candidate shipped", candidateShipped)
	if err != nil {
		return err
	}
	liveSet := make(map[string]struct{}, len(live.SupersedesArtifactHashes)+len(live.RevokedArtifactHashes))
	for _, h := range live.SupersedesArtifactHashes {
		if err := validateSHA256Prefixed(h); err != nil {
			return fmt.Errorf("live manifest supersedes_artifact_hashes: %w", err)
		}
		liveSet[h] = struct{}{}
	}
	for _, h := range live.RevokedArtifactHashes {
		if err := validateSHA256Prefixed(h); err != nil {
			return fmt.Errorf("live manifest revoked_artifact_hashes: %w", err)
		}
		liveSet[h] = struct{}{}
	}
	if _, ok := prevSet[live.ArtifactHash]; ok {
		return fmt.Errorf("active Ring 5 artifact_hash %s was already retired in the previous release's shipped list", live.ArtifactHash)
	}
	if _, ok := liveSet[live.ArtifactHash]; ok {
		return fmt.Errorf("live Ring 5 manifest retires its own active artifact_hash %s", live.ArtifactHash)
	}
	if _, ok := candSet[live.ArtifactHash]; ok {
		return fmt.Errorf("candidate Ring 5 retired list includes the live active artifact_hash %s", live.ArtifactHash)
	}

	expected := make(map[string]struct{}, len(prevSet)+len(liveSet))
	for h := range prevSet {
		expected[h] = struct{}{}
		if _, ok := candSet[h]; !ok {
			return fmt.Errorf("candidate Ring 5 retired list dropped previously shipped hash %s", h)
		}
	}
	for h := range liveSet {
		expected[h] = struct{}{}
		if _, ok := candSet[h]; !ok {
			return fmt.Errorf("candidate Ring 5 retired list omits live manifest retired hash %s", h)
		}
	}
	for h := range candSet {
		if _, ok := expected[h]; !ok {
			return fmt.Errorf("candidate Ring 5 retired list carries extra hash %s not retired by the previous release or live manifest", h)
		}
	}
	return nil
}

func hashSet(label string, list []string) (map[string]struct{}, error) {
	set := make(map[string]struct{}, len(list))
	for _, h := range list {
		if err := validateSHA256Prefixed(h); err != nil {
			return nil, fmt.Errorf("%s list: %w", label, err)
		}
		if _, dup := set[h]; dup {
			return nil, fmt.Errorf("%s list: duplicate hash %s", label, h)
		}
		set[h] = struct{}{}
	}
	return set, nil
}

var (
	retiredRing5TestMu     sync.RWMutex
	retiredRing5TestHashes map[string]struct{}
)

func AddRetiredRing5HashesForTest(hashes ...string) (restore func()) {
	if !testing.Testing() {
		panic("genesis: AddRetiredRing5HashesForTest called outside a test binary")
	}
	retiredRing5TestMu.Lock()
	prev := retiredRing5TestHashes
	next := make(map[string]struct{}, len(prev)+len(hashes))
	for h := range prev {
		next[h] = struct{}{}
	}
	for _, h := range hashes {
		next[h] = struct{}{}
	}
	retiredRing5TestHashes = next
	retiredRing5TestMu.Unlock()
	return func() {
		retiredRing5TestMu.Lock()
		retiredRing5TestHashes = prev
		retiredRing5TestMu.Unlock()
	}
}

func isRetiredRing5Hash(hash string) bool {
	if _, ok := shippedRing5Retired()[hash]; ok {
		return true
	}
	retiredRing5TestMu.RLock()
	_, ok := retiredRing5TestHashes[hash]
	retiredRing5TestMu.RUnlock()
	return ok
}
