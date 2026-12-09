package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/store/compressvfs"
)

func plantBrokenCheck(t *testing.T, db *sql.DB) {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range []string{
		`PRAGMA ignore_check_constraints=1`,
		`INSERT INTO ledger (seq, prev, ts, type, ring, payload, content) VALUES (1000, '', 't', 'x', 9, '{}', 'c')`,
		`PRAGMA ignore_check_constraints=0`,
	} {
		if _, err := conn.ExecContext(t.Context(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestQuickCheckThroughAReadOnlyHandleNeverReportsClean(t *testing.T) {
	dir := t.TempDir()
	damaged := filepath.Join(dir, "damaged.db")
	s, err := New(damaged)
	if err != nil {
		t.Fatal(err)
	}
	plantBrokenCheck(t, s.db)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", sqliteDSN(damaged))
	if err != nil {
		t.Fatal(err)
	}
	rw := &Store{db: db}
	if err := rw.QuickCheck(); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("writable QuickCheck on the damaged copy: %v, want the CHECK violation named", err)
	}
	if err := rw.Close(); err != nil {
		t.Fatal(err)
	}

	ro, err := OpenReadOnly(damaged)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()

	var line string
	if err := ro.db.QueryRow(`PRAGMA quick_check`).Scan(&line); err != nil || line != "ok" {
		t.Fatalf("read-only quick_check on the damaged copy answered %q (%v); the premise of the repair changed", line, err)
	}
	if err := ro.QuickCheck(); err == nil || !strings.Contains(err.Error(), "CHECK constraints") {
		t.Fatalf("read-only QuickCheck on the damaged copy: %v, want an incomplete check naming CHECK constraints", err)
	}

	healthy := filepath.Join(dir, "healthy.db")
	h, err := New(healthy)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.QuickCheck(); err != nil {
		t.Fatalf("writable QuickCheck on a healthy store: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	hro, err := OpenReadOnly(healthy)
	if err != nil {
		t.Fatal(err)
	}
	defer hro.Close()
	if err := hro.QuickCheck(); err == nil || !strings.Contains(err.Error(), "CHECK constraints") {
		t.Fatalf("read-only QuickCheck on a healthy store: %v, want an incomplete check naming CHECK constraints", err)
	}
}

type fileState struct {
	sum     [32]byte
	mtimeNs int64
}

func stateOf(t *testing.T, path string) fileState {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fileState{sum: sha256.Sum256(raw), mtimeNs: st.ModTime().UnixNano()}
}

func assertUntouched(t *testing.T, path string, before fileState, after string) {
	t.Helper()
	if got := stateOf(t, path); got != before {
		t.Fatalf("%s: the proven file changed (bytes or mtime)", after)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(path + suffix); err == nil {
			t.Fatalf("%s: a %s sidecar was left beside the proven file", after, suffix)
		}
	}
}

func assertNoScratchLeft(t *testing.T, scratch, after string) {
	t.Helper()
	entries, err := os.ReadDir(scratch)
	if err == nil && len(entries) > 0 {
		t.Fatalf("%s: the scratch folder still holds %d entries (first %q)", after, len(entries), entries[0].Name())
	}
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func imageOf(t *testing.T, s *Store) string {
	t.Helper()
	addTurns(t, s, 3)
	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()
	dst := filepath.Join(t.TempDir(), "aii.db")
	if err := pin.BackupTo(t.Context(), dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func brokenImageOf(t *testing.T) string {
	t.Helper()
	img := imageOf(t, testStore(t))
	if err := compressvfs.Register(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", databaseURI(img)+"?vfs="+compressvfs.Name)
	if err != nil {
		t.Fatal(err)
	}
	plantBrokenCheck(t, db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(img + suffix); err == nil {
			t.Fatalf("fixture: a %s sidecar is left beside the planted image", suffix)
		}
	}
	ro, err := sql.Open("sqlite", databaseURI(img)+"?vfs="+compressvfs.Name+"&mode=ro&immutable=1")
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var ring int
	if err := ro.QueryRow(`SELECT ring FROM ledger WHERE seq = 1000`).Scan(&ring); err != nil || ring != 9 {
		t.Fatalf("fixture: the planted row reads back as ring %d (%v), want 9", ring, err)
	}
	return img
}

type copyCheck func(ctx context.Context, path, scratch string) error

func snapshotProof(ctx context.Context, path, scratch string) error {
	_, _, err := inspectCopyForTest(ctx, path, scratch)
	return err
}

func neverProvenClean(t *testing.T, name string, check copyCheck) {
	img := brokenImageOf(t)
	before := stateOf(t, img)
	scratch := filepath.Join(t.TempDir(), "scratch")
	if err := check(t.Context(), img, scratch); err == nil || !strings.Contains(err.Error(), "CHECK constraint failed") {
		t.Fatalf("%s on an image with a broken CHECK: %v, want the CHECK violation named", name, err)
	}
	assertUntouched(t, img, before, name+" refusing the broken image")
	assertNoScratchLeft(t, scratch, name+" refusing the broken image")

	healthy := imageOf(t, testStore(t))
	hbefore := stateOf(t, healthy)
	hscratch := filepath.Join(t.TempDir(), "scratch")
	if err := check(t.Context(), healthy, hscratch); err != nil {
		t.Fatalf("%s on a healthy image: %v", name, err)
	}
	assertUntouched(t, healthy, hbefore, name+" passing the healthy image")
	assertNoScratchLeft(t, hscratch, name+" passing the healthy image")

	notAFile := t.TempDir()
	dscratch := filepath.Join(t.TempDir(), "scratch")
	if err := check(t.Context(), notAFile, dscratch); err == nil || !strings.Contains(err.Error(), "integrity check: scratch copy") {
		t.Fatalf("%s given a folder: %v, want the scratch copy to fail", name, err)
	}
	assertNoScratchLeft(t, dscratch, name+" after the scratch copy failed")

	cctx, cancel := context.WithCancel(t.Context())
	cancel()
	cscratch := filepath.Join(t.TempDir(), "scratch")
	if err := check(cctx, healthy, cscratch); err == nil {
		t.Fatalf("%s with a cancelled request: nil, want an error", name)
	}
	assertUntouched(t, healthy, hbefore, name+" after a cancelled request")
	assertNoScratchLeft(t, cscratch, name+" after a cancelled request")
}

func TestASnapshotProofOfABrokenCheckIsNeverClean(t *testing.T) {
	neverProvenClean(t, "snapshot proof (InspectCopy)", snapshotProof)
}

func TestAConversionCheckOfABrokenCheckIsNeverClean(t *testing.T) {
	neverProvenClean(t, "conversion check (checkDatabaseImage)", checkImageForTest)
}
