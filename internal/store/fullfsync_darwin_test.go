package store

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store/compressvfs"
)

// A STORE ON macOS ASKS FOR A FULL SYNC. A plain fsync there does not
// force the drive's cache to stable storage; F_FULLFSYNC does, and SQLite uses
// it only when fullfsync is on. The store opened neither format with it: a
// measurement on the Mac (2026-11-18, a scratch driver with a hook in
// _full_fsync) saw plain fsync on every commit and checkpoint, and with
// fullfsync(1) every one became F_FULLFSYNC and succeeded. That measurement is
// the evidence of which native call is made; this test holds the setting, read
// back from the store's own connections: a new store in the ordinary format,
// the same store converted to the zstd container format real identity stores
// use (ActivateFormatAtStartup, which reopens it), and that file opened again
// by store.New.
func TestAStoreOnMacOSAsksForAFullSync(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	asks := func(t *testing.T, s *Store, want string) {
		t.Helper()
		conn, err := s.DB().Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var format string
		var full int
		if err := conn.QueryRowContext(t.Context(), "PRAGMA "+compressvfs.FormatPragma).Scan(&format); err != nil {
			t.Fatal(err)
		}
		if format != want {
			t.Fatalf("rig: the store is in the %q format, want %q", format, want)
		}
		if err := conn.QueryRowContext(t.Context(), "PRAGMA fullfsync").Scan(&full); err != nil {
			t.Fatal(err)
		}
		if full != 1 {
			t.Fatalf("a store in the %q format asks for no full sync: PRAGMA fullfsync = %d", format, full)
		}
	}

	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("a new store, the ordinary format", func(t *testing.T) { asks(t, s, "sqlite") })

	result, err := s.ActivateFormatAtStartup(t.Context(), path, "zstd")
	if err != nil || result.Opened == nil {
		t.Fatalf("rig: converting to zstd: %+v %v", result, err)
	}
	if result.Opened != s {
		s.Close()
	}
	t.Run("converted to the zstd format", func(t *testing.T) { asks(t, result.Opened, "zstd") })
	result.Opened.Close()

	again, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	t.Run("the zstd store opened again", func(t *testing.T) { asks(t, again, "zstd") })
}

// THE MAC'S OWN DRIVE TAKES THE PROBE: the probe the store
// makes at open, the real F_FULLFSYNC on a test file beside a store in the
// test's own directory, is taken; a store opened there says nothing of it; and
// the test file is gone afterwards. This is the darwin half: the seam's refusal
// is shown on every platform beside it.
func TestTheMacsOwnDriveTakesTheFullSyncProbe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "store.db")
	log := logsink.CaptureForTest(t)
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := probeFullSync(path); err != nil {
		t.Fatalf("the full-sync probe beside the store failed here: %v", err)
	}
	if log.Contains("full sync") {
		t.Fatalf("a store on a drive that takes F_FULLFSYNC said something of it:\n%s", log.String())
	}
	left, err := filepath.Glob(filepath.Join(filepath.Dir(path), ".fullsync-probe-*"))
	if err != nil || len(left) != 0 {
		t.Fatalf("the probe left its test file beside the store: %v %v", left, err)
	}
}

// THE PROBE LEAVES THE STORE'S LOCKS IN PLACE. Where locks are POSIX advisory locks, closing ANY descriptor of a
// file drops every lock the process holds on it, SQLite's included
// (https://www.sqlite.org/howtocorrupt.html, 2.2). A WAL connection keeps a
// shared lock on the database file while it is open; another process sees it
// as a read lock over SQLite's shared byte range. The probe runs at every
// writable open, so after an open that lock must still be held. The rig first
// shows the lock with the probe replaced by one that touches nothing, so a
// format whose open takes no such lock cannot pass by saying nothing.
func TestTheFullSyncProbeLeavesTheStoresLocksInPlace(t *testing.T) {
	for _, format := range []string{"sqlite", "zstd"} {
		t.Run(format, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "store.db")
			if format == "zstd" {
				s, err := New(path)
				if err != nil {
					t.Fatal(err)
				}
				result, err := s.ActivateFormatAtStartup(t.Context(), path, "zstd")
				if err != nil || result.Opened == nil {
					t.Fatalf("rig: converting to zstd: %+v %v", result, err)
				}
				if result.Opened != s {
					s.Close()
				}
				result.Opened.Close()
			}
			open := func(t *testing.T) *Store {
				t.Helper()
				s, err := New(path)
				if err != nil {
					t.Fatal(err)
				}
				var n int
				if err := s.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM sqlite_master").Scan(&n); err != nil {
					t.Fatal(err)
				}
				return s
			}

			prev := fullSyncProbe
			fullSyncProbe = func(string) error { return nil }
			s := open(t)
			rig := sharedLockSeenFromAnotherProcess(t, path)
			s.Close()
			fullSyncProbe = prev
			if !rig {
				t.Fatalf("rig: with a probe that touches nothing, no other process sees the %s store's shared lock; this test cannot tell a dropped lock from none", format)
			}

			s = open(t)
			defer s.Close()
			if !sharedLockSeenFromAnotherProcess(t, path) {
				t.Fatalf("after the full-sync probe at open, no other process sees the %s store's shared lock: the probe dropped the locks SQLite holds on the file", format)
			}
		})
	}
}

// sqliteSharedFirst and sqliteSharedSize are the unix VFS's shared lock range
// (PENDING_BYTE+2, 510 bytes).
const (
	sqliteSharedFirst = 0x40000000 + 2
	sqliteSharedSize  = 510
)

const lockReaderEnv = "AII_STORE_LOCK_READER_PATH"

// sharedLockSeenFromAnotherProcess runs this test binary again as a child that
// asks, with F_GETLK, whether a write lock over SQLite's shared range would be
// blocked. POSIX locks a process holds do not block itself, so only another
// process can see them.
func sharedLockSeenFromAnotherProcess(t *testing.T, path string) bool {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperStoreLockReader$", "-test.count=1")
	cmd.Env = append(os.Environ(), lockReaderEnv+"="+path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("rig: the lock reader failed: %v\n%s", err, out)
	}
	switch {
	case strings.Contains(string(out), "LOCK held"):
		return true
	case strings.Contains(string(out), "LOCK free"):
		return false
	}
	t.Fatalf("rig: the lock reader said neither held nor free:\n%s", out)
	return false
}

// TestHelperStoreLockReader is the child of sharedLockSeenFromAnotherProcess;
// run directly it does nothing.
func TestHelperStoreLockReader(t *testing.T) {
	path := os.Getenv(lockReaderEnv)
	if path == "" {
		t.Skip("the lock reader runs only as a child")
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lk := syscall.Flock_t{Type: syscall.F_WRLCK, Whence: 0, Start: sqliteSharedFirst, Len: sqliteSharedSize}
	if err := syscall.FcntlFlock(f.Fd(), syscall.F_GETLK, &lk); err != nil {
		t.Fatal(err)
	}
	if lk.Type == syscall.F_UNLCK {
		fmt.Println("LOCK free")
		return
	}
	fmt.Printf("LOCK held type %d pid %d\n", lk.Type, lk.Pid)
}
