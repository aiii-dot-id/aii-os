package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHousekeepDefersContendedCheckpointAndTruncatesAfterRelease(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "checkpoint.db")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.db.SetMaxOpenConns(1)
	const timeout = 4217
	if _, err := s.db.ExecContext(ctx, "PRAGMA busy_timeout=4217"); err != nil {
		t.Fatal(err)
	}

	if _, err := s.db.ExecContext(ctx, "CREATE TEMP TABLE checkpoint_pin (n); CREATE TABLE checkpoint_probe (n)"); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open("sqlite", databaseURI(path)+"?mode=rw")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	reader, err := other.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Rollback()
	count := func(q *sql.Tx) int {
		t.Helper()
		var n int
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM checkpoint_probe").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if got := count(reader); got != 0 {
		t.Fatalf("initial snapshot count %d", got)
	}
	if _, err := s.db.ExecContext(ctx, "INSERT INTO checkpoint_probe VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	before, err := s.CountLiveWork("checkpoint-test")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	report, err := s.Housekeep(ctx)
	elapsed := time.Since(start)
	if err != nil || !strings.Contains(report, "wal checkpoint busy") {
		t.Fatalf("pinned reader: %s, %v", report, err)
	}
	if elapsed >= time.Second {
		t.Errorf("busy checkpoint waited %s (busy_timeout %d ms)", elapsed, timeout)
	}
	if got, err := s.CountLiveWork("checkpoint-test"); err != nil || before != got {
		t.Fatalf("ordinary queue read: got %d, want %d, error %v", got, before, err)
	}
	if got := count(reader); got != 0 {
		t.Fatalf("pinned snapshot changed: %d", got)
	}
	walSize := func() int64 {
		t.Helper()
		st, err := os.Stat(path + "-wal")
		if err != nil {
			t.Fatal(err)
		}
		return st.Size()
	}
	pinnedBytes := walSize()
	if pinnedBytes == 0 {
		t.Fatal("the pinned WAL lost its frames")
	}
	checkConn := func() {
		t.Helper()
		var ms, rows int
		if err := s.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&ms); err != nil || ms != timeout {
			t.Fatalf("pooled timeout: %d, %v", ms, err)
		}
		if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM temp.checkpoint_pin").Scan(&rows); err != nil || rows != 0 {
			t.Fatalf("pinned connection lost: %d, %v", rows, err)
		}
	}
	checkConn()
	if err := reader.Rollback(); err != nil {
		t.Fatal(err)
	}
	report, err = s.Housekeep(ctx)
	if err != nil || !strings.Contains(report, "wal checkpointed (") {
		t.Fatalf("uncontended: %s, %v", report, err)
	}
	checkConn()

	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, "INSERT INTO checkpoint_probe VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	if walSize() == 0 {
		t.Fatal("missing new WAL frame")
	}
	busy, _, err := tryWALCheckpoint(ctx, conn)
	if err != nil || busy != 0 || walSize() != 0 {
		t.Fatalf("TRUNCATE: busy=%d err=%v WAL=%d", busy, err, walSize())
	}
	var n int
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM checkpoint_probe").Scan(&n); err != nil || n != 2 {
		t.Fatalf("data after truncation: %d, %v", n, err)
	}
	t.Logf("busy housekeeping returned in %s; pinned WAL %d bytes; uncontended WAL %d bytes", elapsed, pinnedBytes, walSize())
}

func TestCheckpointPreservesTimeoutAndReportsErrors(t *testing.T) {
	ctx := t.Context()
	s, err := New(filepath.Join(t.TempDir(), "error.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, setting := range []string{"2713", "0"} {
		if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout="+setting); err != nil {
			t.Fatal(err)
		}
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		var rows int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		_, _, checkpointErr := tryWALCheckpoint(ctx, conn)
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if checkpointErr == nil {
			t.Fatal("checkpoint inside active transaction returned success")
		}
		var after string
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&after); err != nil || after != setting {
			t.Fatalf("timeout %s after failure; want %s (%v)", after, setting, err)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := tryWALCheckpoint(cancelled, conn); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled checkpoint: %v", err)
	}
}
