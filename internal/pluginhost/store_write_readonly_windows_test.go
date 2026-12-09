//go:build windows

package pluginhost

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/plugstore"
	"golang.org/x/sys/windows"
)

func TestRepairEntryWindowsHeldHandleDistinguishesSharingFromReadOnly(t *testing.T) {
	for _, tc := range []struct {
		name           string
		mode           os.FileMode
		requireSharing bool
	}{
		{name: "writable_held_without_delete_share", mode: 0o600, requireSharing: true},
		{name: "readonly_held_without_delete_share", mode: 0o400, requireSharing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := openStore(t)
			good := bytes.Repeat([]byte("h"), 4096)
			d := declOf("stt", "stt.bin", good)
			f := newStoreFetch()
			f.serve(d.URL, good)
			a := viewWork([]string{"stt"}, d)
			if err := EnsureEntry(context.Background(), w, a, f.fetch, Adoption{}, nil); err != nil {
				t.Fatal(err)
			}
			blob, _ := w.Blob(d.SHA256)
			flipByte(t, blob)
			if err := os.Chmod(blob, tc.mode); err != nil {
				t.Fatal(err)
			}
			view, _ := w.View(plugstore.ViewKey(modelsDigest, a.View.Names))
			viewFile := modelFile(view, d)

			held, err := os.Open(viewFile)
			if err != nil {
				t.Fatal(err)
			}
			err = RepairEntry(context.Background(), w, a, f.fetch, Adoption{}, nil)
			_ = held.Close()
			t.Logf("%s: underlying Windows error = %v", tc.name, err)
			if !errors.Is(err, plugstore.ErrBusy) {
				t.Fatalf("%s: got %v, want plugstore.ErrBusy", tc.name, err)
			}
			if tc.requireSharing && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				t.Fatalf("%s: got %v, want underlying ERROR_SHARING_VIOLATION (proving refusal came from held handle rather than read-only attribute)", tc.name, err)
			}
			if err := RepairEntry(context.Background(), w, a, f.fetch, Adoption{}, nil); err != nil {
				t.Fatalf("%s: RepairEntry after closing handle failed: %v", tc.name, err)
			}
		})
	}
}

func TestReplaceStoreFilePreservesReadOnlyOnHardLinksAndFailsClosedWithoutMutating(t *testing.T) {
	isReadOnly := func(t *testing.T, p string) bool {
		t.Helper()
		ptr, err := windows.UTF16PtrFromString(p)
		if err != nil {
			t.Fatal(err)
		}
		attrs, err := windows.GetFileAttributes(ptr)
		if err != nil {
			t.Fatalf("GetFileAttributes(%s): %v", p, err)
		}
		return attrs&windows.FILE_ATTRIBUTE_READONLY != 0
	}

	dir := t.TempDir()
	dst := filepath.Join(dir, "blob.bin")
	other := filepath.Join(dir, "other-view.bin")
	src := filepath.Join(dir, "fresh.bin")
	if err := os.WriteFile(dst, []byte("old-bytes"), 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(dst, other); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("new-bytes"), 0o400); err != nil {
		t.Fatal(err)
	}

	t.Run("unavailable_rename_ex_fails_closed_without_mutating_dst_or_hard_link", func(t *testing.T) {
		err := replaceStoreFileWith(src, dst, func(windows.Handle, []uint16) error {
			return windows.ERROR_INVALID_PARAMETER
		})
		if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			t.Fatalf("got %v, want ERROR_INVALID_PARAMETER", err)
		}
		if got, rerr := os.ReadFile(dst); rerr != nil || string(got) != "old-bytes" {
			t.Fatalf("dst mutated on failed rename: %q %v", got, rerr)
		}
		if got, rerr := os.ReadFile(other); rerr != nil || string(got) != "old-bytes" {
			t.Fatalf("other hard link mutated on failed rename: %q %v", got, rerr)
		}
		if !isReadOnly(t, dst) || !isReadOnly(t, other) {
			t.Fatalf("read-only attribute cleared on failure: dst_ro=%v other_ro=%v", isReadOnly(t, dst), isReadOnly(t, other))
		}
		if got, rerr := os.ReadFile(src); rerr != nil || string(got) != "new-bytes" {
			t.Fatalf("src missing or mutated on failed rename: %q %v", got, rerr)
		}
	})

	t.Run("real_ntfs_replace_preserves_readonly_on_both_new_dst_and_other_hard_link", func(t *testing.T) {
		if err := replaceStoreFile(src, dst); err != nil {
			t.Fatalf("replaceStoreFile: %v", err)
		}
		if got, rerr := os.ReadFile(dst); rerr != nil || string(got) != "new-bytes" {
			t.Fatalf("dst after replace: %q %v", got, rerr)
		}
		if got, rerr := os.ReadFile(other); rerr != nil || string(got) != "old-bytes" {
			t.Fatalf("other hard link after replace: %q %v", got, rerr)
		}
		if !isReadOnly(t, dst) || !isReadOnly(t, other) {
			t.Fatalf("read-only attribute lost after replace: dst_ro=%v other_ro=%v", isReadOnly(t, dst), isReadOnly(t, other))
		}
		if _, err := os.Stat(src); !os.IsNotExist(err) {
			t.Fatalf("src still exists after replace: %v", err)
		}
	})
}
