//go:build (linux && !android) || (darwin && !ios) || windows

package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLateFirstSelectionVerifiesPreexistingViewFilesWithoutRehashing(t *testing.T) {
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
			ID: "org.example.speaks", Version: "0.1.0", ModelsDir: started.ModelsDir,
			Settings:   []SettingDecl{{Key: "tts_language", Type: SettingEnum, Title: "Speaking language", Default: "en", Values: []string{"en", "fr"}}},
			ModelDecls: []ModelDecl{base.decl, french.decl}, Models: []ModelDecl{base.decl},
		}
		ap.RunsFromForTest(started)
		return base, french, ap, &storeTestWrap{w: w, server: server}
	}

	t.Run("preexisting_valid_view_file_verified_once_with_zero_materialize", func(t *testing.T) {
		base, french, ap, _ := setup(t)
		target := modelFile(ap.ModelsDir, french.decl)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, french.data, 0o400); err != nil {
			t.Fatal(err)
		}
		// Base was verified at activation; french is present on disk by size but
		// has not been digest-verified yet.
		if !ap.ModelVerified(base.decl) {
			t.Fatal("activation-time base model should be marked verified")
		}
		if ap.ModelVerified(french.decl) {
			t.Fatal("preexisting unverified conditional model should not read as verified")
		}
		want, err := ap.ModelsWanted(map[string]any{"tts_language": "fr"})
		if err != nil {
			t.Fatal(err)
		}
		need := ap.ModelsNeedAcquisition(want)
		if whenNames(need) != "fr-pack" {
			t.Fatalf("ModelsNeedAcquisition = %q, want fr-pack", whenNames(need))
		}

		var matCalls atomic.Int32
		var ready readyLog
		q := NewAcquirer(AcquirerConfig{
			Ready: ready.ready,
			Logf:  func(string, ...any) {},
			Materialize: func(context.Context, Material, ModelFetcher) error {
				matCalls.Add(1)
				return nil
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		q.Attach(ctx)

		q.Want(ap.LateMaterial(need))
		waitFor(t, "preexisting valid view file verified and ready", func() bool { return len(ready.list()) == 1 })
		if matCalls.Load() != 0 {
			t.Fatalf("Materialize called %d time(s) for preexisting valid view file, want 0", matCalls.Load())
		}
		if !ap.ModelVerified(french.decl) {
			t.Fatal("ModelVerified remained false after VerifyModels succeeded")
		}
		if again := ap.ModelsNeedAcquisition(want); len(again) != 0 {
			t.Fatalf("verified models still asked for acquisition: %q", whenNames(again))
		}

		// Replacing the view file with a different equal-size file invalidates ModelVerified.
		// target is 0o400 (FILE_ATTRIBUTE_READONLY on Windows, matching published store files).
		corrupt := bytes.Repeat([]byte("S"), len(french.data))
		tmp := target + ".swap"
		if err := os.WriteFile(tmp, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}
		if err := replaceStoreFile(tmp, target); err != nil {
			t.Fatal(err)
		}
		if ap.ModelVerified(french.decl) {
			t.Fatal("ModelVerified stayed true after file was replaced")
		}
		if again := ap.ModelsNeedAcquisition(want); whenNames(again) != "fr-pack" {
			t.Fatalf("replaced file not queued for re-verification: %q", whenNames(again))
		}
	})

	t.Run("preexisting_corrupt_view_file_reports_damage_on_first_materialize", func(t *testing.T) {
		_, french, ap, _ := setup(t)
		target := modelFile(ap.ModelsDir, french.decl)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		corrupt := bytes.Repeat([]byte("D"), len(french.data))
		if err := os.WriteFile(target, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}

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
				// Broken writer leaves damaged file untouched and claims present.
				return nil
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		q.Attach(ctx)

		want, _ := ap.ModelsWanted(map[string]any{"tts_language": "fr"})
		q.Want(ap.LateMaterial(ap.ModelsNeedAcquisition(want)))
		waitFor(t, "preexisting corrupt view file rejected", func() bool {
			st, ok := q.Status(ap.ID)
			return ok && st.Phase == PhaseWaiting && st.LastError != ""
		})
		if len(ready.list()) != 0 {
			t.Fatalf("Ready fired for preexisting corrupt view file: %v", ready.list())
		}
		if ap.ModelVerified(french.decl) {
			t.Fatal("ModelVerified became true for corrupt view file")
		}
		mu.Lock()
		gotAsks := append([][]string(nil), asks...)
		mu.Unlock()
		if len(gotAsks) == 0 || len(gotAsks[0]) != 1 || gotAsks[0][0] != "v/"+ap.material.viewKey() {
			t.Fatalf("first Materialize did not carry damage report for preexisting corrupt view file: asks=%v", gotAsks)
		}
	})
}

func TestNativeStartCarriesAcquireVerifiedModelIdentities(t *testing.T) {
	skipWhereNativeIsRefused(t)
	roots, role := sharedPlatformRoots(t)
	child, err := os.ReadFile(fakechildBin)
	if err != nil {
		t.Fatal(err)
	}

	stageNative := func(t *testing.T, id string) (*modelFixture, *Staged) {
		t.Helper()
		base := newModelFixture(t, "base.bin", 1024)
		rawModels, err := json.Marshal([]ModelDecl{base.decl})
		if err != nil {
			t.Fatal(err)
		}
		server := &modelServer{byURL: map[string]*modelFixture{base.decl.URL: base}}
		pkg := nativePackageWithModels(t, id, child, role, nil, rawModels)
		opts := supervisedOpts(Options{Roots: roots})
		useStore(t, opts, server.fetch)
		staged, err := Stage(context.Background(), pkg, opts)
		if err != nil {
			t.Fatal(err)
		}
		return base, staged
	}

	t.Run("unchanged_file_between_acquire_and_start_is_verified", func(t *testing.T) {
		base, staged := stageNative(t, "org.example.handoff.ok")
		ap, err := staged.Start(context.Background(), newRegistry(t), true)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ap.Deactivate(context.Background()) })
		if !ap.ModelVerified(base.decl) {
			t.Fatal("ModelVerified = false for model file unchanged between Acquire and Start")
		}
		if need := ap.ModelsNeedAcquisition(ap.Models); len(need) != 0 {
			t.Fatalf("ModelsNeedAcquisition = %q for unchanged file, want empty", whenNames(need))
		}
	})

	t.Run("changed_file_between_acquire_and_start_is_not_verified", func(t *testing.T) {
		base, staged := stageNative(t, "org.example.handoff.swapped")
		// Replace the model file inside the view between Acquire and Start while
		// leaving the view record intact; Start must not blindly mark the
		// replacement file verified by size alone.
		target := modelFile(staged.Material().ModelsDir, base.decl)
		corrupt := bytes.Repeat([]byte("Z"), len(base.data))
		tmp := target + ".swap"
		if err := os.WriteFile(tmp, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}
		// target is published 0o400 by publishFile (FILE_ATTRIBUTE_READONLY on Windows).
		if err := replaceStoreFile(tmp, target); err != nil {
			t.Fatal(err)
		}
		ap, err := staged.Start(context.Background(), newRegistry(t), true)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ap.Deactivate(context.Background()) })
		if ap.ModelVerified(base.decl) {
			t.Fatal("ModelVerified = true for model file replaced between Acquire and Start")
		}
		if need := ap.ModelsNeedAcquisition(ap.Models); whenNames(need) != base.decl.Name {
			t.Fatalf("ModelsNeedAcquisition = %q, want %q", whenNames(need), base.decl.Name)
		}
	})
}

func TestHashVerifiedFileContextBindsOpenHandleIdentity(t *testing.T) {
	dir := t.TempDir()
	dataA := bytes.Repeat([]byte("A"), 512)
	dataB := bytes.Repeat([]byte("B"), 512)
	pathA := filepath.Join(dir, "a.bin")
	pathB := filepath.Join(dir, "b.bin")
	if err := os.WriteFile(pathA, dataA, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pathB, dataB, 0o400); err != nil {
		t.Fatal(err)
	}
	fiA, err := os.Lstat(pathA)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("matching_open_handle_returns_bound_identity", func(t *testing.T) {
		sum, fiOpen, err := hashVerifiedFileContext(context.Background(), pathA, fiA, int64(len(dataA)))
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if sum != sha(dataA) {
			t.Fatalf("sum = %q, want %q", sum, sha(dataA))
		}
		if fiOpen == nil || !sameRecord(fiA, fiOpen) {
			t.Fatalf("returned handle FileInfo did not match hashed file")
		}
	})

	t.Run("mismatched_open_handle_rejected_as_changed", func(t *testing.T) {
		// Pass fiA (pre-open Lstat of file A) while opening equal-size file B:
		// simulates a path swap between pre-open Lstat and os.Open.
		if _, _, err := hashVerifiedFileContext(context.Background(), pathB, fiA, int64(len(dataA))); !errors.Is(err, errModelFileChanged) {
			t.Fatalf("got err=%v, want errModelFileChanged", err)
		}
	})

	t.Run("symlink_replacing_path_rejected_after_open", func(t *testing.T) {
		link := filepath.Join(dir, "link.bin")
		if err := os.Symlink(pathA, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		// Even if fiBefore matched target A (so f.Stat() matches fiBefore),
		// the post-hash os.Lstat(link) sees a symlink and refuses.
		if _, _, err := hashVerifiedFileContext(context.Background(), link, fiA, int64(len(dataA))); !errors.Is(err, errModelFileChanged) {
			t.Fatalf("got err=%v, want errModelFileChanged", err)
		}
	})
}
