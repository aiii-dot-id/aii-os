//go:build !android && !ios

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/untrusted"
)

type planningReleaseFixture struct {
	version string
	digest  string
}

var planningCatalogRelease = planningReleaseFixture{
	version: "0.9.1",
	digest:  "a58e9d5604f5c67f8ff1efe95a01746d26cc57814ac8cf3a88d0c89657bf6a2f",
}

var planningCatalogPredecessor = planningReleaseFixture{
	version: "0.8.2",
	digest:  "cedcd74511361bc0b2ff14427d7398a3572b3cba6433a292c2362944d8cafa83",
}

func planningReleasedArchive(t *testing.T, dir string, fixture planningReleaseFixture) (string, *packagefmt.Manifest) {
	t.Helper()
	catalog := filepath.Join(dir, "planning-"+fixture.version+".aiiospkg")
	raw, err := os.ReadFile(catalog)
	if err != nil {
		t.Fatal(err)
	}
	return stagePlanningArchive(t, raw, fixture)
}

func stagePlanningArchive(t *testing.T, raw []byte, fixture planningReleaseFixture) (string, *packagefmt.Manifest) {
	t.Helper()
	hash := sha256.Sum256(raw)
	if hex.EncodeToString(hash[:]) != fixture.digest {
		t.Fatalf("catalog digest mismatch for Planning %s: %x", fixture.version, hash)
	}
	roots := packagefmt.ShippedRoots()
	roots.Revocation = packagefmt.ShippedRevocationStatus(roots)
	pkg, err := packagefmt.Verify(bytes.NewReader(raw), roots)
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Tier != packagefmt.TierT3 || pkg.Manifest == nil || pkg.Manifest.ID == "" || pkg.Manifest.Version != fixture.version {
		t.Fatalf("catalog fixture %s did not verify as the pinned signed release", fixture.version)
	}
	archive := filepath.Join(t.TempDir(), "planning-"+fixture.version+".aiiospkg")
	if err := os.WriteFile(archive, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return archive, pkg.Manifest
}

func checkPlanningArchiveCapture(t *testing.T, verifiedPath string, expected *packagefmt.Manifest) {
	t.Helper()
	dir := t.TempDir()
	catalog := filepath.Join(dir, "planning-"+planningCatalogRelease.version+".aiiospkg")
	raw, err := os.ReadFile(verifiedPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalog, raw, 0600); err != nil {
		t.Fatal(err)
	}
	path, manifest := planningReleasedArchive(t, dir, planningCatalogRelease)

	if err := os.WriteFile(catalog, []byte("catalog path changed after capture"), 0600); err != nil {
		t.Fatal(err)
	}
	staged, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if path == catalog || !bytes.Equal(staged, raw) || manifest.ID != expected.ID ||
		manifest.Version != expected.Version || !bytes.Equal(manifest.CapabilityEnvelope, expected.CapabilityEnvelope) {
		t.Fatal("captured bytes, verified identity and install bytes did not remain bound")
	}
}

func verifyPlanningReviewManifest(manifest *packagefmt.Manifest, version string) error {
	if manifest.Version != version {
		return fmt.Errorf("stale Planning version %q: expected %q", manifest.Version, version)
	}
	var capabilities []string
	if err := json.Unmarshal(manifest.CapabilityEnvelope, &capabilities); err != nil || !slices.Equal(capabilities, []string{"interaction.read"}) {
		return fmt.Errorf("Planning review fixture must declare only interaction.read")
	}
	return nil
}

func resolvePlanningReleaseWorker(worker string) (string, error) {
	if worker == "" {
		return "", nil
	}
	info, err := os.Stat(worker)
	if err != nil {
		return "", fmt.Errorf("AII_ACTUAL_PLUGIN_WORKER %q unreadable: %w", worker, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("AII_ACTUAL_PLUGIN_WORKER %q is not a regular file", worker)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("AII_ACTUAL_PLUGIN_WORKER %q is not executable", worker)
	}
	return worker, nil
}

func TestPlanningReleaseWorkerRequirement(t *testing.T) {
	if got, err := resolvePlanningReleaseWorker(""); err != nil || got != "" {
		t.Fatalf("empty worker must return unset skip signal, got (%q, %v)", got, err)
	}
	dir := t.TempDir()
	if _, err := resolvePlanningReleaseWorker(filepath.Join(dir, "missing-worker")); err == nil {
		t.Fatal("missing worker path must fail closed")
	}
	if _, err := resolvePlanningReleaseWorker(dir); err == nil {
		t.Fatal("directory worker path must fail closed")
	}
	nonExec := filepath.Join(dir, "worker-nonexec")
	if err := os.WriteFile(nonExec, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if _, err := resolvePlanningReleaseWorker(nonExec); err == nil {
			t.Fatal("non-executable worker file must fail closed on unix")
		}
	}
	execWorker := filepath.Join(dir, "aii-plugin-worker")
	if err := os.WriteFile(execWorker, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := resolvePlanningReleaseWorker(execWorker); err != nil || got != execWorker {
		t.Fatalf("valid executable worker failed: got (%q, %v), want %q", got, err, execWorker)
	}
}

func planningReleaseBuild(t *testing.T, worker, archive, pluginID string) compatBuild {
	t.Helper()
	trust, err := filepath.Abs("../packagefmt/shipped")
	if err != nil {
		t.Fatal(err)
	}
	return compatBuild{
		pluginID: pluginID,
		worker:   worker,
		v1:       archive,
		root:     filepath.Join(trust, "platform_release_root.json"),
		status:   filepath.Join(trust, "aiii_platform_release_status.json"),
	}
}

func TestReleasedPlanningReviewsOnlyWithItsInteractionGrant(t *testing.T) {
	dir := os.Getenv("AII_PLANNING_REVIEW_FIXTURES")
	if dir == "" {
		t.Skip("set AII_PLANNING_REVIEW_FIXTURES and AII_ACTUAL_PLUGIN_WORKER (provisioned by test/run_sdk_compat.sh)")
	}
	worker, err := resolvePlanningReleaseWorker(os.Getenv("AII_ACTUAL_PLUGIN_WORKER"))
	if err != nil {
		t.Fatal(err)
	}
	if worker == "" {
		t.Skip("set AII_ACTUAL_PLUGIN_WORKER to the built plugin worker (provisioned by test/run_sdk_compat.sh)")
	}
	archive, current := planningReleasedArchive(t, dir, planningCatalogRelease)
	older, predecessor := planningReleasedArchive(t, dir, planningCatalogPredecessor)

	if current.ID != predecessor.ID {
		t.Fatal("the signed catalog releases identify different packages")
	}
	released := planningReleaseBuild(t, worker, archive, current.ID)
	if err := verifyPlanningReviewManifest(current, planningCatalogRelease.version); err != nil {
		t.Fatal(err)
	}
	if err := verifyPlanningReviewManifest(predecessor, planningCatalogRelease.version); err == nil || !strings.Contains(err.Error(), "stale Planning version") {
		t.Fatalf("predecessor should fail the current-release manifest check: %v", err)
	}
	t.Run("catalog_path_replacement", func(t *testing.T) {
		checkPlanningArchiveCapture(t, archive, current)
	})
	t.Run("fresh_install", func(t *testing.T) {
		h := startCompatHost(t, released, "T3")
		awaitPluginVersion(t, h.app, h.pluginID(), planningCatalogRelease.version)
		checkPlanningReleaseReview(t, h)
	})
	t.Run("upgrade_with_retained_kv", func(t *testing.T) {
		old := released
		old.v1 = older
		h := startCompatHost(t, old, "T3")
		awaitPluginVersion(t, h.app, h.pluginID(), planningCatalogPredecessor.version)
		scope := store.PluginScope{PluginID: h.pluginID()}
		if err := h.app.store.PluginKVPut(scope, "t3/calibration", "{\"version\":2}", false, 10, 4096); err != nil {
			t.Fatal(err)
		}
		before := planningKVRows(t, h.app.store, h.pluginID())
		if len(before) != 1 {
			t.Fatalf("want the predecessor's retained row; got %d", len(before))
		}
		swapPackage(t, h.home, h.pluginID(), archive)
		h.app.rescanPlugins(t.Context())
		awaitPluginVersion(t, h.app, h.pluginID(), planningCatalogRelease.version)
		checkPlanningReleaseReview(t, h)
		if after := planningKVRows(t, h.app.store, h.pluginID()); !reflect.DeepEqual(before, after) {
			t.Fatalf("replacement rewrote predecessor KV: before=%+v after=%+v", before, after)
		}
	})
}

type planningKVRow struct {
	activation, key, value, updatedAt string
	hidden, temp                      int
}

func planningKVRows(t *testing.T, st *store.Store, pluginID string) []planningKVRow {
	t.Helper()
	rows, err := st.DB().QueryContext(t.Context(), "SELECT activation,key,value,updated_at,COALESCE(hidden,0),temp FROM plugin_kv WHERE plugin_id=? ORDER BY activation,key", pluginID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []planningKVRow
	for rows.Next() {
		var row planningKVRow
		if err := rows.Scan(&row.activation, &row.key, &row.value, &row.updatedAt, &row.hidden, &row.temp); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func checkPlanningReleaseReview(t *testing.T, h *compatHost) {
	t.Helper()
	if !h.callable("review") || h.callable("plan") || h.callable("observe") {
		t.Fatal("the released package did not register only the review route")
	}
	st := h.app.store
	before := planningKVRows(t, st, h.pluginID())
	history := seedPlanningReviewHistory(t, st)
	const arguments = `{"view":"full"}`

	denied := planningReviewCall(t, h, history.scope, "review-without-grant", arguments)
	if !denied.Failed || denied.Refused || denied.Cancelled || denied.ReasonCode != "POLICY_DENY" ||
		strings.Contains(denied.Text, "released fixture result") {
		t.Fatalf("withheld interaction grant did not fail with dispatched POLICY_DENY: %+v", denied)
	}
	if _, framed := unwrapPlanningReview(denied.Text, h.pluginID()); framed {
		t.Fatalf("withheld interaction grant returned a framed review payload: %+v", denied)
	}
	h.grant(t, "interactions")
	forged := planningReviewCall(t, h, history.scope, "review-forged-context", `{"_host_work_session":{"id":"other-work","call_id":"forged"}}`)
	if !forged.Refused || forged.ReasonCode != "OPERATION_ARGUMENT_INVALID" {
		t.Fatalf("review accepted caller-supplied host context: %+v", forged)
	}
	t.Run("complete_implicit_scope", func(t *testing.T) {
		checkPlanningCompleteScope(t, h, history, arguments)
	})
	addUnprovedPlanningChild(t, st)
	compact := planningReviewCall(t, h, history.scope, "review-compact", `{"view":"compact"}`)
	checkPlanningCompactReview(t, h, history, planningReviewBody(t, h, compact))
	t.Run("explicit_root_binding", func(t *testing.T) {
		checkPlanningExplicitRootReview(t, h, history)
	})
	review := planningReviewCall(t, h, history.scope, "review-with-interactions", arguments)
	if review.WorkSession != history.scope {
		t.Fatalf("host attached review to work session %q, want %q", review.WorkSession, history.scope)
	}
	body := planningReviewBody(t, h, review)
	if _, ok := unwrapPlanningReview(strings.TrimSuffix(review.Text, untrusted.Close), h.pluginID()); ok {
		t.Fatal("accepted a frame missing its closing marker")
	}
	var got planningReview
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	assertPlanningReviewScope(t, st, got, history)
	checkPlanningDeliveredReview(t, h)
	if after := planningKVRows(t, st, h.pluginID()); !reflect.DeepEqual(before, after) {
		t.Fatalf("review changed KV contents: before=%+v after=%+v", before, after)
	}
}

func checkPlanningCompleteScope(t *testing.T, h *compatHost, history planningReviewHistory, arguments string) {
	t.Helper()
	const turn = "review-proved-ancestry"
	observation := planningReviewCall(t, h, history.scope, turn, arguments)
	if observation.WorkSession != history.scope {
		t.Fatalf("active UI project replaced the retained work session: %q", observation.WorkSession)
	}
	var got planningReview
	if err := json.Unmarshal(planningReviewBody(t, h, observation), &got); err != nil {
		t.Fatal(err)
	}
	if got.WorkSession != history.scope || got.Scope != "retained_session_and_proven_descendants" ||
		got.CountBasis != "retained_recorded_requests" || !got.Coverage.Complete ||
		got.Counts == nil || got.Counts.RecordedRequests != 3 || got.Counts.Succeeded != 1 ||
		got.Counts.Failed != 1 || got.Counts.Refused != 1 || got.Counts.Unknown != 0 {
		t.Fatalf("clean implicit review lost complete ancestry, scope or outcome counts: %+v", got)
	}
	if !planningExcludesOwnCall(got, turn) {
		t.Fatalf("clean implicit review lost exact own-call exclusion: mode=%q id=%q", got.OwnCallExclusion, got.ExcludedCallID)
	}
	if err := checkPlanningReviewEvidence(got, history); err != nil {
		t.Fatal(err)
	}
	t.Run("wrong_own_call_id", func(t *testing.T) {
		plant := got
		plant.ExcludedCallID = store.ToolCallRecordID("different-review", 1)
		if planningExcludesOwnCall(plant, turn) {
			t.Fatal("changing only the excluded call id did not trip the clean-scope check")
		}
		if err := checkPlanningReviewEvidence(plant, history); err != nil {
			t.Fatalf("own-call id control also changed the expected attempt evidence: %v", err)
		}
	})
}

func planningExcludesOwnCall(got planningReview, turn string) bool {
	return got.OwnCallExclusion == "host_record_excluded" &&
		got.ExcludedCallID == store.ToolCallRecordID(turn, 1)
}

func checkPlanningExplicitRootReview(t *testing.T, h *compatHost, history planningReviewHistory) {
	t.Helper()
	args, err := json.Marshal(map[string]string{"work_session_id": history.scope, "view": "full"})
	if err != nil {
		t.Fatal(err)
	}
	body := planningReviewBody(t, h, planningReviewCall(t, h, "other-work", "review-explicit-root", string(args)))
	var got planningReview
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.WorkSession != history.scope || got.Scope != "retained_session_without_descendants" ||
		!got.Coverage.Complete {
		t.Fatalf("explicit root review did not hold single-session scope: %+v", got)
	}
	selected := history
	selected.attempts = map[string]expectedPlanningAttempt{history.call: history.attempts[history.call]}
	selected.allowed = history.rootEvidence
	if err := checkPlanningReviewEvidence(got, selected); err != nil {
		t.Fatal(err)
	}
	t.Run("wrong_attempt_session", func(t *testing.T) {
		plant := got
		plant.Attempts = slices.Clone(got.Attempts)
		plant.Attempts[0].WorkSession = "other-work"
		if err := checkPlanningReviewEvidence(plant, selected); err == nil || !strings.Contains(err.Error(), "attempt session does not match") {
			t.Fatalf("wrong attempt session did not fail the explicit-root check: %v", err)
		}
	})
	t.Run("child_evidence", func(t *testing.T) {
		child := history.allowed[store.ToolCallRecordID(planningProvedChildTurn, 1)]
		if status, err := h.app.store.PluginMemoryEvidenceStatus(t.Context(), child); err != nil || status != "available" {
			t.Fatalf("child control was not a host-verifiable reference: %s %v", status, err)
		}
		plant := got
		plant.Evidence = append(slices.Clone(got.Evidence), child)
		if err := checkPlanningReviewEvidence(plant, selected); err == nil || !strings.Contains(err.Error(), "outside the scoped records") {
			t.Fatalf("valid child evidence escaped explicit-root scope: %v", err)
		}
	})
}

func checkPlanningDeliveredReview(t *testing.T, h *compatHost) {
	t.Helper()
	const session, turn = "delivered-planning-work", "delivered-fixture-fact"
	st := h.app.store
	if err := st.StartWorkSession(t.Context(), session, "separate delivered work"); err != nil {
		t.Fatal(err)
	}
	seedPlanningToolRecord(t, st, session, turn, "delivered fixture result", interaction.Succeeded)
	if err := st.DeliverWorkSession(t.Context(), session, "served: fixture completed", "", ""); err != nil {
		t.Fatal(err)
	}
	args, err := json.Marshal(map[string]string{"work_session_id": session, "view": "full"})
	if err != nil {
		t.Fatal(err)
	}
	body := planningReviewBody(t, h, planningReviewCall(t, h, "other-work", "review-delivered", string(args)))
	var completed planningReview
	if err := json.Unmarshal(body, &completed); err != nil {
		t.Fatal(err)
	}
	if completed.WorkSession != session || !completed.Coverage.Complete || completed.Counts == nil ||
		completed.Counts.Succeeded != 1 || completed.Counts.Unknown != 0 ||
		len(completed.Attempts) != 1 || completed.Attempts[0].ID != store.ToolCallRecordID(turn, 1) {
		t.Fatalf("explicit review of delivered work lost scope or borrowed the acting work: %+v", completed)
	}
}

func planningReviewBody(t *testing.T, h *compatHost, obs conversation.Observation) []byte {
	t.Helper()
	if obs.Failed || obs.Refused || obs.ReasonCode != "" {
		t.Fatalf("review refused with only interactions granted: %+v", obs)
	}
	body, ok := unwrapPlanningReview(obs.Text, h.pluginID())
	if !ok {
		t.Fatalf("review did not preserve the plugin output boundary: %s", obs.Text)
	}
	return []byte(body)
}

func unwrapPlanningReview(text, pluginID string) (string, bool) {
	body, opened := strings.CutPrefix(text, untrusted.Open+" source: plugin "+pluginID+"\n")
	body, closed := strings.CutSuffix(body, "\n"+untrusted.Close)
	return body, opened && closed
}

func checkPlanningCompactReview(t *testing.T, h *compatHost, history planningReviewHistory, body []byte) {
	t.Helper()
	var envelope struct {
		Current  planningWorkProjection `json:"current_work"`
		Attempts []struct {
			ID        string          `json:"id"`
			Selection json.RawMessage `json:"result_detail_request"`
		} `json:"attempts"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	checkPlanningCurrentWork(t, envelope.Current, history)
	var selection json.RawMessage
	for _, attempt := range envelope.Attempts {
		if attempt.ID == history.call {
			selection = attempt.Selection
		}
	}
	if len(selection) == 0 {
		t.Fatal("compact review returned no exact-result follow-up for the root request")
	}
	reply := planningReviewBody(t, h, planningReviewCall(t, h, history.scope, "review-result-detail", string(selection)))
	var detail struct {
		Result planningResultDetail `json:"result_detail"`
	}
	if err := json.Unmarshal(reply, &detail); err != nil {
		t.Fatal(err)
	}
	want := history.allowed[history.result]
	if !detail.Result.matches(want, history.scope, history.retainedResult) {
		t.Fatalf("detail did not return the complete retained record and reference: %+v", detail.Result)
	}

	detail.Result.Content = "released fixture result"
	if detail.Result.matches(want, history.scope, history.retainedResult) {
		t.Fatal("an exact reference accepted an incomplete transcript")
	}
}

type planningWorkProjection struct {
	Session      string                 `json:"work_session_id"`
	Availability string                 `json:"availability"`
	Fields       interaction.WorkChange `json:"fields"`
	FieldRefs    map[string]planningRef `json:"field_refs"`
}

func checkPlanningCurrentWork(t *testing.T, got planningWorkProjection, history planningReviewHistory) {
	t.Helper()
	matchesPlan := func(projection planningWorkProjection) bool {
		return projection.Fields.Plan != nil && *projection.Fields.Plan == history.plan
	}
	matchesReference := func(projection planningWorkProjection) bool {
		ref := projection.FieldRefs["plan"]
		return matchesPlanningRef(&ref, history.planRef)
	}
	if got.Session != history.scope || got.Fields.Session != history.scope || got.Availability != "retained" ||
		!matchesPlan(got) || !matchesReference(got) {
		t.Fatalf("compact current work does not bind the independently retained plan and its reference: %+v", got)
	}
	t.Run("compact_current_work_controls", func(t *testing.T) {
		plant := got
		wrongText := history.plan + " altered"
		plant.Fields.Plan = &wrongText
		if matchesPlan(plant) || !matchesReference(plant) {
			t.Fatal("changing only compact plan text did not trip the text check")
		}
		plant = got
		plant.FieldRefs = maps.Clone(got.FieldRefs)
		ref := plant.FieldRefs["plan"]
		ref.Incarnation += "-different"
		plant.FieldRefs["plan"] = ref
		if !matchesPlan(plant) || matchesReference(plant) {
			t.Fatal("changing only the plan reference did not trip its reference check")
		}
	})
}

type planningResultDetail struct {
	Ref     store.MemoryEvidenceRef `json:"ref"`
	Session string                  `json:"work_session_id"`
	Content string                  `json:"content"`
}

func (d planningResultDetail) matches(ref store.MemoryEvidenceRef, session, content string) bool {
	return d.Ref.ID == ref.ID && d.Ref.Sequence == ref.Sequence &&
		d.Ref.SHA256 == ref.SHA256 && d.Ref.Incarnation == ref.Incarnation &&
		d.Session == session && d.Content == content
}

type expectedPlanningAttempt struct {
	session, result, excerpt, resultRecord string
	outcome                                interaction.Outcome
}

type planningReviewHistory struct {
	scope, call, result string
	retainedResult      string
	plan                string
	planRef             store.MemoryEvidenceRef
	attempts            map[string]expectedPlanningAttempt
	allowed             map[string]store.MemoryEvidenceRef
	rootEvidence        map[string]store.MemoryEvidenceRef
	foreign             store.MemoryEvidenceRef
}

const (
	planningFixtureProject   = "planning-fixture"
	planningUIProject        = "unrelated-ui-project"
	planningProvedChild      = "proved-planning-child"
	planningProvedChildTurn  = "proved-planning-fact"
	planningProvedGrandchild = "proved-planning-grandchild"
)

func seedPlanningReviewHistory(t *testing.T, st *store.Store) planningReviewHistory {
	t.Helper()
	const scope = "released-planning-work"
	if err := st.SetActiveProject(planningFixtureProject); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{scope, "other-work"} {
		if err := st.StartWorkSession(t.Context(), id, "fixture work"); err != nil {
			t.Fatal(err)
		}
	}
	plan := "Read the retained fixture and preserve its authorised scope."
	if err := st.UpdateWorkPlan(t.Context(), scope, nil, nil, &plan, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	addPlanningChildFixture(t, st, planningProvedChild, scope, 1)
	addPlanningChildFixture(t, st, planningProvedGrandchild, planningProvedChild, 2)
	for _, visit := range []struct {
		session, turn, text string
		outcome             interaction.Outcome
	}{
		{scope, "released-planning-fact", "released fixture result", interaction.Succeeded},
		{planningProvedChild, planningProvedChildTurn, "child fixture failure", interaction.Failed},
		{planningProvedGrandchild, "nested-planning-fact", "grandchild fixture refusal", interaction.Refused},
		{"other-work", "outside-review", "foreign fixture result", interaction.Succeeded},
	} {
		seedPlanningToolRecord(t, st, visit.session, visit.turn, visit.text, visit.outcome)
	}
	history := planningReviewReferences(t, st, scope)
	if err := st.SetActiveProject(planningUIProject); err != nil {
		t.Fatal(err)
	}
	return history
}

func addUnprovedPlanningChild(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.SetActiveProject(planningFixtureProject); err != nil {
		t.Fatal(err)
	}
	const session = "unproved-work"
	addPlanningChildFixture(t, st, session, "", 1)
	seedPlanningToolRecord(t, st, session, "unproved-review", "unproved fixture result", interaction.Succeeded)
	if err := st.SetActiveProject(planningUIProject); err != nil {
		t.Fatal(err)
	}
}

func addPlanningChildFixture(t *testing.T, st *store.Store, child, parent string, depth int) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"ws_id": child, "parent_work_session_id": parent, "depth": depth})
	if err != nil {
		t.Fatal(err)
	}
	item := &store.WorkItem{Kind: store.SubagentWorkKind, State: "DONE", DedupKey: child, Source: "identity", Payload: string(payload)}
	if _, ok, err := st.EnqueueWorkWithSessionBelowLimit(item, 50, child, store.SubagentDescription(child)); err != nil || !ok {
		t.Fatalf("retained child-work fixture %s: %v %v", child, ok, err)
	}
}

func seedPlanningToolRecord(t *testing.T, st *store.Store, session, turn, text string, outcome interaction.Outcome) {
	t.Helper()
	const tool = "fixture.read"
	if err := st.RecordToolStart(turn, 1, session, "synthetic", turn, tool, "{}"); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordToolDoneMeasured(turn, 1, tool, "{}", text, outcome, false, store.ToolMeasurement{}); err != nil {
		t.Fatal(err)
	}
}

func planningReviewReferences(t *testing.T, st *store.Store, scope string) planningReviewHistory {
	t.Helper()
	history := planningReviewHistory{
		scope: scope, allowed: map[string]store.MemoryEvidenceRef{},
		attempts:     map[string]expectedPlanningAttempt{},
		rootEvidence: map[string]store.MemoryEvidenceRef{},
	}
	for _, fixture := range []struct{ session, turn string }{
		{scope, "released-planning-fact"},
		{planningProvedChild, planningProvedChildTurn},
		{planningProvedGrandchild, "nested-planning-fact"},
	} {
		call, result := readPlanningExpectedAttempt(t, st, &history, fixture.session, fixture.turn)
		if fixture.session == scope {
			history.call, history.result, history.retainedResult = call, result.ID, result.Content
		}
	}
	foreign, err := st.QueryInteractions(t.Context(), interaction.Query{
		Version: 1, Filter: interaction.Filter{TurnID: "outside-review", Kinds: []interaction.Kind{interaction.ToolResult}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(foreign.Rows) != 1 || history.call == "" || history.result == "" || history.retainedResult == "" || history.plan == "" || history.planRef.ID == "" {
		t.Fatalf("fixture did not bind exact scoped and foreign records: call=%s result=%s plan=%s foreign=%d",
			history.call, history.result, history.planRef.ID, len(foreign.Rows))
	}
	history.foreign = planningEvidenceReference(t, foreign.Rows[0], foreign.Incarnation)
	return history
}

func readPlanningExpectedAttempt(t *testing.T, st *store.Store, history *planningReviewHistory, session, turn string) (string, interaction.Record) {
	t.Helper()
	page, err := st.QueryInteractions(t.Context(), interaction.Query{
		Version: 1, Filter: interaction.Filter{WorkSession: session},
	})
	if err != nil {
		t.Fatal(err)
	}
	call := store.ToolCallRecordID(turn, 1)
	var result interaction.Record
	for _, record := range page.Rows {
		ref := planningEvidenceReference(t, record, page.Incarnation)
		history.allowed[record.ID] = ref
		if session == history.scope {
			history.rootEvidence[record.ID] = ref
			if record.Details.Work != nil && record.Details.Work.Plan != nil {
				history.plan, history.planRef = *record.Details.Work.Plan, ref
			}
		}
		if record.Kind == interaction.ToolResult {
			if result.ID != "" {
				t.Fatalf("fixture %s has multiple retained results", session)
			}
			result = record
		}
	}
	if history.allowed[call].ID != call || result.ID == "" {
		t.Fatalf("fixture %s has no exact request and result", session)
	}
	if result.Details.ResultRecord == "" || result.Content == "" || len([]rune(result.Content)) > 256 {
		t.Fatalf("fixture %s lacks its independent result record or bounded excerpt", session)
	}
	history.attempts[call] = expectedPlanningAttempt{
		session: session, result: result.ID, outcome: result.Outcome,
		excerpt: result.Content, resultRecord: result.Details.ResultRecord,
	}
	return call, result
}

func planningEvidenceReference(t *testing.T, record interaction.Record, incarnation string) store.MemoryEvidenceRef {
	t.Helper()
	record = interaction.Served(record)
	record.Annotations, record.Deliveries, record.ContentRef = nil, nil, nil
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return store.MemoryEvidenceRef{
		ID: record.ID, Sequence: strconv.FormatUint(record.Sequence, 10),
		SHA256: interaction.Hash(encoded), Incarnation: incarnation,
	}
}

func planningReviewCall(t *testing.T, h *compatHost, scope, turn, arguments string) conversation.Observation {
	t.Helper()
	call := llm.ToolCall{ID: turn, Type: "function", EmissionOrdinal: 1}
	call.Function.Name, call.Function.Arguments = h.tool("review"), arguments
	if turn == "review-with-interactions" {
		if err := h.app.store.RecordToolStart(turn, 1, scope, "synthetic", turn, call.Function.Name, arguments); err != nil {
			t.Fatal(err)
		}
	}
	ctx := interaction.WithTurn(context.WithValue(t.Context(), identity.SubagentWorkSession{}, scope), turn)
	return h.app.executeToolCall(ctx, call)
}

func assertPlanningReviewScope(t *testing.T, st *store.Store, got planningReview, history planningReviewHistory) {
	t.Helper()
	if got.WorkSession != history.scope || got.Scope != "retained_session_and_proven_descendants" ||
		got.CountBasis != "retained_recorded_requests" || !planningExcludesOwnCall(got, "review-with-interactions") ||
		got.SourceIncarnation != history.allowed[history.call].Incarnation {
		t.Fatalf("review lost origin or own-call exclusion: %+v", got)
	}
	if got.Coverage.Complete || !slices.Contains(got.Coverage.Reasons, "ancestry_incomplete") {
		t.Fatalf("unproved descendant was reported as complete: %+v", got.Coverage)
	}
	if got.Counts == nil || got.Counts.RecordedRequests != 3 ||
		got.Counts.Succeeded != 1 || got.Counts.Failed != 1 || got.Counts.Refused != 1 || got.Counts.Unknown != 0 {
		t.Fatalf("review omitted a proven descendant or misclassified fixture outcomes: %+v", got.Counts)
	}
	if err := checkPlanningReviewEvidence(got, history); err != nil {
		t.Fatal(err)
	}
	for _, ref := range append(slices.Clone(got.Evidence), history.foreign) {
		if availability, err := st.PluginMemoryEvidenceStatus(t.Context(), ref); err != nil || availability != "available" {
			t.Fatalf("unverifiable fixture reference %+v: %s %v", ref, availability, err)
		}
	}
	plant := got
	plant.Evidence = slices.Clone(got.Evidence)
	plant.Evidence[0] = history.foreign
	if err := checkPlanningReviewEvidence(plant, history); err == nil || !strings.Contains(err.Error(), "outside the scoped records") {
		t.Fatalf("valid foreign reference did not trigger the scope check: %v", err)
	}
	t.Run("full_attempt_projection_controls", func(t *testing.T) {
		plant := got
		plant.Attempts = slices.Clone(got.Attempts)
		plant.Attempts[0].ResultExcerpt += " altered"
		if err := checkPlanningReviewEvidence(plant, history); err == nil || !strings.Contains(err.Error(), "attempt excerpt does not match") {
			t.Fatalf("changing only an excerpt did not trip the excerpt check: %v", err)
		}
		plant.Attempts[0] = got.Attempts[0]
		plant.Attempts[0].ResultRecord += " altered"
		if err := checkPlanningReviewEvidence(plant, history); err == nil || !strings.Contains(err.Error(), "attempt result record does not match") {
			t.Fatalf("changing only a result record did not trip its check: %v", err)
		}
	})
	t.Run("swapped_attempt_outcomes", func(t *testing.T) {
		plant := got
		plant.Attempts = slices.Clone(got.Attempts)
		for i := range plant.Attempts {
			switch plant.Attempts[i].WorkSession {
			case history.scope:
				plant.Attempts[i].Outcome = interaction.Failed
			case planningProvedChild:
				plant.Attempts[i].Outcome = interaction.Succeeded
			}
		}
		if err := checkPlanningReviewEvidence(plant, history); err == nil || !strings.Contains(err.Error(), "outcome does not match") {
			t.Fatalf("swapping only attempt outcomes was not rejected by the outcome check: %v", err)
		}
	})
	t.Run("wrong_child_reference_incarnation", func(t *testing.T) {
		for _, name := range []string{"request", "result"} {
			t.Run(name, func(t *testing.T) {
				plant := got
				plant.Attempts = slices.Clone(got.Attempts)
				for i := range plant.Attempts {
					attempt := &plant.Attempts[i]
					if attempt.WorkSession != planningProvedChild {
						continue
					}
					target := &attempt.RequestRef
					if name == "result" {
						target = &attempt.ResultRef
					}
					ref := **target
					ref.Incarnation += "-different"
					*target = &ref
					if err := checkPlanningReviewEvidence(plant, history); err == nil || !strings.Contains(err.Error(), "attempt "+name+" reference does not match") {
						t.Fatalf("changing only the nested %s incarnation was not rejected: %v", name, err)
					}
					return
				}
				t.Fatal("fixture did not return the proven child")
			})
		}
	})
}

func checkPlanningReviewEvidence(got planningReview, history planningReviewHistory) error {
	if len(got.Attempts) != len(history.attempts) {
		return fmt.Errorf("review returned %d attempts; want %d scoped attempts", len(got.Attempts), len(history.attempts))
	}
	attemptIDs := map[string]bool{}
	for _, attempt := range got.Attempts {
		want, expected := history.attempts[attempt.ID]
		if !expected || attemptIDs[attempt.ID] {
			return fmt.Errorf("foreign, duplicate or unproved work entered review: %+v", attempt)
		}
		if attempt.WorkSession != want.session {
			return fmt.Errorf("attempt session does not match stored session for %q: got %q, want %q", attempt.ID, attempt.WorkSession, want.session)
		}
		attemptIDs[attempt.ID] = true
		if attempt.Outcome != want.outcome {
			return fmt.Errorf("attempt %q outcome does not match stored outcome: got %q, want %q", attempt.ID, attempt.Outcome, want.outcome)
		}
		if attempt.ResultExcerpt != want.excerpt {
			return fmt.Errorf("attempt excerpt does not match stored content for %q", attempt.ID)
		}
		if attempt.ResultRecord != want.resultRecord {
			return fmt.Errorf("attempt result record does not match stored record for %q", attempt.ID)
		}
		if !matchesPlanningRef(attempt.RequestRef, history.allowed[attempt.ID]) {
			return fmt.Errorf("attempt request reference does not match the stored request for %q: %+v", attempt.ID, attempt.RequestRef)
		}
		if attempt.ResultID != want.result || !matchesPlanningRef(attempt.ResultRef, history.allowed[want.result]) {
			return fmt.Errorf("attempt result reference does not match the stored result for %q: %+v", attempt.ID, attempt.ResultRef)
		}
	}
	seen := map[string]bool{}
	for _, ref := range got.Evidence {
		pin, allowed := history.allowed[ref.ID]
		if !allowed {
			return fmt.Errorf("review reference %q is outside the scoped records", ref.ID)
		}
		if ref.Sequence != pin.Sequence || ref.SHA256 != pin.SHA256 || ref.Incarnation != pin.Incarnation {
			return fmt.Errorf("review reference %q differs from the scoped record", ref.ID)
		}
		seen[ref.ID] = true
	}
	for id, attempt := range history.attempts {
		if !seen[id] || !seen[attempt.result] {
			return fmt.Errorf("attempt %q or its result is missing from the evidence", id)
		}
	}
	return nil
}

func matchesPlanningRef(got *planningRef, want store.MemoryEvidenceRef) bool {
	return got != nil && want.ID != "" && got.ID == want.ID && got.Sequence == want.Sequence &&
		got.SHA256 == want.SHA256 && got.Incarnation == want.Incarnation
}
