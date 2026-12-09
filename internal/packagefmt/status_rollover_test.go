package packagefmt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/rootlist"
)

func signTestPlatformStatus(t *testing.T, role *roleKeys, epoch int64, revoked []RevokedEntry) []byte {
	t.Helper()
	if revoked == nil {
		revoked = []RevokedEntry{}
	}
	raw, err := signEnvelope(role, ArtifactKindRevocationStatus, map[string]any{
		"schema_version": 1,
		"trust_epoch":    epoch,
		"revoked":        revoked,
	})
	if err != nil {
		t.Fatalf("signTestPlatformStatus: %v", err)
	}
	return raw
}

func makePrepublishedPlatformList(t *testing.T, tStart, tAct, tEnd time.Time) (*roleKeys, *roleKeys, *rootlist.List) {
	t.Helper()
	prev, err := genRole("aiii_platform_release_rollover_prev_k1", keyTypePlatformRelease, tStart, tEnd)
	if err != nil {
		t.Fatalf("genRole prev: %v", err)
	}
	next, err := genRole("aiii_platform_release_rollover_next_k2", keyTypePlatformRelease, tAct, tEnd.Add(365*24*time.Hour))
	if err != nil {
		t.Fatalf("genRole next: %v", err)
	}
	prevBytes, err := json.Marshal(prev.env)
	if err != nil {
		t.Fatal(err)
	}
	nextBytes, err := json.Marshal(next.env)
	if err != nil {
		t.Fatal(err)
	}
	endorsement, err := signEnvelope(prev, rootlist.ArtifactKindEndorsement, next.env)
	if err != nil {
		t.Fatalf("endorse next: %v", err)
	}
	list, err := rootlist.Parse(keyTypePlatformRelease, []rootlist.Entry{
		{Envelope: prevBytes},
		{Envelope: nextBytes, Endorsement: endorsement},
	})
	if err != nil {
		t.Fatalf("rootlist.Parse: %v", err)
	}
	return prev, next, list
}

func TestH61ShippedPrepublishedSuccessorGuardedBootReloadAndPlaceStatus(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	tStart := now.Add(-2 * time.Hour)
	tAct := now.Add(2 * time.Hour)
	tEnd := now.Add(24 * time.Hour)
	prev, next, list := makePrepublishedPlatformList(t, tStart, tAct, tEnd)

	origShipped := shippedPlatformReleaseRoots
	shippedPlatformReleaseRoots = func() *rootlist.List { return list }
	t.Cleanup(func() { shippedPlatformReleaseRoots = origShipped })

	listSel, pinnedSel, err := LoadPlatformReleaseTrust("")
	if err != nil {
		t.Fatalf("LoadPlatformReleaseTrust(\"\"): %v", err)
	}
	if listSel != list || pinnedSel != nil {
		t.Fatalf("expected default list mode (list, nil), got list=%v pinned=%v", listSel != nil, pinnedSel)
	}
	if listSel.Current().KeyID != next.env.KeyID {
		t.Fatalf("expected prepublished successor %s as Current(), got %s", next.env.KeyID, listSel.Current().KeyID)
	}
	roots := TrustRoots{PlatformRelease: listSel.Current(), PlatformReleaseList: listSel}
	if sr := ShippedRoots(); sr.PlatformReleaseList != list || sr.PlatformRelease.KeyID != next.env.KeyID {
		t.Fatalf("ShippedRoots did not carry PlatformReleaseList dynamically: list=%v key=%v", sr.PlatformReleaseList != nil, sr.PlatformRelease)
	}

	prevEp1 := signTestPlatformStatus(t, prev, 1, nil)
	prevEp2 := signTestPlatformStatus(t, prev, 2, nil)
	nextEp1 := signTestPlatformStatus(t, next, 1, nil)

	dir := t.TempDir()
	guard := newFakeGuard()

	if _, placed, err := PlaceStatus(dir, roots, "aiii_platform_release_status.json", nextEp1); err == nil || placed {
		t.Fatalf("premature successor status before activation was accepted by PlaceStatus: placed=%v err=%v", placed, err)
	}

	if ep, placed, err := PlaceStatus(dir, roots, "aiii_platform_release_status.json", prevEp1); err != nil || !placed || ep != 1 {
		t.Fatalf("PlaceStatus(prev ep1) before activation failed: ep=%d placed=%v err=%v", ep, placed, err)
	}
	set1 := LoadRevocationStatus(dir, roots, guard)
	if ep, ok := set1.Epoch(KeyTypePlatformRelease); !ok || ep != 1 {
		t.Fatalf("guarded LoadRevocationStatus(prev ep1) before activation failed: ok=%v ep=%d desc=%v", ok, ep, set1.Describe())
	}
	if ep, placed, err := PlaceStatus(dir, roots, "aiii_platform_release_status.json", prevEp2); err != nil || !placed || ep != 2 {
		t.Fatalf("PlaceStatus(prev ep2) before activation failed: ep=%d placed=%v err=%v", ep, placed, err)
	}
	set2 := LoadRevocationStatus(dir, roots, guard)
	if ep, ok := set2.Epoch(KeyTypePlatformRelease); !ok || ep != 2 {
		t.Fatalf("guarded LoadRevocationStatus(prev ep2) before activation failed: ok=%v ep=%d desc=%v", ok, ep, set2.Describe())
	}

	if err := os.WriteFile(filepath.Join(dir, "aiii_platform_release_status.json"), prevEp1, 0o600); err != nil {
		t.Fatal(err)
	}
	setRollback := LoadRevocationStatus(dir, roots, guard)
	if _, ok := setRollback.Epoch(KeyTypePlatformRelease); ok {
		t.Fatalf("guarded LoadRevocationStatus accepted predecessor rollback from epoch 2 to 1: %v", setRollback.Describe())
	}
}

func TestH61GuardedRolloverTransitionAtActivationInstant(t *testing.T) {
	tStart := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	tAct := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	tEnd := time.Date(2028, 1, 1, 0, 0, 0, 0, time.UTC)
	tBefore := tAct.Add(-time.Second)

	prev, next, list := makePrepublishedPlatformList(t, tStart, tAct, tEnd)
	roots := TrustRoots{
		PlatformRelease:     list.Current(),
		PlatformReleaseList: list,
	}

	prevEp1 := signTestPlatformStatus(t, prev, 1, nil)
	prevEp2 := signTestPlatformStatus(t, prev, 2, nil)
	nextEp1 := signTestPlatformStatus(t, next, 1, nil)
	nextEp2 := signTestPlatformStatus(t, next, 2, nil)

	dir := t.TempDir()
	guard := newFakeGuard()

	if _, placed, err := PlaceStatusAt(dir, roots, "aiii_platform_release_status.json", nextEp1, tBefore); err == nil || placed {
		t.Fatalf("PlaceStatusAt(next ep1) at tAct-1s must fail, got placed=%v err=%v", placed, err)
	}
	if ep, placed, err := PlaceStatusAt(dir, roots, "aiii_platform_release_status.json", prevEp2, tBefore); err != nil || !placed || ep != 2 {
		t.Fatalf("PlaceStatusAt(prev ep2) at tAct-1s failed: ep=%d placed=%v err=%v", ep, placed, err)
	}
	setBefore := LoadRevocationStatusAt(dir, roots, guard, tBefore)
	if ep, ok := setBefore.Epoch(KeyTypePlatformRelease); !ok || ep != 2 {
		t.Fatalf("LoadRevocationStatusAt(prev ep2) at tAct-1s failed: ok=%v ep=%d desc=%v", ok, ep, setBefore.Describe())
	}
	if ep, ok := setBefore.BindPlatformReleaseAt(list, nil, tBefore).Epoch(KeyTypePlatformRelease); !ok || ep != 2 {
		t.Fatalf("BindPlatformReleaseAt at tAct-1s rejected valid predecessor set: ok=%v ep=%d", ok, ep)
	}
	if _, ok := setBefore.BindPlatformReleaseAt(list, nil, tAct).Epoch(KeyTypePlatformRelease); ok {
		t.Fatal("BindPlatformReleaseAt at tAct accepted retired predecessor set")
	}

	if err := os.WriteFile(filepath.Join(dir, "aiii_platform_release_status.json"), prevEp1, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadRevocationStatusAt(dir, roots, guard, tBefore).Epoch(KeyTypePlatformRelease); ok {
		t.Fatal("LoadRevocationStatusAt accepted predecessor rollback 2 -> 1 at tAct-1s")
	}
	if err := os.WriteFile(filepath.Join(dir, "aiii_platform_release_status.json"), prevEp2, 0o600); err != nil {
		t.Fatal(err)
	}

	if _, ok := LoadRevocationStatusAt(dir, roots, guard, tAct).Epoch(KeyTypePlatformRelease); ok {
		t.Fatal("LoadRevocationStatusAt accepted retired predecessor at tAct")
	}
	if ep, placed, err := PlaceStatusAt(dir, roots, "aiii_platform_release_status.json", nextEp1, tAct); err != nil || !placed || ep != 1 {
		t.Fatalf("PlaceStatusAt(next ep1) over retired prev ep2 at tAct failed: ep=%d placed=%v err=%v", ep, placed, err)
	}
	setAtAct := LoadRevocationStatusAt(dir, roots, guard, tAct)
	if ep, ok := setAtAct.Epoch(KeyTypePlatformRelease); !ok || ep != 1 {
		t.Fatalf("LoadRevocationStatusAt(next ep1) at tAct failed: ok=%v ep=%d desc=%v", ok, ep, setAtAct.Describe())
	}
	if ep, ok := setAtAct.BindPlatformReleaseAt(list, nil, tAct).Epoch(KeyTypePlatformRelease); !ok || ep != 1 {
		t.Fatalf("BindPlatformReleaseAt(next ep1) at tAct rejected active successor: ok=%v ep=%d", ok, ep)
	}

	if ep, placed, err := PlaceStatusAt(dir, roots, "aiii_platform_release_status.json", nextEp2, tAct); err != nil || !placed || ep != 2 {
		t.Fatalf("PlaceStatusAt(next ep2) at tAct failed: ep=%d placed=%v err=%v", ep, placed, err)
	}
	setNext2 := LoadRevocationStatusAt(dir, roots, guard, tAct)
	if ep, ok := setNext2.Epoch(KeyTypePlatformRelease); !ok || ep != 2 {
		t.Fatalf("LoadRevocationStatusAt(next ep2) at tAct failed: ok=%v ep=%d desc=%v", ok, ep, setNext2.Describe())
	}
	if err := os.WriteFile(filepath.Join(dir, "aiii_platform_release_status.json"), nextEp1, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadRevocationStatusAt(dir, roots, guard, tAct).Epoch(KeyTypePlatformRelease); ok {
		t.Fatal("LoadRevocationStatusAt accepted successor rollback 2 -> 1 at tAct")
	}

	corruptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(corruptDir, "aiii_platform_release_status.json"), []byte("{not a signed envelope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, placed, err := PlaceStatusAt(corruptDir, roots, "aiii_platform_release_status.json", nextEp1, tAct); err == nil || placed {
		t.Fatalf("PlaceStatusAt overwrote a corrupted status file on disk: placed=%v err=%v", placed, err)
	}
}

func TestH61ExplicitSameEnvelopePinToShippedPredecessorStaysSingleKey(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	tStart := now.Add(-4 * time.Hour)
	tAct := now.Add(-1 * time.Hour)
	tEnd := now.Add(24 * time.Hour)
	prev, next, list := makePrepublishedPlatformList(t, tStart, tAct, tEnd)

	origShipped := shippedPlatformReleaseRoots
	shippedPlatformReleaseRoots = func() *rootlist.List { return list }
	t.Cleanup(func() { shippedPlatformReleaseRoots = origShipped })

	prevBytes, err := json.Marshal(prev.env)
	if err != nil {
		t.Fatal(err)
	}
	prevPath := filepath.Join(t.TempDir(), "explicit-prev-root.json")
	if err := os.WriteFile(prevPath, prevBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	pinnedEnv, err := LoadPinnedRoot(prevPath)
	if err != nil {
		t.Fatalf("LoadPinnedRoot: %v", err)
	}
	if !IsShippedRoot(pinnedEnv) {
		t.Fatal("test precondition: explicit pin envelope must match shipped predecessor")
	}

	prevEp1 := signTestPlatformStatus(t, prev, 1, nil)
	nextEp1 := signTestPlatformStatus(t, next, 1, nil)

	pinnedRoots := TrustRoots{PlatformRelease: pinnedEnv}
	pinDir := t.TempDir()
	pinGuard := newFakeGuard()
	if _, placed, err := PlaceStatusAt(pinDir, pinnedRoots, "aiii_platform_release_status.json", nextEp1, now); err == nil || placed {
		t.Fatalf("explicit predecessor pin accepted successor status at activation: placed=%v err=%v", placed, err)
	}
	if ep, placed, err := PlaceStatusAt(pinDir, pinnedRoots, "aiii_platform_release_status.json", prevEp1, now); err != nil || !placed || ep != 1 {
		t.Fatalf("explicit predecessor pin refused its own valid status after successor activation: ep=%d placed=%v err=%v", ep, placed, err)
	}
	pinSet := LoadRevocationStatusAt(pinDir, pinnedRoots, pinGuard, now)
	if ep, ok := pinSet.Epoch(KeyTypePlatformRelease); !ok || ep != 1 {
		t.Fatalf("explicit predecessor pin failed guarded load of its own status: ok=%v ep=%d desc=%v", ok, ep, pinSet.Describe())
	}
	if err := os.WriteFile(filepath.Join(pinDir, "aiii_platform_release_status.json"), nextEp1, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadRevocationStatusAt(pinDir, pinnedRoots, pinGuard, now).Epoch(KeyTypePlatformRelease); ok {
		t.Fatal("explicit predecessor pin loaded successor-signed status from disk")
	}

	listRoots := TrustRoots{PlatformRelease: list.Current(), PlatformReleaseList: list}
	listDir := t.TempDir()
	if _, placed, err := PlaceStatusAt(listDir, listRoots, "aiii_platform_release_status.json", prevEp1, now); err == nil || placed {
		t.Fatalf("default root list accepted retired predecessor status after activation: placed=%v err=%v", placed, err)
	}
	if ep, placed, err := PlaceStatusAt(listDir, listRoots, "aiii_platform_release_status.json", nextEp1, now); err != nil || !placed || ep != 1 {
		t.Fatalf("default root list refused active successor status after activation: ep=%d placed=%v err=%v", ep, placed, err)
	}
}

func TestH61DefaultStatusEpochAndNextStatusPayloadWithPrepublishedSuccessor(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	tStart := now.Add(-2 * time.Hour)
	tAct := now.Add(2 * time.Hour)
	tEnd := now.Add(24 * time.Hour)
	prev, next, list := makePrepublishedPlatformList(t, tStart, tAct, tEnd)

	roots := TrustRoots{
		PlatformRelease:     list.Current(),
		PlatformReleaseList: list,
	}
	prevEp1 := signTestPlatformStatus(t, prev, 1, nil)
	nextEp1 := signTestPlatformStatus(t, next, 1, nil)
	prevAsset, err := signEnvelope(prev, ArtifactKindHostRelease, map[string]any{
		"archive_hash": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"version":      "0.2.3",
		"platform":     "linux",
		"arch":         "amd64",
		"source_rev":   "abc123",
	})
	if err != nil {
		t.Fatalf("sign prevAsset: %v", err)
	}

	gotEpoch, err := StatusEpoch(roots, "aiii_platform_release_status.json", prevEp1)
	if err != nil || gotEpoch != 1 {
		t.Fatalf("StatusEpoch(prev ep1) before activation failed: epoch=%d err=%v", gotEpoch, err)
	}
	if _, err := StatusEpoch(roots, "aiii_platform_release_status.json", nextEp1); err == nil {
		t.Fatal("StatusEpoch accepted premature successor status before activation")
	}

	nextPayload, err := NextStatusPayload(roots, "aiii_platform_release_status.json", prevEp1, [][]byte{prevAsset})
	if err != nil {
		t.Fatalf("NextStatusPayload(prev ep1 + prevAsset) before activation failed: %v", err)
	}
	var parsed struct {
		TrustEpoch int64          `json:"trust_epoch"`
		Revoked    []RevokedEntry `json:"revoked"`
	}
	if err := json.Unmarshal(nextPayload, &parsed); err != nil {
		t.Fatalf("unmarshal NextStatusPayload: %v", err)
	}
	if parsed.TrustEpoch != 2 || len(parsed.Revoked) != 1 || parsed.Revoked[0].ArtifactKind != ArtifactKindHostRelease {
		t.Fatalf("unexpected NextStatusPayload result: %+v", parsed)
	}
	if _, err := NextStatusPayload(roots, "aiii_platform_release_status.json", nextEp1, nil); err == nil {
		t.Fatal("NextStatusPayload accepted premature successor current status before activation")
	}
}

func TestH61NextStatusPayloadAcceptsFirstRootWithoutNotBefore(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	tStart := now.Add(-2 * time.Hour)
	tAct := now.Add(2 * time.Hour)
	tEnd := now.Add(24 * time.Hour)

	first, err := genRole("aiii_platform_release_no_nb_first_k1", keyTypePlatformRelease, tStart, tEnd)
	if err != nil {
		t.Fatalf("genRole first: %v", err)
	}
	first.env.NotBefore = ""

	next, err := genRole("aiii_platform_release_no_nb_next_k2", keyTypePlatformRelease, tAct, tEnd.Add(365*24*time.Hour))
	if err != nil {
		t.Fatalf("genRole next: %v", err)
	}
	firstBytes, err := json.Marshal(first.env)
	if err != nil {
		t.Fatal(err)
	}
	nextBytes, err := json.Marshal(next.env)
	if err != nil {
		t.Fatal(err)
	}
	endorsement, err := signEnvelope(first, rootlist.ArtifactKindEndorsement, next.env)
	if err != nil {
		t.Fatalf("endorse next: %v", err)
	}
	list, err := rootlist.Parse(keyTypePlatformRelease, []rootlist.Entry{
		{Envelope: firstBytes},
		{Envelope: nextBytes, Endorsement: endorsement},
	})
	if err != nil {
		t.Fatalf("rootlist.Parse(first without not_before): %v", err)
	}

	roots := TrustRoots{PlatformRelease: list.Current(), PlatformReleaseList: list}
	firstEp1 := signTestPlatformStatus(t, first, 1, nil)
	firstAsset, err := signEnvelope(first, ArtifactKindHostRelease, map[string]any{
		"archive_hash": "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		"version":      "0.2.3",
		"platform":     "linux",
		"arch":         "amd64",
		"source_rev":   "no-nb",
	})
	if err != nil {
		t.Fatalf("sign firstAsset: %v", err)
	}
	nextAsset, err := signEnvelope(next, ArtifactKindHostRelease, map[string]any{
		"archive_hash": "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd",
		"version":      "0.2.3",
		"platform":     "linux",
		"arch":         "amd64",
		"source_rev":   "future-next",
	})
	if err != nil {
		t.Fatalf("sign nextAsset: %v", err)
	}

	out, err := NextStatusPayload(roots, "aiii_platform_release_status.json", firstEp1, [][]byte{firstAsset})
	if err != nil {
		t.Fatalf("NextStatusPayload(first root with empty not_before) failed: %v", err)
	}
	var parsed struct {
		TrustEpoch int64          `json:"trust_epoch"`
		Revoked    []RevokedEntry `json:"revoked"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("unmarshal NextStatusPayload: %v", err)
	}
	if parsed.TrustEpoch != 2 || len(parsed.Revoked) != 1 || parsed.Revoked[0].ArtifactKind != ArtifactKindHostRelease {
		t.Fatalf("unexpected NextStatusPayload result: %+v", parsed)
	}

	if _, err := NextStatusPayload(roots, "aiii_platform_release_status.json", firstEp1, [][]byte{nextAsset}); err == nil {
		t.Fatal("NextStatusPayload accepted artifact signed by not-yet-active successor")
	}
}

func TestH61LoadPlatformReleaseTrustRefusesWrongDomainRoot(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	wrong, err := genRole("aiii_plugin_reviewer_not_platform_k1", keyTypeReviewer, now.Add(-time.Hour), now.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(wrong.env)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "reviewer-root.json")
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if list, env, err := LoadPlatformReleaseTrust(p); err == nil || list != nil || env != nil {
		t.Fatalf("LoadPlatformReleaseTrust accepted wrong-domain ROOT envelope: list=%v env=%v err=%v", list != nil, env != nil, err)
	}
}
