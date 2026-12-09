package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
)

func TestPrivateParentDeletedDuringAdmissionCannotOverfill(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxFileEntries-1; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("p%04d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := newHost(t, newStore(t), Config{})
	writer := h.Bind("p", packagefmt.TierT1, []string{"fs.private"})
	writer.SetFiles(dir, 0)
	deleter := h.Bind("p", packagefmt.TierT1, []string{"fs.private"})
	deleter.SetFiles(dir, 0)
	type answer struct {
		m   map[string]json.RawMessage
		err error
	}
	deleted := make(chan answer, 1)

	observed := make(chan string, 1)
	var once sync.Once
	rootLockWaited := func() bool {
		h.publishMu.Lock()
		defer h.publishMu.Unlock()
		for key, lock := range h.publishLocks {
			if strings.HasPrefix(key, "\x00") && strings.HasSuffix(key, "\x00") && lock.refs >= 2 {
				return true
			}
		}
		return false
	}
	privateAdmitSeam = func() {
		once.Do(func() {
			go func() {
				reply, err := deleter.Dispatch(context.Background(), "invoke-call", []byte(fsParams("fs.delete", "private", "d", "")))
				var m map[string]json.RawMessage
				if err == nil {
					err = json.Unmarshal(reply, &m)
				}
				deleted <- answer{m, err}
			}()
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
				if _, err := os.Lstat(filepath.Join(dir, "d")); errors.Is(err, fs.ErrNotExist) {
					observed <- "removed"
					return
				}
				if rootLockWaited() {
					observed <- "held"
					return
				}
			}
			observed <- "neither"
		})
	}
	t.Cleanup(func() { privateAdmitSeam = nil })
	res := dispatch(t, writer, fsParams("fs.write", "private", "d/x", `{"data":"x"}`))
	var how string
	select {
	case how = <-observed:
	default:
		t.Fatal("control did not run: the admission never reached the seam")
	}
	var del answer
	select {
	case del = <-deleted:
	case <-time.After(10 * time.Second):
		t.Fatal("the deletion never answered")
	}
	if del.err != nil {
		t.Fatalf("the deletion's reply: %v", del.err)
	}
	if how == "neither" {
		t.Fatal("control did not run: the deletion neither finished nor waited on the private-root lock within 10 s")
	}
	entries := 0
	if err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != dir {
			entries++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if entries > MaxFileEntries {
		t.Fatalf("the deletion %s inside the admission and the private directory holds %d entries, above the ceiling %d; the write answered %s %s", how, entries, MaxFileEntries, res["status"], res["reason"])
	}
	if how != "held" {
		t.Fatalf("the deletion %s inside the admission; it must wait on the private-root lock", how)
	}
	wantResult(t, del.m, statusSucceeded, "")
	wantResult(t, res, statusFailed, reasonFSQuotaExceeded)
}

func TestPrivateDeletionFreesRoomForALaterWrite(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "d"), 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxFileEntries-1; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("p%04d", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := newHost(t, newStore(t), Config{})
	writer := h.Bind("p", packagefmt.TierT1, []string{"fs.private"})
	writer.SetFiles(dir, 0)
	deleter := h.Bind("p", packagefmt.TierT1, []string{"fs.private"})
	deleter.SetFiles(dir, 0)
	wantResult(t, dispatch(t, writer, fsParams("fs.write", "private", "d/x", `{"data":"x"}`)), statusFailed, reasonFSQuotaExceeded)
	wantResult(t, dispatch(t, deleter, fsParams("fs.delete", "private", "p0000", "")), statusSucceeded, "")
	wantResult(t, dispatch(t, writer, fsParams("fs.write", "private", "d/x", `{"data":"x"}`)), statusSucceeded, "")
	if got, err := os.ReadFile(filepath.Join(dir, "d", "x")); err != nil || string(got) != "x" {
		t.Fatalf("accepted bytes: %q, %v", got, err)
	}
}
