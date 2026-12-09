//go:build (linux && !android) || (darwin && !ios) || windows

package pluginhost

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/plugstore"
)

// LATE ACQUISITION HOLDS REUSED EQUAL-SIZE BLOBS TO THEIR DECLARED DIGEST
// (H11-h-plugin-acquire-11). An equal-size cached blob in b/<sha> whose bytes
// do not match its declared SHA-256 must never be admitted or declared ready
// without being replaced by verified bytes; a writer claiming NeedPresent on
// a corrupt equal-size view file must likewise be rejected by reader digest
// verification. A correctly cached equal-size blob (paired control) is
// verified and admitted with zero downloads.
func TestLateAcquisitionRejectsCorruptEqualSizeCachedBlobAndAdmitsValidOne(t *testing.T) {
	setup := func(t *testing.T) (*modelFixture, *modelFixture, *ActivePlugin, *storeTestWrap) {
		t.Helper()
		base := newModelFixture(t, "base", 512)
		french := newModelFixture(t, "fr-pack", 2048)
		french.decl.When = &ModelWhen{Setting: "tts_language", Values: []string{"fr"}}
		french.decl.Path = "tts/languages/fr/pack.bin"
		server := &modelServer{byURL: map[string]*modelFixture{base.decl.URL: base, french.decl.URL: french}}
		w := openStore(t)
		started := modelMaterial(w, "org.example.speaks", "0.1.0", base.decl)
		if err := materializeInProcess(t.Context(), w, started, server.fetch); err != nil {
			t.Fatal(err)
		}
		ap := &ActivePlugin{
			ID: "org.example.speaks", Version: "0.1.0", ModelsDir: started.ModelsDir, material: started,
			Settings:   []SettingDecl{{Key: "tts_language", Type: SettingEnum, Title: "Speaking language", Default: "en", Values: []string{"en", "fr"}}},
			ModelDecls: []ModelDecl{base.decl, french.decl}, Models: []ModelDecl{base.decl},
		}
		return base, french, ap, &storeTestWrap{w: w, server: server}
	}

	t.Run("corrupt_cached_blob_replaced_by_fetch", func(t *testing.T) {
		_, french, ap, env := setup(t)
		blob, err := env.w.Blob(french.decl.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		corrupt := bytes.Repeat([]byte("X"), len(french.data))
		if bytes.Equal(corrupt, french.data) {
			corrupt[0] ^= 0xff
		}
		if err := os.WriteFile(blob, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}

		var logMu sync.Mutex
		var logBuf bytes.Buffer
		var ready readyLog
		q := newAttachedAcquirer(env.w, env.server.fetch, AcquirerConfig{
			Ready: ready.ready,
			Logf: func(format string, args ...any) {
				logMu.Lock()
				fmt.Fprintf(&logBuf, format+"\n", args...)
				logMu.Unlock()
			},
		})
		want, err := ap.ModelsWanted(map[string]any{"tts_language": "fr"})
		if err != nil {
			t.Fatal(err)
		}
		q.Want(ap.LateMaterial(ap.ModelsAbsent(want)))
		deadline := time.Now().Add(15 * time.Second)
		for len(ready.list()) != 1 {
			if time.Now().After(deadline) {
				st, hasStatus := q.Status(ap.ID)
				logMu.Lock()
				logs := logBuf.String()
				logMu.Unlock()
				t.Fatalf("timed out waiting for late model ready after replacing corrupt cached blob (has_status=%v phase=%q last_error=%q)\nacquirer logs:\n%s", hasStatus, st.Phase, st.LastError, logs)
			}
			time.Sleep(10 * time.Millisecond)
		}

		if n, _ := french.seen(); n < 1 {
			t.Fatalf("corrupt equal-size cached blob was admitted without fetching verified bytes (fetches=%d)", n)
		}
		got, err := os.ReadFile(modelFile(ap.ModelsDir, french.decl))
		if err != nil || !bytes.Equal(got, french.data) {
			t.Fatalf("view file does not hold verified bytes after late acquisition: err=%v equal=%v", err, bytes.Equal(got, french.data))
		}
		gotBlob, err := os.ReadFile(blob)
		if err != nil || !bytes.Equal(gotBlob, french.data) {
			t.Fatalf("store blob was not replaced with verified bytes: err=%v equal=%v", err, bytes.Equal(gotBlob, french.data))
		}
	})

	t.Run("corrupt_cached_blob_offline_refused", func(t *testing.T) {
		_, french, ap, env := setup(t)
		blob, err := env.w.Blob(french.decl.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		corrupt := bytes.Repeat([]byte("Y"), len(french.data))
		if err := os.WriteFile(blob, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}

		var ready readyLog
		q := newAttachedAcquirer(env.w, nil, AcquirerConfig{Ready: ready.ready})
		want, _ := ap.ModelsWanted(map[string]any{"tts_language": "fr"})
		q.Want(ap.LateMaterial(ap.ModelsAbsent(want)))
		waitFor(t, "offline late fetch to stop waiting", func() bool {
			st, ok := q.Status(ap.ID)
			return ok && st.Phase == PhaseWaiting && st.LastError != ""
		})
		if len(ready.list()) != 0 {
			t.Fatalf("Ready fired for corrupt equal-size cached blob while offline: %v", ready.list())
		}
		if _, err := os.Lstat(modelFile(ap.ModelsDir, french.decl)); !os.IsNotExist(err) {
			t.Fatalf("corrupt cached blob was linked into running plugin view while offline: %v", err)
		}
	})

	t.Run("corrupt_view_file_rejected_when_writer_claims_present", func(t *testing.T) {
		_, french, ap, _ := setup(t)
		target := modelFile(ap.ModelsDir, french.decl)
		corrupt := bytes.Repeat([]byte("Z"), len(french.data))

		var mu sync.Mutex
		var asks [][]string
		var ready readyLog
		q := NewAcquirer(AcquirerConfig{
			Ready: ready.ready,
			Logf:  func(string, ...any) {},
			After: func(time.Duration) <-chan time.Time { ch := make(chan time.Time, 1); ch <- time.Now(); return ch },
			Materialize: func(_ context.Context, m Material, _ ModelFetcher) error {
				mu.Lock()
				asks = append(asks, m.Damaged())
				mu.Unlock()
				// Simulate a writer that places/leaves a corrupt equal-size file and claims NeedPresent (nil).
				if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
					return err
				}
				return os.WriteFile(target, corrupt, 0o400)
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		q.Attach(ctx)

		want, _ := ap.ModelsWanted(map[string]any{"tts_language": "fr"})
		q.Want(ap.LateMaterial(ap.ModelsAbsent(want)))
		waitFor(t, "reader digest verification to reject corrupt view file", func() bool {
			st, ok := q.Status(ap.ID)
			return ok && st.Phase == PhaseWaiting && st.LastError != ""
		})
		if len(ready.list()) != 0 {
			t.Fatalf("Ready fired despite corrupt equal-size view file: %v", ready.list())
		}
		mu.Lock()
		gotAsks := append([][]string(nil), asks...)
		mu.Unlock()
		if len(gotAsks) < 2 || len(gotAsks[1]) != 1 || gotAsks[1][0] != "v/"+ap.material.viewKey() {
			t.Fatalf("expected damage report to writer on retry, got asks=%v", gotAsks)
		}
	})

	// Paired control (Fix Road Map L292): a correctly cached equal-size blob in
	// b/<sha> is verified by digest and admitted with ZERO network downloads.
	t.Run("valid_cached_blob_admitted_without_download", func(t *testing.T) {
		_, french, ap, env := setup(t)
		blob, err := env.w.Blob(french.decl.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(blob, french.data, 0o400); err != nil {
			t.Fatal(err)
		}

		var ready readyLog
		q := newAttachedAcquirer(env.w, env.server.fetch, AcquirerConfig{Ready: ready.ready})
		want, err := ap.ModelsWanted(map[string]any{"tts_language": "fr"})
		if err != nil {
			t.Fatal(err)
		}
		q.Want(ap.LateMaterial(ap.ModelsAbsent(want)))
		waitFor(t, "valid cached blob admitted", func() bool { return len(ready.list()) == 1 })

		if n, _ := french.seen(); n != 0 {
			t.Fatalf("valid cached blob triggered unnecessary download (fetches=%d)", n)
		}
		got, err := os.ReadFile(modelFile(ap.ModelsDir, french.decl))
		if err != nil || !bytes.Equal(got, french.data) {
			t.Fatalf("view file does not hold valid cached bytes: err=%v equal=%v", err, bytes.Equal(got, french.data))
		}
	})
}

type storeTestWrap struct {
	w      *plugstore.Writer
	server *modelServer
}
