//go:build (linux && !android) || (darwin && !ios) || windows

package app

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
)

func TestAppLateModelsRejectsCorruptEqualSizeCachedBlobAndAdmitsValidOne(t *testing.T) {
	t.Run("corrupt_cached_blob_refetched_before_ready", func(t *testing.T) {
		r := newLateRig(t)
		blob, err := r.store.w.Blob(r.fr.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		corrupt := bytes.Repeat([]byte("X"), len(r.frBytes))
		if bytes.Equal(corrupt, r.frBytes) {
			corrupt[0] ^= 0xff
		}
		if err := os.WriteFile(blob, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}

		if _, err := r.a.applyConfigChange(map[string]any{"plugins.settings." + lateID + ".tts_language": "fr"}); err != nil {
			t.Fatalf("choosing French: %v", err)
		}
		eventually(t, "verified French pack on disk", r.packOnDisk)
		eventually(t, "setting line ready after verified fetch", func() bool {
			st := r.state(t)
			return st != nil && st.State == dashboard.SettingModelsReady && st.FilesPresent == 1
		})
		if r.fetches() != 1 {
			t.Fatalf("corrupt equal-size cached blob was not refetched (fetches=%d, want 1)", r.fetches())
		}
	})

	t.Run("corrupt_cached_blob_offline_not_ready", func(t *testing.T) {
		r := newLateRig(t)
		blob, err := r.store.w.Blob(r.fr.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		corrupt := bytes.Repeat([]byte("Y"), len(r.frBytes))
		if err := os.WriteFile(blob, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}
		r.mu.Lock()
		r.fail = &pluginhost.FetchStatusError{Status: 404}
		r.mu.Unlock()

		if _, err := r.a.applyConfigChange(map[string]any{"plugins.settings." + lateID + ".tts_language": "fr"}); err != nil {
			t.Fatalf("choosing French: %v", err)
		}
		eventually(t, "setting line stopped on corrupt cached blob when fetch fails", func() bool {
			st := r.state(t)
			return st != nil && st.State == dashboard.SettingModelsStopped
		})
		if _, err := os.Lstat(filepath.Join(r.dir, r.fr.Name)); !os.IsNotExist(err) {
			t.Fatalf("corrupt cached blob was linked into running plugin dir: %v", err)
		}
	})

	t.Run("corrupt_view_file_writer_present_not_ready", func(t *testing.T) {
		r := newLateRig(t)
		corrupt := bytes.Repeat([]byte("Z"), len(r.frBytes))
		target := filepath.Join(r.dir, r.fr.Name)

		var readyCalls atomic.Int32
		r.a.lateModels = pluginhost.NewAcquirer(pluginhost.AcquirerConfig{
			Logf:  func(string, ...any) {},
			After: func(time.Duration) <-chan time.Time { ch := make(chan time.Time, 1); ch <- time.Now(); return ch },
			Materialize: func(_ context.Context, _ pluginhost.Material, _ pluginhost.ModelFetcher) error {

				if got, err := os.ReadFile(target); err == nil && bytes.Equal(got, corrupt) {
					return nil
				}
				return os.WriteFile(target, corrupt, 0o400)
			},
			Ready: func(id string) {
				readyCalls.Add(1)
				r.a.lateModelsReady(id)
			},
		})
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		r.a.lateModels.Attach(ctx)

		if _, err := r.a.applyConfigChange(map[string]any{"plugins.settings." + lateID + ".tts_language": "fr"}); err != nil {
			t.Fatalf("choosing French: %v", err)
		}
		eventually(t, "lateModels to reject corrupt equal-size view file", func() bool {
			st, ok := r.a.lateModels.Status(lateID)
			return ok && st.Phase == pluginhost.PhaseWaiting && strings.Contains(st.LastError, "digest")
		})
		if readyCalls.Load() != 0 {
			t.Fatalf("lateModelsReady fired %d time(s) for corrupt view file", readyCalls.Load())
		}

		r.a.reconcileLateModels()
		if st := r.state(t); st == nil || st.State == dashboard.SettingModelsReady {
			t.Fatalf("settingModelsView falsely reported Ready for corrupt view file: %+v", st)
		}
	})

	t.Run("preexisting_corrupt_view_file_first_selection_repaired_before_ready", func(t *testing.T) {
		r := newLateRig(t)
		corrupt := bytes.Repeat([]byte("Q"), len(r.frBytes))
		if bytes.Equal(corrupt, r.frBytes) {
			corrupt[0] ^= 0xff
		}
		target := filepath.Join(r.dir, r.fr.Name)
		if err := os.WriteFile(target, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}

		r.mu.Lock()
		r.hold = make(chan struct{})
		held := r.hold
		r.mu.Unlock()

		if _, err := r.a.applyConfigChange(map[string]any{"plugins.settings." + lateID + ".tts_language": "fr"}); err != nil {
			t.Fatalf("choosing French: %v", err)
		}
		eventually(t, "repair fetch for preexisting corrupt view file to start", func() bool { return r.fetches() > 0 })
		if st := r.state(t); st == nil || st.State == dashboard.SettingModelsReady {
			t.Fatalf("settingModelsView falsely reported Ready for preexisting corrupt view file while repair in flight: %+v", st)
		}
		close(held)
		eventually(t, "verified French pack replacing preexisting corrupt view file", r.packOnDisk)
		eventually(t, "setting line ready after repairing preexisting corrupt view file", func() bool {
			st := r.state(t)
			return st != nil && st.State == dashboard.SettingModelsReady && st.FilesPresent == 1
		})
		if r.fetches() != 1 {
			t.Fatalf("preexisting corrupt view file fetch count = %d, want 1", r.fetches())
		}
	})

	t.Run("preexisting_corrupt_view_file_first_selection_offline_not_ready", func(t *testing.T) {
		r := newLateRig(t)
		corrupt := bytes.Repeat([]byte("R"), len(r.frBytes))
		if bytes.Equal(corrupt, r.frBytes) {
			corrupt[0] ^= 0xff
		}
		if err := os.WriteFile(filepath.Join(r.dir, r.fr.Name), corrupt, 0o400); err != nil {
			t.Fatal(err)
		}
		r.mu.Lock()
		r.fail = &pluginhost.FetchStatusError{Status: 404}
		r.mu.Unlock()

		if _, err := r.a.applyConfigChange(map[string]any{"plugins.settings." + lateID + ".tts_language": "fr"}); err != nil {
			t.Fatalf("choosing French: %v", err)
		}
		eventually(t, "setting line stopped when preexisting corrupt view file cannot be repaired", func() bool {
			st := r.state(t)
			return st != nil && st.State == dashboard.SettingModelsStopped
		})
		r.a.reconcileLateModels()
		if st := r.state(t); st == nil || st.State == dashboard.SettingModelsReady {
			t.Fatalf("settingModelsView falsely reported Ready for unrepairable preexisting corrupt view file: %+v", st)
		}
	})

	t.Run("preexisting_valid_view_file_first_selection_verified_without_download", func(t *testing.T) {
		r := newLateRig(t)
		target := filepath.Join(r.dir, r.fr.Name)
		if err := os.WriteFile(target, r.frBytes, 0o400); err != nil {
			t.Fatal(err)
		}

		r.mu.Lock()
		r.fail = &pluginhost.FetchStatusError{Status: 404}
		r.mu.Unlock()

		if _, err := r.a.applyConfigChange(map[string]any{"plugins.settings." + lateID + ".tts_language": "fr"}); err != nil {
			t.Fatalf("choosing French: %v", err)
		}
		eventually(t, "setting line ready after verifying preexisting valid view file", func() bool {
			st := r.state(t)
			return st != nil && st.State == dashboard.SettingModelsReady && st.FilesPresent == 1
		})
		eventually(t, "finished verification job to be forgotten", func() bool {
			_, on := r.a.lateModels.Status(lateID)
			return !on
		})
		if r.fetches() != 0 {
			t.Fatalf("preexisting valid view file triggered unnecessary download (fetches=%d, want 0)", r.fetches())
		}

		for range 5 {
			if st := r.state(t); st == nil || st.State != dashboard.SettingModelsReady {
				t.Fatalf("repeated settingModelsView read lost Ready state: %+v", st)
			}
		}
		r.a.reconcileLateModels()
		if _, on := r.a.lateModels.Status(lateID); on || r.fetches() != 0 {
			t.Fatalf("steady-state reconcile started a redundant job (%v) or fetch (%d)", on, r.fetches())
		}

		corrupt := bytes.Repeat([]byte("W"), len(r.frBytes))
		tmp := target + ".swap"
		if err := os.WriteFile(tmp, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}

		if err := os.Chmod(target, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, target); err != nil {
			t.Fatal(err)
		}
		if st := r.state(t); st == nil || st.State == dashboard.SettingModelsReady {
			t.Fatalf("replaced view file still reported Ready: %+v", st)
		}
	})

	t.Run("valid_cached_blob_ready_without_download", func(t *testing.T) {
		r := newLateRig(t)
		blob, err := r.store.w.Blob(r.fr.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(blob, r.frBytes, 0o400); err != nil {
			t.Fatal(err)
		}

		if _, err := r.a.applyConfigChange(map[string]any{"plugins.settings." + lateID + ".tts_language": "fr"}); err != nil {
			t.Fatalf("choosing French: %v", err)
		}
		eventually(t, "valid cached French pack linked into view", r.packOnDisk)
		eventually(t, "setting line ready from valid cached blob", func() bool {
			st := r.state(t)
			return st != nil && st.State == dashboard.SettingModelsReady && st.FilesPresent == 1
		})
		if r.fetches() != 0 {
			t.Fatalf("valid cached blob triggered unnecessary download (fetches=%d, want 0)", r.fetches())
		}
	})
}
