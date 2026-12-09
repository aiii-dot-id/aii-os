package broker

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestPrivateNestedFileQuotaBeforeMakingParents(t *testing.T) {
	for _, mode := range []string{"write", "inline publish", "staged publish"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			h := newHost(t, newStore(t), Config{})
			b := h.Bind("p", packagefmt.TierT1, []string{"fs.private"})
			b.SetFiles(dir, 0)
			op := "fs.write"
			args := `{"data":"x"}`
			initial := MaxFileEntries - 2
			if mode != "write" {
				op = "fs.publish"
			}
			if mode == "staged publish" {
				args = fmt.Sprintf(`{"from":"stage","sha256":"%x"}`, sha256.Sum256([]byte("x")))
				if err := os.WriteFile(filepath.Join(dir, "stage"), []byte("x"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < initial; i++ {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("p%04d", i)), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			res := dispatch(t, b, fsParams(op, "private", "new/sub/item", args))
			if _, err := os.Lstat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
				t.Errorf("quota refusal must leave both parents absent; first parent stat %v", err)
			}
			wantResult(t, res, statusFailed, reasonFSQuotaExceeded)
			if mode == "staged publish" {
				if got, err := os.ReadFile(filepath.Join(dir, "stage")); err != nil || string(got) != "x" {
					t.Fatalf("staged source after refusal: %q, %v", got, err)
				}
			}

			if err := os.Remove(filepath.Join(dir, "p0000")); err != nil {
				t.Fatal(err)
			}
			wantResult(t, dispatch(t, b, fsParams(op, "private", "new/sub/item", args)), statusSucceeded, "")
			if got, err := os.ReadFile(filepath.Join(dir, "new", "sub", "item")); err != nil || string(got) != "x" {
				t.Fatalf("accepted bytes: %q, %v", got, err)
			}
		})
	}
}

func TestPrivateEntryBudgetIsSharedAcrossBindings(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < MaxFileEntries-2; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("p%04d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	h := newHost(t, newStore(t), Config{})
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan map[string]json.RawMessage, 4)
	for i := 0; i < 4; i++ {
		b := h.Bind("p", packagefmt.TierT1, []string{"fs.private"})
		b.SetFiles(dir, 0)
		op := "fs.write"
		if i%2 == 1 {
			op = "fs.publish"
		}
		params := fsParams(op, "private", fmt.Sprintf("new%d/item", i), `{"data":"x"}`)
		wg.Add(1)
		go func() { defer wg.Done(); <-start; results <- dispatch(t, b, params) }()
	}
	close(start)
	wg.Wait()
	close(results)
	wins := 0
	for result := range results {
		if string(result["status"]) == `"succeeded"` {
			wantResult(t, result, statusSucceeded, "")
			wins++
		} else {
			wantResult(t, result, statusFailed, reasonFSQuotaExceeded)
		}
	}
	if wins != 1 {
		t.Fatalf("wanted precisely one writer to consume the last two entries; got %d", wins)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "new*"))
	if err != nil || len(paths) != 1 {
		t.Fatalf("destination parents %v, %v", paths, err)
	}
}

func TestPrivateEntryQuotaRequiresCompleteMeasurement(t *testing.T) {
	for _, op := range []string{"fs.write", "fs.publish"} {
		t.Run(op, func(t *testing.T) {
			dir := t.TempDir()
			hidden := filepath.Join(dir, "inaccessible")
			if err := os.Mkdir(hidden, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(hidden, "held"), []byte("preserve"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(hidden, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.Chmod(hidden, 0700); err != nil {
					t.Error(err)
				}
			})
			if _, err := os.ReadDir(hidden); err == nil {
				t.Skip("needs a non-privileged account unable to read this fixture directory")
			}
			h := newHost(t, newStore(t), Config{})
			b := h.Bind("p", packagefmt.TierT1, []string{"fs.private"})
			b.SetFiles(dir, 0)
			got := dispatch(t, b, fsParams(op, "private", "new/item", `{"data":"x"}`))
			if _, err := os.Lstat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
				t.Errorf("incomplete quota measurement created destination parent: %v", err)
			}
			wantResult(t, got, statusFailed, reasonFSIOFailed)
		})
	}
}

func TestPrivateTemporaryLockLifetime(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "p")
	h := newHost(t, newStore(t), Config{})
	for i := 0; i < 8; i++ {
		b := h.Bind("p", packagefmt.TierT0, []string{"fs.private"})
		b.SetFiles(dir, 0)
		wantResult(t, dispatch(t, b, fsParams("fs.write", "private", "note", `{"data":"a"}`)), statusSucceeded, "")
		wantResult(t, dispatch(t, b, fsParams("fs.publish", "private", "note", `{"data":"b"}`)), statusSucceeded, "")
		if err := b.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(b.privateDir); !os.IsNotExist(err) {
			t.Fatalf("temporary root after close: %v", err)
		}
	}
	h.publishMu.Lock()
	defer h.publishMu.Unlock()
	if n := len(h.publishLocks); n != 0 {
		t.Fatalf("closed temporary activations left %d registry entries", n)
	}
}

func TestPublishLockHandoff(t *testing.T) {
	h := &Host{}
	var group sync.WaitGroup
	ready := make(chan struct{}, 12)
	release := h.publishLock("", "shared-root", "")
	n := 0
	for i := 0; i < cap(ready); i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			ready <- struct{}{}
			for j := 0; j < 50; j++ {
				unlock := h.publishLock("", "shared-root", "")
				n++
				unlock()
			}
		}()
	}
	for i := 0; i < cap(ready); i++ {
		<-ready
	}
	release()
	group.Wait()
	if n != cap(ready)*50 || len(h.publishLocks) != 0 {
		t.Fatalf("after handoff: counter=%d, retained locks=%d", n, len(h.publishLocks))
	}
}
