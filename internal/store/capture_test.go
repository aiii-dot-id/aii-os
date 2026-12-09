package store

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func addTurns(t *testing.T, s *Store, n int) {
	t.Helper()
	for i := 0; i < n; i++ {
		if err := s.AddConversationTurn("operator", "a turn the record never holds"); err != nil {
			t.Fatal(err)
		}
	}
}

func dbPathOf(t *testing.T, s *Store) string {
	t.Helper()
	var seq int
	var name, file string
	if err := s.db.QueryRow("PRAGMA database_list").Scan(&seq, &name, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

// noReaderLeft fails when any connection still holds a read snapshot: a
// truncating checkpoint reports busy while one does.
func noReaderLeft(t *testing.T, s *Store, why string) {
	t.Helper()
	var busy, logged, checkpointed int
	if err := s.db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logged, &checkpointed); err != nil {
		t.Fatal(err)
	}
	if busy != 0 {
		t.Fatalf("%s: a read snapshot is still held — the write-ahead log cannot be reset", why)
	}
}

// COMMITTED DATA STILL IN THE WRITE-AHEAD LOG IS IN THE COPY. The control
// is the copy an operator would make by hand — the database file alone —
// which holds none of it: that is the copy this one replaces.
func TestACopyHoldsWhatIsStillInTheWriteAheadLog(t *testing.T) {
	s := testStore(t)
	addTurns(t, s, 7)
	path := dbPathOf(t, s)
	if st, err := os.Stat(path + "-wal"); err != nil || st.Size() == 0 {
		t.Fatalf("fixture: the turns are not in a write-ahead log (%v)", err)
	}

	byHand := filepath.Join(t.TempDir(), "by-hand.db")
	if err := copyFileSynced(path, byHand); err != nil {
		t.Fatal(err)
	}
	if _, held, err := InspectCopy(t.Context(), byHand, filepath.Join(t.TempDir(), "integrity")); err != nil {
		t.Fatal(err)
	} else if held.Ephemeral["conversations"] != 0 {
		t.Fatalf("fixture: the file alone already holds %d turns — they were checkpointed, and this test proves nothing", held.Ephemeral["conversations"])
	}

	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()
	dst := filepath.Join(t.TempDir(), "aii.db")
	if err := pin.BackupTo(t.Context(), dst); err != nil {
		t.Fatal(err)
	}
	pin.Release()
	_, held, err := InspectCopy(t.Context(), dst, filepath.Join(t.TempDir(), "integrity"))
	if err != nil {
		t.Fatal(err)
	}
	if held.Ephemeral["conversations"] != 7 || held.LastTurnSeq != 7 {
		t.Fatalf("THE COPY LOST WHAT WAS IN THE WRITE-AHEAD LOG: %+v", held)
	}
}

// A PIN IS THE INSTANT IT WAS TAKEN. What commits afterwards is in
// neither the copy nor the facts read through the pin, however late they
// are read; and once released, the pin holds nothing.
func TestAPinIsTheInstantItWasTaken(t *testing.T) {
	s := testStore(t)
	addTurns(t, s, 3)
	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()
	addTurns(t, s, 40)

	facts, err := pin.Facts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if facts.Ephemeral["conversations"] != 3 {
		t.Fatalf("THE PIN READ THE LIVE DATABASE: %d turns, pinned at 3", facts.Ephemeral["conversations"])
	}
	dst := filepath.Join(t.TempDir(), "aii.db")
	if err := pin.BackupTo(t.Context(), dst); err != nil {
		t.Fatal(err)
	}
	_, held, err := InspectCopy(t.Context(), dst, filepath.Join(t.TempDir(), "integrity"))
	if err != nil {
		t.Fatal(err)
	}
	if d := facts.Differs(held); d != "" {
		t.Fatalf("THE COPY IS NOT THE PINNED INSTANT: %s", d)
	}
	pin.Release()
	pin.Release() // every path releases; twice is harmless
	noReaderLeft(t, s, "after release")
}

// AWAY FROM THE BOUNDARY THERE IS NO PIN, and no connection is left
// holding a snapshot for a copy that will never be made.
func TestAPinIsRefusedAwayFromTheBoundary(t *testing.T) {
	s := testStore(t)
	addTurns(t, s, 1)
	pin, err := s.PinAt(t.Context(), 7, "00ff")
	if !errors.Is(err, ErrNotAtBoundary) || pin != nil {
		t.Fatalf("a pin was taken away from the captured boundary: pin=%v err=%v", pin, err)
	}
	noReaderLeft(t, s, "after a refused pin")
}

// A COPY NEVER OVERWRITES, AND LEAVES NOTHING BESIDE ITSELF: the file is
// about to be hashed into a checksum list, and a write-ahead file beside
// it would be a file the list does not name.
func TestABackupNeverOverwritesAndLeavesOnlyItsCopy(t *testing.T) {
	s := testStore(t)
	addTurns(t, s, 2)
	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()

	dir := t.TempDir()
	taken := filepath.Join(dir, "taken.db")
	if err := os.WriteFile(taken, []byte("someone else's bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := pin.BackupTo(t.Context(), taken); err == nil {
		t.Fatal("a backup overwrote an existing file")
	}
	if raw, _ := os.ReadFile(taken); string(raw) != "someone else's bytes" {
		t.Fatal("the existing file was changed or removed")
	}
	os.Remove(taken)

	dst := filepath.Join(dir, "aii.db")
	if err := pin.BackupTo(t.Context(), dst); err != nil {
		t.Fatal(err)
	}
	if _, _, err := InspectCopy(t.Context(), dst, filepath.Join(t.TempDir(), "integrity")); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "aii.db" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("the copy and its inspection left more than the copy: %v", names)
	}
}

func TestABackupRefusesAnExistingSidecarWithoutRemovingIt(t *testing.T) {
	s := testStore(t)
	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		dst := filepath.Join(t.TempDir(), "copy.db")
		if err := os.WriteFile(dst+suffix, []byte("existing sidecar"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := pin.BackupTo(t.Context(), dst); err == nil {
			t.Fatal("existing sidecar accepted")
		}
		if b, err := os.ReadFile(dst + suffix); err != nil || string(b) != "existing sidecar" {
			t.Fatalf("foreign sidecar changed: %v", err)
		}
		if _, err := os.Stat(dst); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused copy created a destination: %v", err)
		}
	}
}

func TestABackupReservesItsDestinationExclusively(t *testing.T) {
	s := testStore(t)
	first, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Release()
	second, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer second.Release()
	dir := t.TempDir()
	for round := 0; round < 12; round++ {
		dst := filepath.Join(dir, strconv.Itoa(round)+".db")
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, pin := range []*Pin{first, second} {
			go func(p *Pin) { <-start; results <- p.BackupTo(t.Context(), dst) }(pin)
		}
		close(start)
		one, two := <-results, <-results
		if (one == nil) == (two == nil) {
			t.Fatalf("want exactly one copy, got %v and %v", one, two)
		}
		if _, _, err := InspectCopy(t.Context(), dst, filepath.Join(t.TempDir(), "integrity")); err != nil {
			t.Fatalf("winning copy is not intact: %v", err)
		}
	}
}

func TestScratchWriteErrorOriginDistinction(t *testing.T) {
	s := testStore(t)
	addTurns(t, s, 2)
	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()
	dir := t.TempDir()
	dbCopy := filepath.Join(dir, "aii.db")
	if err := pin.BackupTo(t.Context(), dbCopy); err != nil {
		t.Fatal(err)
	}
	ledgerCopy := filepath.Join(dir, "ledger.jsonl")
	if err := os.WriteFile(ledgerCopy, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	injected := errors.New("injected fault")
	assertScratchWrite := func(t *testing.T, label string, err error, wantScratch bool, wantCause error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected error, got nil", label)
		}
		var swe *ScratchWriteError
		gotScratch := errors.As(err, &swe)
		if gotScratch != wantScratch {
			t.Fatalf("%s: ScratchWriteError=%v, want %v (err=%v)", label, gotScratch, wantScratch, err)
		}
		if wantCause != nil && !errors.Is(err, wantCause) {
			t.Fatalf("%s: err=%v does not unwrap %v", label, err, wantCause)
		}
	}

	t.Run("inspect_destination_faults_are_scratch_write", func(t *testing.T) {
		cases := []struct {
			name  string
			seams ScratchSeams
			cause error
		}{
			{
				name:  "mkdir",
				seams: ScratchSeams{MkdirAll: func(string, os.FileMode) error { return injected }},
				cause: injected,
			},
			{
				name:  "create_temp",
				seams: ScratchSeams{CreateTemp: func(string, string) (*os.File, error) { return nil, injected }},
				cause: injected,
			},
			{
				name:  "write",
				seams: ScratchSeams{WriteDest: func(*os.File, []byte) (int, error) { return 0, injected }},
				cause: injected,
			},
			{
				name:  "short_write",
				seams: ScratchSeams{WriteDest: func(*os.File, []byte) (int, error) { return 0, nil }},
				cause: io.ErrShortWrite,
			},
			{
				name: "close",
				seams: ScratchSeams{CloseDest: func(f *os.File) error {
					_ = f.Close()
					return injected
				}},
				cause: injected,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				scratch := filepath.Join(t.TempDir(), "scratch")
				ctx := WithScratchSeams(t.Context(), tc.seams)
				_, _, err := InspectCopy(ctx, dbCopy, scratch)
				assertScratchWrite(t, tc.name, err, true, tc.cause)
				if _, serr := os.Stat(scratch); !errors.Is(serr, os.ErrNotExist) {
					t.Fatalf("%s: scratch dir still exists: %v", tc.name, serr)
				}
			})
		}
	})

	t.Run("inspect_source_and_cancel_are_not_scratch_write", func(t *testing.T) {
		ctxOpen := WithScratchSeams(t.Context(), ScratchSeams{
			OpenSrc: func(string) (*os.File, error) { return nil, injected },
		})
		_, _, err := InspectCopy(ctxOpen, dbCopy, filepath.Join(t.TempDir(), "open-src"))
		assertScratchWrite(t, "open_src", err, false, injected)

		ctxRead := WithScratchSeams(t.Context(), ScratchSeams{
			ReadSrc: func(*os.File, []byte) (int, error) { return 0, injected },
		})
		_, _, err = InspectCopy(ctxRead, dbCopy, filepath.Join(t.TempDir(), "read-src"))
		assertScratchWrite(t, "read_src", err, false, injected)

		ctxCloseSrc := WithScratchSeams(t.Context(), ScratchSeams{
			CloseSrc: func(f *os.File) error {
				_ = f.Close()
				return injected
			},
		})
		_, _, err = InspectCopy(ctxCloseSrc, dbCopy, filepath.Join(t.TempDir(), "close-src"))
		assertScratchWrite(t, "close_src", err, false, injected)

		preCancel, cancelPre := context.WithCancel(t.Context())
		cancelPre()
		_, _, err = InspectCopy(preCancel, dbCopy, filepath.Join(t.TempDir(), "pre-cancel"))
		assertScratchWrite(t, "pre_cancel", err, false, context.Canceled)

		midCancel, cancelMid := context.WithCancel(t.Context())
		midCtx := WithScratchSeams(midCancel, ScratchSeams{
			ReadSrc: func(f *os.File, p []byte) (int, error) {
				cancelMid()
				if len(p) > 64 {
					p = p[:64]
				}
				return f.Read(p)
			},
		})
		_, _, err = InspectCopy(midCtx, dbCopy, filepath.Join(t.TempDir(), "mid-cancel"))
		assertScratchWrite(t, "mid_cancel", err, false, context.Canceled)
	})

	t.Run("restore_destination_faults_are_scratch_write", func(t *testing.T) {
		cases := []struct {
			name  string
			seams ScratchSeams
			cause error
		}{
			{
				name:  "mkdir",
				seams: ScratchSeams{MkdirAll: func(string, os.FileMode) error { return injected }},
				cause: injected,
			},
			{
				name:  "open_dest",
				seams: ScratchSeams{OpenDest: func(string, int, os.FileMode) (*os.File, error) { return nil, injected }},
				cause: injected,
			},
			{
				name:  "write",
				seams: ScratchSeams{WriteDest: func(*os.File, []byte) (int, error) { return 0, injected }},
				cause: injected,
			},
			{
				name:  "sync",
				seams: ScratchSeams{SyncDest: func(*os.File) error { return injected }},
				cause: injected,
			},
			{
				name: "close",
				seams: ScratchSeams{CloseDest: func(f *os.File) error {
					_ = f.Close()
					return injected
				}},
				cause: injected,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				scratch := filepath.Join(t.TempDir(), "restore")
				ctx := WithScratchSeams(t.Context(), tc.seams)
				_, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, scratch, MirrorHead{})
				assertScratchWrite(t, tc.name, err, true, tc.cause)
				if _, serr := os.Stat(scratch); !errors.Is(serr, os.ErrNotExist) {
					t.Fatalf("%s: scratch dir still exists: %v", tc.name, serr)
				}
			})
		}
	})

	t.Run("restore_source_and_cancel_are_not_scratch_write", func(t *testing.T) {
		ctxOpen := WithScratchSeams(t.Context(), ScratchSeams{
			OpenSrc: func(string) (*os.File, error) { return nil, injected },
		})
		_, _, err := ProveRestore(ctxOpen, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "open-src"), MirrorHead{})
		assertScratchWrite(t, "open_src", err, false, injected)

		ctxRead := WithScratchSeams(t.Context(), ScratchSeams{
			ReadSrc: func(*os.File, []byte) (int, error) { return 0, injected },
		})
		_, _, err = ProveRestore(ctxRead, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "read-src"), MirrorHead{})
		assertScratchWrite(t, "read_src", err, false, injected)

		ctxCloseSrc := WithScratchSeams(t.Context(), ScratchSeams{
			CloseSrc: func(f *os.File) error {
				_ = f.Close()
				return injected
			},
		})
		_, _, err = ProveRestore(ctxCloseSrc, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "close-src"), MirrorHead{})
		assertScratchWrite(t, "close_src", err, false, injected)

		preCancel, cancelPre := context.WithCancel(t.Context())
		cancelPre()
		_, _, err = ProveRestore(preCancel, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "pre-cancel"), MirrorHead{})
		assertScratchWrite(t, "pre_cancel", err, false, context.Canceled)

		midCancel, cancelMid := context.WithCancel(t.Context())
		midCtx := WithScratchSeams(midCancel, ScratchSeams{
			ReadSrc: func(f *os.File, p []byte) (int, error) {
				cancelMid()
				if len(p) > 64 {
					p = p[:64]
				}
				return f.Read(p)
			},
		})
		_, _, err = ProveRestore(midCtx, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "mid-cancel"), MirrorHead{})
		assertScratchWrite(t, "mid_cancel", err, false, context.Canceled)
	})
}

// On mixed source/cancel + destination close faults, both causes remain
// inspectable via errors.Is and errors.As(*ScratchWriteError) identifies the
// destination close cause, while a source fault alone stays untyped.
func TestScratchWriteErrorMixedFaultsPreserveBothCauses(t *testing.T) {
	s := testStore(t)
	addTurns(t, s, 2)
	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()
	dir := t.TempDir()
	dbCopy := filepath.Join(dir, "aii.db")
	if err := pin.BackupTo(t.Context(), dbCopy); err != nil {
		t.Fatal(err)
	}
	ledgerCopy := filepath.Join(dir, "ledger.jsonl")
	if err := os.WriteFile(ledgerCopy, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	srcErr := errors.New("source read/open fault")
	dstCloseErr := errors.New("destination close ENOSPC")

	checkMixed := func(t *testing.T, label string, err error, wantPrimary error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected error, got nil", label)
		}
		if !errors.Is(err, wantPrimary) {
			t.Fatalf("%s: missing primary cause %v in %v", label, wantPrimary, err)
		}
		if !errors.Is(err, dstCloseErr) {
			t.Fatalf("%s: missing destination close cause %v in %v", label, dstCloseErr, err)
		}
		var swe *ScratchWriteError
		if !errors.As(err, &swe) {
			t.Fatalf("%s: expected *ScratchWriteError for destination close fault, got %v", label, err)
		}
		if !errors.Is(swe.Err, dstCloseErr) || errors.Is(swe.Err, wantPrimary) {
			t.Fatalf("%s: ScratchWriteError.Err=%v must wrap only destination close cause %v", label, swe.Err, dstCloseErr)
		}
	}

	failDestClose := func(f *os.File) error {
		_ = f.Close()
		return dstCloseErr
	}

	t.Run("inspect_open_src_and_dest_close", func(t *testing.T) {
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			OpenSrc:   func(string) (*os.File, error) { return nil, srcErr },
			CloseDest: failDestClose,
		})
		_, _, err := InspectCopy(ctx, dbCopy, filepath.Join(t.TempDir(), "ins-open-mix"))
		checkMixed(t, "inspect_open_mix", err, srcErr)
	})

	t.Run("inspect_read_src_and_dest_close", func(t *testing.T) {
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			ReadSrc:   func(*os.File, []byte) (int, error) { return 0, srcErr },
			CloseDest: failDestClose,
		})
		_, _, err := InspectCopy(ctx, dbCopy, filepath.Join(t.TempDir(), "ins-read-mix"))
		checkMixed(t, "inspect_read_mix", err, srcErr)
	})

	t.Run("inspect_close_src_and_dest_close", func(t *testing.T) {
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			CloseSrc: func(f *os.File) error {
				_ = f.Close()
				return srcErr
			},
			CloseDest: failDestClose,
		})
		_, _, err := InspectCopy(ctx, dbCopy, filepath.Join(t.TempDir(), "ins-closesrc-mix"))
		checkMixed(t, "inspect_closesrc_mix", err, srcErr)
	})

	t.Run("inspect_cancel_and_dest_close", func(t *testing.T) {
		cctx, cancel := context.WithCancel(t.Context())
		ctx := WithScratchSeams(cctx, ScratchSeams{
			ReadSrc: func(f *os.File, p []byte) (int, error) {
				cancel()
				if len(p) > 64 {
					p = p[:64]
				}
				return f.Read(p)
			},
			CloseDest: failDestClose,
		})
		_, _, err := InspectCopy(ctx, dbCopy, filepath.Join(t.TempDir(), "ins-cancel-mix"))
		checkMixed(t, "inspect_cancel_mix", err, context.Canceled)
	})

	t.Run("restore_read_src_and_dest_close", func(t *testing.T) {
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			ReadSrc:   func(*os.File, []byte) (int, error) { return 0, srcErr },
			CloseDest: failDestClose,
		})
		_, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "res-read-mix"), MirrorHead{})
		checkMixed(t, "restore_read_mix", err, srcErr)
	})

	t.Run("restore_close_src_and_dest_close", func(t *testing.T) {
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			CloseSrc: func(f *os.File) error {
				_ = f.Close()
				return srcErr
			},
			CloseDest: failDestClose,
		})
		_, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "res-closesrc-mix"), MirrorHead{})
		checkMixed(t, "restore_closesrc_mix", err, srcErr)
	})

	t.Run("restore_cancel_and_dest_close", func(t *testing.T) {
		cctx, cancel := context.WithCancel(t.Context())
		ctx := WithScratchSeams(cctx, ScratchSeams{
			ReadSrc: func(f *os.File, p []byte) (int, error) {
				cancel()
				if len(p) > 64 {
					p = p[:64]
				}
				return f.Read(p)
			},
			CloseDest: failDestClose,
		})
		_, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "res-cancel-mix"), MirrorHead{})
		checkMixed(t, "restore_cancel_mix", err, context.Canceled)
	})

	t.Run("restore_sync_and_dest_close", func(t *testing.T) {
		syncErr := errors.New("destination sync EIO")
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			SyncDest:  func(*os.File) error { return syncErr },
			CloseDest: failDestClose,
		})
		_, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "res-sync-close-mix"), MirrorHead{})
		if !errors.Is(err, syncErr) || !errors.Is(err, dstCloseErr) {
			t.Fatalf("restore_sync_close_mix: want both syncErr and dstCloseErr, got %v", err)
		}
		// Both joined leaves must be typed *ScratchWriteError (unwrap tree check).
		var sweCount int
		var walk func(error)
		walk = func(e error) {
			if e == nil {
				return
			}
			if swe, ok := e.(*ScratchWriteError); ok {
				if errors.Is(swe.Err, syncErr) || errors.Is(swe.Err, dstCloseErr) {
					sweCount++
				}
				return
			}
			if u, ok := e.(interface{ Unwrap() []error }); ok {
				for _, child := range u.Unwrap() {
					walk(child)
				}
				return
			}
			if u, ok := e.(interface{ Unwrap() error }); ok {
				walk(u.Unwrap())
			}
		}
		walk(err)
		if sweCount != 2 {
			t.Fatalf("restore_sync_close_mix: want 2 typed *ScratchWriteError leaves (sync + close), got %d in %v", sweCount, err)
		}
	})

	t.Run("source_only_untyped", func(t *testing.T) {
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			ReadSrc: func(*os.File, []byte) (int, error) { return 0, srcErr },
		})
		for _, tc := range []struct {
			name string
			run  func() error
		}{
			{"inspect", func() error {
				_, _, err := InspectCopy(ctx, dbCopy, filepath.Join(t.TempDir(), "ins-src-only"))
				return err
			}},
			{"restore", func() error {
				_, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, filepath.Join(t.TempDir(), "res-src-only"), MirrorHead{})
				return err
			}},
		} {
			err := tc.run()
			if !errors.Is(err, srcErr) {
				t.Fatalf("%s source_only: missing srcErr in %v", tc.name, err)
			}
			var swe *ScratchWriteError
			if errors.As(err, &swe) {
				t.Fatalf("%s source_only: source fault must stay untyped, got %+v", tc.name, swe)
			}
		}
	})
}

// BeforeRemoveScratch runs after the restore database closes and immediately
// before os.RemoveAll deletes scratchDir on both success and failure paths, so
// callers observing scratchDir on Windows can release directory handles before
// cleanup without masking real RemoveAll faults.
func TestProveRestoreBeforeRemoveScratchSeamRunsBeforeCleanup(t *testing.T) {
	s := testStore(t)
	addTurns(t, s, 2)
	pin, err := s.PinAt(t.Context(), 0, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pin.Release()
	dir := t.TempDir()
	dbCopy := filepath.Join(dir, "aii.db")
	if err := pin.BackupTo(t.Context(), dbCopy); err != nil {
		t.Fatal(err)
	}
	ledgerCopy := filepath.Join(dir, "ledger.jsonl")
	if err := os.WriteFile(ledgerCopy, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("success", func(t *testing.T) {
		scratchDir := filepath.Join(t.TempDir(), ".restore-proof")
		var calls int
		var sawDir string
		var existedAtHook bool
		var dbExistedAtHook bool
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			BeforeRemoveScratch: func(d string) {
				calls++
				sawDir = d
				_, statErr := os.Stat(d)
				existedAtHook = statErr == nil
				_, dbErr := os.Stat(filepath.Join(d, "aii.db"))
				dbExistedAtHook = dbErr == nil
			},
		})
		if _, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, scratchDir, MirrorHead{}); err != nil {
			t.Fatalf("ProveRestore: %v", err)
		}
		if calls != 1 || sawDir != scratchDir || !existedAtHook || !dbExistedAtHook {
			t.Fatalf("hook mismatch: calls=%d sawDir=%q want=%q existedAtHook=%v dbExistedAtHook=%v", calls, sawDir, scratchDir, existedAtHook, dbExistedAtHook)
		}
		if _, err := os.Stat(scratchDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("scratchDir still exists after ProveRestore: %v", err)
		}
	})

	t.Run("copy_error", func(t *testing.T) {
		scratchDir := filepath.Join(t.TempDir(), ".restore-proof-err")
		injected := errors.New("injected source read failure")
		var calls int
		var existedAtHook bool
		ctx := WithScratchSeams(t.Context(), ScratchSeams{
			ReadSrc: func(*os.File, []byte) (int, error) { return 0, injected },
			BeforeRemoveScratch: func(d string) {
				calls++
				_, statErr := os.Stat(d)
				existedAtHook = statErr == nil
			},
		})
		_, _, err := ProveRestore(ctx, dbCopy, ledgerCopy, scratchDir, MirrorHead{})
		if !errors.Is(err, injected) {
			t.Fatalf("expected injected error, got %v", err)
		}
		if calls != 1 || !existedAtHook {
			t.Fatalf("hook mismatch on error: calls=%d existedAtHook=%v", calls, existedAtHook)
		}
		if _, err := os.Stat(scratchDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("scratchDir still exists after failed ProveRestore: %v", err)
		}
	})
}
