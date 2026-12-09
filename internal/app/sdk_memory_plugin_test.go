//go:build !android && !ios

package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

type memoryPluginContext struct {
	Applicability     string `json:"applicability"`
	ProjectID         string `json:"project_id"`
	WorkSessionID     string `json:"work_session_id"`
	SourceIncarnation string `json:"source_incarnation"`
}

type memoryPluginStored struct {
	Stored     bool                      `json:"stored"`
	ID         string                    `json:"id"`
	Outcome    string                    `json:"outcome"`
	Of         string                    `json:"of"`
	Scope      string                    `json:"scope"`
	ReasonCode string                    `json:"reasonCode"`
	Context    memoryPluginContext       `json:"context"`
	Evidence   []store.MemoryEvidenceRef `json:"evidence"`
}

type memoryPluginSearch struct {
	Results []struct {
		ID            string                    `json:"id"`
		Text          string                    `json:"text"`
		Snippet       string                    `json:"snippet"`
		TextTruncated bool                      `json:"text_truncated"`
		SupersededBy  string                    `json:"superseded_by"`
		Context       memoryPluginContext       `json:"context"`
		Evidence      []store.MemoryEvidenceRef `json:"evidence"`
	} `json:"results"`
	Count     int    `json:"count"`
	Matched   int    `json:"matched"`
	Shown     int    `json:"shown"`
	Truncated bool   `json:"truncated"`
	Policy    string `json:"policy"`
	Selection string `json:"selection"`
}

func TestSDKMemoryPlugin(t *testing.T) {
	dir := os.Getenv("AII_MEMORY_PLUGIN")
	if dir == "" {
		t.Skip("set AII_MEMORY_PLUGIN to the prepared actual-plugin fixture directory")
	}
	b, expiredBuild, expiredEnv, archivedBuild, archivedEnv := memoryPackageFixture(t, dir, "0.7.0")
	assertExpiredCertifierRootRefused := func(t *testing.T, label string, target compatBuild, env *sigenvelope.PublicKeyEnvelope) {
		t.Helper()

		if err := sigenvelope.ValidatePublicKeyEnvelope(env, crypto.ProfileRoot); !errors.Is(err, sigenvelope.ErrOutsideWindow) {
			t.Fatalf("%s: expected typed ErrOutsideWindow from envelope validator, got: %v", label, err)
		}

		if pinned, err := packagefmt.PinnedOrShipped(target.root, packagefmt.KeyTypePublisherCertifier); err == nil || pinned != nil {
			t.Fatalf("%s: PinnedOrShipped must refuse expired root and return nil, got pinned=%v err=%v", label, pinned, err)
		}

		var perr *packagefmt.Error
		if _, err := pluginhost.Verify(target.v1, &pluginhost.Options{
			Roots:       packagefmt.TrustRoots{PublisherCertifier: env},
			HostVersion: "0.2.3",
		}); !errors.As(err, &perr) || perr.Reason != packagefmt.ReasonPublisherCertInvalid || perr.Step != "publisher-chain" {
			t.Fatalf("%s: direct Verify with expired root must fail publisher-chain (%s), got: %v", label, packagefmt.ReasonPublisherCertInvalid, err)
		}
		perr = nil
		if _, err := pluginhost.Verify(target.v1, &pluginhost.Options{HostVersion: "0.2.3"}); !errors.As(err, &perr) || perr.Reason != packagefmt.ReasonTrustRootUnavailable || perr.Step != "publisher-chain" {
			t.Fatalf("%s: Verify with nil certifier root must fail publisher-chain (%s), got: %v", label, packagefmt.ReasonTrustRootUnavailable, err)
		}

		refused := startCompatHostMayRefuse(t, target, "T1")
		if refused.app.pluginOpts != nil {
			t.Fatalf("%s: App kept non-nil pluginOpts despite expired certifier root", label)
		}
		if opts, err := refused.app.buildPluginOptions(refused.app.store, refused.app.toolReg, nil); err == nil || opts != nil {
			t.Fatalf("%s: App buildPluginOptions did not reject expired certifier root: opts=%v err=%v", label, opts, err)
		}
		if refused.active(t) != nil || len(refused.app.facility.Snapshot().Instances) != 0 {
			t.Fatalf("%s: signed plugin activated under an expired certifier root: %s", label, whyNotActive(refused.app))
		}
	}
	t.Run("host_floor", func(t *testing.T) {
		_, err := pluginhost.Verify(b.t0, &pluginhost.Options{HostVersion: "0.1.18"})
		var floor *pluginhost.HostVersionError
		if !errors.As(err, &floor) || !floor.HostTooOld || floor.Min != "0.1.19" {
			t.Fatalf("actual package must refuse the old host before activation: %v", err)
		}
	})
	t.Run("expired_certifier_root_refused", func(t *testing.T) {
		assertExpiredCertifierRootRefused(t, "synthetic-expired-root", expiredBuild, expiredEnv)
	})
	t.Run("archived_expired_certifier_root_refused", func(t *testing.T) {
		assertExpiredCertifierRootRefused(t, "archived-expired-root", archivedBuild, archivedEnv)
	})
	h := startCompatHost(t, b, "T1")
	h.grant(t, "kv", "memory")
	invoke := func(t *testing.T, task, op string, args map[string]any) conversation.Observation {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		if task != "" {
			ctx = context.WithValue(ctx, identity.SubagentWorkSession{}, task)
		}
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		call := llm.ToolCall{ID: "memory-integration", Type: "function", EmissionOrdinal: 1}
		call.Function.Name, call.Function.Arguments = h.tool(op), string(raw)
		return h.app.executeToolCall(ctx, call)
	}
	decode := func(t *testing.T, task, op string, args map[string]any, out any) {
		t.Helper()
		obs := invoke(t, task, op, args)
		if obs.Failed || obs.Refused || obs.ReasonCode != "" {
			t.Fatalf("%s refused: %+v", op, obs)
		}
		if err := json.Unmarshal([]byte(memoryPluginBody(t, b.pluginID, obs.Text)), out); err != nil {
			t.Fatalf("%s result: %v: %s", op, err, obs.Text)
		}
	}
	var legacy, note memoryPluginStored
	t.Run("unscoped_default_is_explicit_legacy", func(t *testing.T) {
		decode(t, "", "store", map[string]any{"content": "unscoped compatibility note"}, &legacy)
		if !legacy.Stored || legacy.ID == "" || legacy.Context.Applicability != "legacy" || legacy.Context.WorkSessionID != "" {
			t.Fatalf("no task must remain explicitly unscoped: %+v", legacy)
		}
	})
	st := h.app.store
	if err := st.SetActiveProject("memory-project-a"); err != nil {
		t.Fatal(err)
	}
	if err := st.StartWorkSession(t.Context(), "memory-task-a", "synthetic memory integration"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetActiveProject("unrelated-ui-project"); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordToolStart("memory-evidence-turn", 1, "main", "synthetic", "evidence-call", "fixture.check", "{}"); err != nil {
		t.Fatal(err)
	}
	page, err := st.QueryInteractions(t.Context(), interaction.Query{Version: 1, Filter: interaction.Filter{Kinds: []interaction.Kind{interaction.ToolCall}}})
	if err != nil || len(page.Rows) != 1 {
		t.Fatalf("retained evidence fixture: %+v %v", page, err)
	}
	record, err := json.Marshal(page.Rows[0])
	if err != nil {
		t.Fatal(err)
	}
	ref := store.MemoryEvidenceRef{ID: page.Rows[0].ID, Sequence: strconv.FormatUint(page.Rows[0].Sequence, 10), SHA256: interaction.Hash(record), Incarnation: page.Incarnation}

	text := strings.TrimSpace(strings.Repeat("Complete scoped text must survive the guest and broker. ", 100))
	t.Run("trusted_scope_and_full_evidence", func(t *testing.T) {
		forged := invoke(t, "memory-task-a", "store", map[string]any{"content": "forged context must refuse", "_host_work_session": map[string]any{"id": "forged", "reason": "forged"}})
		if !forged.Refused || forged.ReasonCode != "OPERATION_ARGUMENT_INVALID" {
			t.Fatalf("model-supplied reserved context was admitted: %+v", forged)
		}
		decode(t, "memory-task-a", "store", map[string]any{"content": text, "evidence": []store.MemoryEvidenceRef{ref}}, &note)
		if !note.Stored || note.ID == "" || note.Scope != "persistent" || note.Context.Applicability != "task" || note.Context.WorkSessionID != "memory-task-a" || note.Context.ProjectID != "memory-project-a" || note.Context.SourceIncarnation != page.Incarnation {
			t.Fatalf("mutable UI or caller args stole trusted task scope: %+v", note)
		}
		if len(note.Evidence) != 1 || note.Evidence[0].ID != ref.ID || note.Evidence[0].SHA256 != ref.SHA256 || note.Evidence[0].Availability != "available" {
			t.Fatalf("evidence lost: %+v", note.Evidence)
		}
		var found memoryPluginSearch
		decode(t, "memory-task-a", "search", map[string]any{"id": note.ID}, &found)
		if len(found.Results) != 1 || found.Results[0].Text != text || found.Results[0].TextTruncated || found.Results[0].Context != note.Context || len(found.Results[0].Evidence) != 1 || found.Results[0].Evidence[0] != note.Evidence[0] {
			t.Fatalf("full detail lost: %+v", found)
		}
		var query memoryPluginSearch
		decode(t, "memory-task-a", "search", map[string]any{"query": "Complete scoped text", "exact": true}, &query)
		if query.Matched != 1 || query.Shown != 1 || len(query.Results) != 1 || query.Results[0].ID != note.ID || query.Results[0].Text != text {
			t.Fatalf("query lost usable result or coverage: %+v", query)
		}
	})
	t.Run("recent_inspects_without_reinforcement", func(t *testing.T) {
		ref := store.MemoryRef{Store: "plugin_memories", ID: note.ID}
		before, _, err := st.MemoryAccessOf(ref)
		if err != nil {
			t.Fatal(err)
		}
		var recent memoryPluginSearch
		decode(t, "memory-task-a", "search", map[string]any{"recent": true}, &recent)
		after, _, err := st.MemoryAccessOf(ref)
		if err != nil || after.Count != before.Count || recent.Policy != "none" || recent.Count != 1 || recent.Shown != 1 || recent.Matched != 1 || recent.Results[0].ID != note.ID || recent.Results[0].Text != text {
			t.Fatalf("inspection changed memory or hid coverage: before=%+v after=%+v result=%+v err=%v", before, after, recent, err)
		}
	})
	t.Run("evidence_refusal_does_not_write", func(t *testing.T) {
		before := len(h.memories(t))
		bad := ref
		bad.SHA256 = strings.Repeat("0", 64)
		obs := invoke(t, "memory-task-a", "store", map[string]any{"content": "must not be saved", "evidence": []store.MemoryEvidenceRef{bad}})
		var got memoryPluginStored
		if err := json.Unmarshal([]byte(memoryPluginBody(t, b.pluginID, obs.Text)), &got); err != nil {
			t.Fatalf("refusal result: %v: %+v", err, obs)
		}
		if got.Stored || got.ReasonCode != "OPERATION_ARGUMENT_INVALID" || len(h.memories(t)) != before {
			t.Fatalf("invalid evidence was accepted or wrote a row: %+v %+v", got, obs)
		}
	})
	t.Run("correction_is_current_row_cas", func(t *testing.T) {
		var correction memoryPluginStored
		decode(t, "memory-task-a", "store", map[string]any{"content": "Corrected scoped lesson", "supersedes": note.ID}, &correction)
		if !correction.Stored || correction.Outcome != "updated" || correction.Of != note.ID || correction.ID == note.ID {
			t.Fatalf("correction: %+v", correction)
		}
		before := len(h.memories(t))
		obs := invoke(t, "memory-task-a", "store", map[string]any{"content": "Stale correction must refuse", "supersedes": note.ID})
		var stale memoryPluginStored
		if err := json.Unmarshal([]byte(memoryPluginBody(t, b.pluginID, obs.Text)), &stale); err != nil {
			t.Fatalf("refusal result: %v: %+v", err, obs)
		}
		if stale.Stored || stale.ReasonCode != "MEMORY_NOT_FOUND" || len(h.memories(t)) != before {
			t.Fatalf("stale correction wrote: %+v %+v", stale, obs)
		}
		var old memoryPluginSearch
		decode(t, "memory-task-a", "search", map[string]any{"id": note.ID}, &old)
		if len(old.Results) != 1 || old.Results[0].Text != text || old.Results[0].SupersededBy != correction.ID {
			t.Fatalf("historical full detail lost successor: %+v", old)
		}
	})
	t.Run("other_task_cannot_retrieve_task_note", func(t *testing.T) {
		if err := st.SetActiveProject("memory-project-a"); err != nil {
			t.Fatal(err)
		}
		if err := st.StartWorkSession(t.Context(), "memory-task-b", "other synthetic task"); err != nil {
			t.Fatal(err)
		}
		var recent memoryPluginSearch
		decode(t, "memory-task-b", "search", map[string]any{"recent": true}, &recent)
		if recent.Count != 0 || recent.Matched != 0 {
			t.Fatalf("another task or legacy note leaked: %+v", recent)
		}
	})
	t.Run("escaped_maximum_note_has_complete_detail", func(t *testing.T) {

		content := "bounded detail " + strings.Repeat("\x01", (16<<10)-len("bounded detail "))
		var large memoryPluginStored
		decode(t, "memory-task-a", "store", map[string]any{"content": content}, &large)
		var found memoryPluginSearch
		decode(t, "memory-task-a", "search", map[string]any{"id": large.ID}, &found)
		if len(found.Results) != 1 || found.Results[0].Text != content || found.Results[0].TextTruncated || found.Truncated {
			t.Fatal("a valid maximum-size note did not return complete by ID")
		}
	})
}

func memoryPluginBody(t *testing.T, id, text string) string {
	t.Helper()
	prefix := "[[[EXTERNAL_UNTRUSTED_CONTENT]]] source: plugin " + id + "\n"
	const suffix = "\n[[[END_EXTERNAL_UNTRUSTED_CONTENT]]]"
	if !strings.HasPrefix(text, prefix) || !strings.HasSuffix(text, suffix) {
		t.Fatalf("not the expected host-fenced plugin result: %s", text)
	}
	return strings.TrimSuffix(strings.TrimPrefix(text, prefix), suffix)
}

func memoryPackageFixture(t *testing.T, dir, version string) (
	valid, expired compatBuild,
	expiredEnvOut *sigenvelope.PublicKeyEnvelope,
	archived compatBuild,
	archivedEnvOut *sigenvelope.PublicKeyEnvelope,
) {
	t.Helper()
	worker := filepath.Join(dir, "aii-plugin-worker")
	unsigned := filepath.Join(dir, "memory-t0.aiiospkg")
	diskV1 := filepath.Join(dir, "memory-"+version+".aiiospkg")
	diskRootPath := filepath.Join(dir, "certifier-root.pub.json")
	diskStatusPath := filepath.Join(dir, packagetest.StatusFileCertifier)
	for _, path := range []string{worker, unsigned, diskV1, diskRootPath, diskStatusPath} {
		compatFixtureFile(t, path)
	}

	raw, err := os.ReadFile(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	t.Logf("memory unsigned package sha256=%s", hex.EncodeToString(digest[:]))

	spec := unpackUnsignedPackageSpec(t, raw, false)
	if !bytes.Equal(packagetest.Build(spec), raw) {
		t.Fatal("test signing reconstruction changed unsigned memory package")
	}

	var manifest struct {
		ID      string `json:"id"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(spec.Manifest, &manifest); err != nil {
		t.Fatalf("parse memory-t0 manifest.json: %v", err)
	}
	if manifest.ID == "" || manifest.Version != version {
		t.Fatalf("memory-t0 manifest id=%q version=%q, want non-empty id and version %q", manifest.ID, manifest.Version, version)
	}
	if wantRoot := manifest.ID + "-" + version; spec.Root != wantRoot {
		t.Fatalf("memory-t0 archive root=%q, want %q", spec.Root, wantRoot)
	}

	v1Raw, err := os.ReadFile(diskV1)
	if err != nil {
		t.Fatal(err)
	}
	v1Spec := unpackUnsignedPackageSpec(t, v1Raw, true)
	if v1Spec.Root != spec.Root || !bytes.Equal(v1Spec.Manifest, spec.Manifest) || len(v1Spec.InstallFiles) != len(spec.InstallFiles) {
		t.Fatalf("archival signed package payload differs from memory-t0.aiiospkg: root=%q/%q files=%d/%d", v1Spec.Root, spec.Root, len(v1Spec.InstallFiles), len(spec.InstallFiles))
	}
	for name, wantBytes := range spec.InstallFiles {
		if gotBytes, ok := v1Spec.InstallFiles[name]; !ok || !bytes.Equal(gotBytes, wantBytes) {
			t.Fatalf("archival signed package install-root/%s differs from memory-t0.aiiospkg", name)
		}
	}

	rawDiskRoot, err := os.ReadFile(diskRootPath)
	if err != nil {
		t.Fatal(err)
	}
	var diskEnv sigenvelope.PublicKeyEnvelope
	if err := json.Unmarshal(rawDiskRoot, &diskEnv); err != nil {
		t.Fatalf("parse archival certifier-root.pub.json: %v", err)
	}
	archivedEnvOut = &diskEnv
	archived = compatBuild{
		pluginID: manifest.ID,
		worker:   worker,
		t0:       unsigned,
		v1:       diskV1,
		root:     diskRootPath,
		status:   diskStatusPath,
	}

	signer, err := packagetest.NewSigner()
	if err != nil {
		t.Fatal(err)
	}
	if err := signer.SignT1(&spec); err != nil {
		t.Fatal(err)
	}
	status, err := signer.Certifier.SignRevocationStatus(1, nil)
	if err != nil {
		t.Fatal(err)
	}
	rootBytes, err := json.Marshal(signer.Certifier.Env)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	expiredEnv := *signer.Certifier.Env
	expiredEnv.CreatedAt = now.Add(-48 * time.Hour).Format(time.RFC3339)
	expiredEnv.NotBefore = now.Add(-48 * time.Hour).Format(time.RFC3339)
	expiredEnv.ExpiresAt = now.Add(-24 * time.Hour).Format(time.RFC3339)
	expiredRootBytes, err := json.Marshal(&expiredEnv)
	if err != nil {
		t.Fatal(err)
	}
	expiredEnvOut = &expiredEnv

	tmp := t.TempDir()
	valid = compatBuild{
		pluginID: manifest.ID,
		worker:   worker,
		t0:       unsigned,
		v1:       filepath.Join(tmp, "memory-"+version+".aiiospkg"),
		root:     filepath.Join(tmp, "certifier-root.pub.json"),
		status:   filepath.Join(tmp, packagetest.StatusFileCertifier),
	}
	expired = valid
	expired.root = filepath.Join(tmp, "expired-certifier-root.pub.json")

	for path, data := range map[string][]byte{
		valid.v1:     packagetest.Build(spec),
		valid.root:   rootBytes,
		valid.status: status,
		expired.root: expiredRootBytes,
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{valid.v1, valid.root, valid.status, expired.root} {
		compatFixtureFile(t, path)
	}
	return valid, expired, expiredEnvOut, archived, archivedEnvOut
}

func unpackUnsignedPackageSpec(t *testing.T, raw []byte, allowSignatures bool) packagetest.PackageSpec {
	t.Helper()
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	tr := tar.NewReader(z)
	spec := packagetest.PackageSpec{InstallFiles: map[string][]byte{}}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if spec.Root == "" {
			root, _, ok := strings.Cut(h.Name, "/")
			if !ok || root == "" {
				t.Fatalf("package entry %q lacks root directory", h.Name)
			}
			spec.Root = root
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(h.Name, spec.Root+"/")
		switch {
		case name == "manifest.json":
			spec.Manifest = data
		case strings.HasPrefix(name, "install-root/"):
			spec.InstallFiles[strings.TrimPrefix(name, "install-root/")] = data
		case allowSignatures && strings.HasPrefix(name, "signatures/"):
			continue
		default:
			t.Fatalf("unexpected package member %q", name)
		}
	}
	return spec
}
