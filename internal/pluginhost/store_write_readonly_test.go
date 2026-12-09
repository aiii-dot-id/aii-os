//go:build (linux && !android) || (darwin && !ios) || windows

package pluginhost

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/plugstore"
)

func TestReplaceReadOnlyStoreFilesPreservesBusyRefusal(t *testing.T) {
	t.Run("ensure_store_blob_replaces_readonly_corrupt_cached_blob", func(t *testing.T) {
		w := openStore(t)
		good := bytes.Repeat([]byte("g"), 2048)
		d := declOf("stt", "stt.bin", good)
		blob, err := w.Blob(d.SHA256)
		if err != nil {
			t.Fatal(err)
		}
		corrupt := bytes.Repeat([]byte("X"), len(good))
		if err := os.WriteFile(blob, corrupt, 0o400); err != nil {
			t.Fatal(err)
		}
		f := newStoreFetch()
		f.serve(d.URL, good)
		work := viewWork([]string{"stt"}, d)
		if err := EnsureEntry(context.Background(), w, work, f.fetch, Adoption{}, nil); err != nil {
			t.Fatalf("EnsureEntry over read-only corrupt cached blob: %v", err)
		}
		if got, err := os.ReadFile(blob); err != nil || !bytes.Equal(got, good) {
			t.Fatalf("blob after EnsureEntry: err=%v equal=%v", err, bytes.Equal(got, good))
		}
		view, _ := w.View(plugstore.ViewKey(modelsDigest, work.View.Names))
		if got, err := os.ReadFile(modelFile(view, d)); err != nil || !bytes.Equal(got, good) {
			t.Fatalf("view file after EnsureEntry: err=%v equal=%v", err, bytes.Equal(got, good))
		}
	})

	t.Run("repair_entry_replaces_readonly_damaged_blob_and_views", func(t *testing.T) {
		w := openStore(t)
		good := bytes.Repeat([]byte("r"), 4096)
		d := declOf("stt", "stt.bin", good)
		f := newStoreFetch()
		f.serve(d.URL, good)
		a := viewWork([]string{"stt"}, d)
		b := viewWork([]string{"stt", "other"}, d)
		for _, work := range []StoreWork{a, b} {
			if err := EnsureEntry(context.Background(), w, work, f.fetch, Adoption{}, nil); err != nil {
				t.Fatal(err)
			}
		}
		blob, _ := w.Blob(d.SHA256)

		flipByte(t, blob)
		if err := os.Chmod(blob, 0o400); err != nil {
			t.Fatal(err)
		}
		if err := RepairEntry(context.Background(), w, a, f.fetch, Adoption{}, nil); err != nil {
			t.Fatalf("RepairEntry over read-only damaged blob and views: %v", err)
		}
		bfi, err := os.Stat(blob)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(blob); err != nil || !bytes.Equal(got, good) {
			t.Fatalf("blob after RepairEntry: err=%v equal=%v", err, bytes.Equal(got, good))
		}
		for _, work := range []StoreWork{a, b} {
			view, _ := w.View(plugstore.ViewKey(modelsDigest, work.View.Names))
			p := modelFile(view, d)
			if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, good) {
				t.Fatalf("view %s after RepairEntry: err=%v equal=%v", p, err, bytes.Equal(got, good))
			}
			if fi, err := os.Stat(p); err != nil || !os.SameFile(fi, bfi) {
				t.Fatalf("view %s is not linked to repaired blob: err=%v", p, err)
			}
		}
	})

	t.Run("link_into_replaces_readonly_view_file", func(t *testing.T) {
		w := openStore(t)
		good := bytes.Repeat([]byte("l"), 1024)
		d := declOf("stt", "stt.bin", good)
		f := newStoreFetch()
		f.serve(d.URL, good)
		blob, err := ensureStoreBlob(context.Background(), w, d, f.fetch, Adoption{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		viewDir := filepath.Join(t.TempDir(), "v")
		target := modelFile(viewDir, d)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, bytes.Repeat([]byte("S"), len(good)), 0o400); err != nil {
			t.Fatal(err)
		}
		if err := linkInto("testview", viewDir, d, blob); err != nil {
			t.Fatalf("linkInto over read-only view file: %v", err)
		}
		bfi, _ := os.Stat(blob)
		tfi, err := os.Stat(target)
		if err != nil || !os.SameFile(tfi, bfi) {
			t.Fatalf("target is not linked to blob after linkInto: err=%v", err)
		}
	})
}
