package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store/compressvfs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaFS embed.FS

const storeIdleConnections = 2

type Store struct {
	droppedAtOpen []SuccessorDrop

	db *sql.DB

	frozen frozenState

	mu sync.RWMutex

	workObserver func(WorkEvent)

	operatorASCII atomic.Bool

	operatorVoices atomic.Pointer[map[string]bool]

	selfModelMaxTokens atomic.Int64

	anchorsAtStart atomic.Pointer[anchorsAtStart]

	ring2EvidenceChars atomic.Int64

	charterMaxTokens atomic.Int64

	toolResultRunes atomic.Int64

	reasoningSeen atomic.Bool

	claimLimitMu sync.RWMutex
	claimLimits  map[string]int

	readOnly               bool
	historicalInteractions bool

	historicalExperienceMark string
	historicalProject        bool
	historicalAnnotations    bool

	unmarkedWords bool

	historicalTurnMetrics bool

	txh           *sql.Tx
	schemaContext context.Context
	schemaReplay  bool
	schemaStartup bool

	marksUnread       bool
	schemaConversions map[string]RuntimeConversion

	interactionOnce     sync.Once
	interactionInstance string
	interactionObserver func()
	outboxListeners     []func()

	activeProject string
}

type dbi interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

type rowScanner interface{ Scan(...any) error }

func (s *Store) h() dbi {
	if s.txh != nil {
		if s.schemaContext != nil {
			return boundStatements{contextQueries: s.txh, ctx: s.schemaContext}
		}

		return s.txh
	}
	return s.w()
}

func New(path string) (*Store, error) {
	return openSchema(context.Background(), path, nil, nil, nil, false)
}

func OpenAndReplay(ctx context.Context, path string, head MirrorHead, source EventSource) (*Store, error) {
	if source == nil {
		return nil, &SchemaError{"source", fmt.Errorf("verified event source is required")}
	}
	return openSchema(ctx, path, &head, source, nil, false)
}

func OpenForStartup(ctx context.Context, path string, head MirrorHead, source EventSource) (*Store, error) {
	if source == nil {
		return nil, &SchemaError{"source", fmt.Errorf("verified event source is required")}
	}
	return openSchema(ctx, path, &head, source, nil, true)
}

func openSchema(ctx context.Context, path string, head *MirrorHead, source EventSource, carry *CarryReport, startup bool) (*Store, error) {
	return openSchemaWithOpener(ctx, path, head, source, carry, startup, func(p string) (*sql.DB, error) {
		if err := compressvfs.Register(); err != nil {
			return nil, err
		}
		if dir := filepath.Dir(p); dir != "." && dir != "" {
			if err := os.MkdirAll(dir, 0750); err != nil {
				return nil, err
			}
		}
		return sql.Open("sqlite", sqliteDSN(p)+"&vfs="+compressvfs.Name)
	})
}

func openSchemaWithOpener(ctx context.Context, path string, head *MirrorHead, source EventSource, carry *CarryReport, startup bool, opener func(string) (*sql.DB, error)) (opened *Store, retErr error) {
	var started time.Time
	var processed uint64
	completed := false
	if startup {
		started = time.Now()
		var headSeq uint64
		if head != nil {
			headSeq = head.Seq
		}
		logsink.Info("store.start", "opening store and replaying verified record (head seq %d)", headSeq)
		defer func() {
			elapsed := time.Since(started).Round(time.Millisecond)
			if completed && retErr == nil {
				applied := processed
				if head != nil {
					applied = head.Seq
				}
				logsink.Info("store.end", "store open complete: %d record(s) applied in %s", applied, elapsed)
				return
			}
			var outcome *SchemaFailure
			if retErr != nil && errors.As(retErr, &outcome) {
				switch outcome.Outcome {
				case SchemaCommitted:
					logsink.Warn("store.end", "store open failed (schema committed; readback verification failed; %d record(s) processed in %s)", processed, elapsed)
					return
				case SchemaUnknown:
					logsink.Warn("store.end", "store open failed (commit outcome unknown; %d record(s) processed in %s)", processed, elapsed)
					return
				}
			}
			logsink.Warn("store.end", "store open failed (%d record(s) processed in %s)", processed, elapsed)
		}()
	}
	db, err := opener(path)
	if err != nil {
		return nil, err
	}

	defer func() {
		if opened == nil {
			_ = db.Close()
		}
	}()
	db.SetMaxIdleConns(storeIdleConnections)
	s, err := prepareSchemaStoreCount(ctx, db, head, source, carry, startup, &processed)
	if err != nil {
		return nil, err
	}
	sayIfFullSyncRefused(path)
	completed = true
	return s, nil
}

func prepareSchemaStore(ctx context.Context, db *sql.DB, head *MirrorHead, source EventSource, carry *CarryReport, startup bool) (*Store, error) {
	return prepareSchemaStoreCount(ctx, db, head, source, carry, startup, nil)
}

func prepareSchemaStoreCount(ctx context.Context, db *sql.DB, head *MirrorHead, source EventSource, carry *CarryReport, startup bool, processed *uint64) (*Store, error) {
	s := &Store{db: db, schemaReplay: source != nil, schemaStartup: startup}
	raw, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		db.Close()
		return nil, err
	}
	var notes []string
	err = s.withSchema(ctx, string(raw), func() error {
		var objects int
		if err := s.h().QueryRow("SELECT COUNT(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'").Scan(&objects); err != nil {
			return err
		}
		var before map[string]int64
		if carry != nil {
			var e error
			before, e = s.catalogCounts()
			if e != nil {
				return e
			}
		}
		if head != nil {
			seq, e := s.acknowledgedSequence(string(raw))
			if e != nil {
				return e
			}
			if seq > head.Seq {
				return &MirrorAheadError{Mirror: seq, Record: head.Seq}
			}
		}
		var e error
		notes, e = s.applyDeclaredReplacements(string(raw))
		if e != nil {
			return e
		}

		held, e := s.heldToolStarts()
		if e != nil {
			return &SchemaError{Phase: "tool record", Cause: e}
		}
		rep, e := s.reconcileSchema(string(raw))
		if e != nil {
			return e
		}
		s.droppedAtOpen = rep.SuccessorDrops
		notes = append(notes, rep.Lines()...)

		notes = append(notes, s.ensureSidecars(rep.RebuildSidecars...)...)
		if e := s.upgradeInteractionHistory(); e != nil {
			return &SchemaError{Phase: "interaction history", Cause: e}
		}
		if note, e := s.markEarlierWords(); e != nil {
			return &SchemaError{Phase: "operator words", Cause: e}
		} else if note != "" {
			notes = append(notes, note)
		}
		if note, e := s.carryToolStarts(held); e != nil {
			return &SchemaError{Phase: "tool record", Cause: e}
		} else if note != "" {
			notes = append(notes, note)
		}

		if startup {
			if e := clearPluginKVTemp(s.h(), nil); e != nil {
				return &SchemaError{Phase: "expired plugin state", Cause: e}
			}
			if e := clearPluginMemoryTemp(s.h(), nil); e != nil {
				return &SchemaError{Phase: "expired plugin state", Cause: e}
			}
		}
		if objects == 0 {
			notes = nil
		}
		if e := probeMemoryFunctions(s.h()); e != nil {
			return e
		}
		if source != nil {
			if e := s.replayInTransaction(source, head, processed); e != nil {
				return e
			}
		}
		if e := s.auditSchema(); e != nil {
			return e
		}
		if carry != nil {
			if e := s.checkCarry(before, carry); e != nil {
				return e
			}
		}
		var e2 error
		s.activeProject, e2 = s.getRuntimeMeta(activeProjectKey)
		return e2
	})
	s.schemaReplay = false
	s.schemaStartup = false
	if err != nil {
		var outcome *SchemaFailure
		if errors.As(err, &outcome) && outcome.Outcome == SchemaCommitted {
			if checkErr := s.verifyCommittedSchema(ctx, head); checkErr == nil {
				logsink.Warn("store.decision", "schema committed; failed connection discarded and database verified on a fresh connection: %v", err)
				err = nil
			} else {
				err = errors.Join(err, &SchemaError{Phase: "committed readback", Cause: checkErr})
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("open database: %w", errors.Join(err, db.Close()))
	}
	for _, note := range notes {
		logsink.Info("store.decision", "%s", note)
	}

	s.takeAnchorsAtStart(s.db)
	return s, nil
}

type MirrorAheadError struct{ Mirror, Record uint64 }

func (e *MirrorAheadError) Error() string {
	return fmt.Sprintf("ledger ends at seq %d but the projection mirror acknowledged seq %d", e.Record, e.Mirror)
}

type MirrorReadError struct{ Cause error }

func (e *MirrorReadError) Error() string {
	return "read acknowledged mirror before replay: " + e.Cause.Error()
}
func (e *MirrorReadError) Unwrap() error { return e.Cause }

func openPreparedStore(path string) (*Store, error) {
	return openPreparedStoreWithDriver(path, "sqlite")
}

func openPreparedStoreWithDriver(path, driverName string) (*Store, error) {
	db, err := sql.Open(driverName, sqliteDSN(path)+"&vfs="+compressvfs.Name)
	if err != nil {
		return nil, err
	}
	db.SetMaxIdleConns(storeIdleConnections)
	s := &Store{db: db}
	if err := s.auditSchema(); err != nil {
		db.Close()
		return nil, err
	}
	if err := probeMemoryFunctions(s.h()); err != nil {
		db.Close()
		return nil, err
	}
	s.activeProject, err = s.getRuntimeMeta(activeProjectKey)
	if err != nil {
		db.Close()
		return nil, err
	}
	sayIfFullSyncRefused(path)
	return s, nil
}

func OpenReadOnly(path string) (*Store, error) {
	if err := compressvfs.Register(); err != nil {
		return nil, fmt.Errorf("register database VFS: %w", err)
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("no database to mount read-only: %w", err)
	}
	dsn := databaseURI(path) +
		"?vfs=" + compressvfs.Name + "&mode=ro&_pragma=query_only(1)" +
		"&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("cannot open database read-only: %w", err)
	}
	s := &Store{db: db, readOnly: true}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master`).Scan(&n); err != nil {
		db.Close()
		return nil, fmt.Errorf("read-only mount cannot read: %w", err)
	}
	var interactionColumns int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('conversations') WHERE name='kind'`).Scan(&interactionColumns); err != nil {
		db.Close()
		return nil, err
	}
	s.historicalInteractions = interactionColumns == 0
	s.unmarkedWords = true
	if !s.historicalInteractions {
		var since uint64
		err := db.QueryRow(lastMarkedTurn).Scan(&since)
		if err == nil {
			err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM conversations WHERE `+unmarkedSince+`)`, since).Scan(&s.unmarkedWords)
		}
		if err != nil {
			db.Close()
			return nil, err
		}
	}
	var sourceColumns int
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('turn_metrics') WHERE name='source'`).Scan(&sourceColumns); err != nil {
		db.Close()
		return nil, err
	}
	s.historicalTurnMetrics = sourceColumns == 0

	var markNew, markEarlier int
	if err := db.QueryRow(`SELECT COALESCE(SUM(name='unmetabolized'),0), COALESCE(SUM(name='private'),0) FROM pragma_table_info('experiences')`).Scan(&markNew, &markEarlier); err != nil {
		db.Close()
		return nil, err
	}
	switch {
	case markNew > 0:
	case markEarlier > 0:
		s.historicalExperienceMark = "private"
	default:
		s.historicalExperienceMark = "0"
	}
	if s.historicalInteractions {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('conversations') WHERE name='project_id'`).Scan(&n); err != nil {
			db.Close()
			return nil, err
		}
		s.historicalProject = n > 0
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name='turn_annotations' AND type='table'`).Scan(&n); err != nil {
			db.Close()
			return nil, err
		}
		s.historicalAnnotations = n > 0
	}
	return s, nil
}

func NewMemory() (*Store, error) {
	db, err := sql.Open("sqlite", "file::memory:?_pragma=foreign_keys(1)&_pragma=recursive_triggers(1)")
	if err != nil {
		return nil, fmt.Errorf("cannot open memory database: %w", err)
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.initSchema(); err != nil {
		db.Close()
		return nil, fmt.Errorf("memory schema init failed: %w", err)
	}
	if err := s.auditSchema(); err != nil {
		db.Close()
		return nil, fmt.Errorf("memory schema audit failed: %w", err)
	}
	if err := probeMemoryFunctions(db); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func sqliteDSN(path string) string {
	return databaseURI(path) +
		"?_pragma=foreign_keys(1)" +
		"&_pragma=busy_timeout(5000)" +

		"&_pragma=recursive_triggers(1)" +
		"&_pragma=journal_mode(WAL)" +

		"&_pragma=journal_size_limit(8388608)" +

		"&_pragma=fullfsync(1)"
}

func databaseURI(path string) string {
	escaped := strings.ReplaceAll(url.PathEscape(filepath.ToSlash(path)), "%2F", "/")
	if strings.HasPrefix(escaped, "//") {
		return "file://" + escaped
	}
	return "file:" + escaped
}

func (s *Store) initSchema() error {
	schemaBytes, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return fmt.Errorf("cannot read embedded schema: %w", err)
	}

	if _, err := s.w().Exec(string(schemaBytes)); err != nil {
		return fmt.Errorf("schema execution failed: %w", err)
	}

	return nil
}

func (s *Store) Close() error {

	if s.readOnly {
		return s.db.Close()
	}

	if conn, cerr := s.db.Conn(context.Background()); cerr != nil {
		logsink.Debug("store.end", "optimize on close skipped: no connection (%v)", cerr)
	} else {
		if _, err := conn.ExecContext(context.Background(), "PRAGMA analysis_limit=400"); err != nil {
			logsink.Debug("store.end", "optimize on close skipped: analysis_limit refused (%v)", err)
		} else if _, err := conn.ExecContext(context.Background(), "PRAGMA optimize"); err != nil {
			logsink.Debug("store.end", "optimize on close skipped: optimize refused (%v)", err)
		}
		conn.Close()
	}
	return s.db.Close()
}

func (s *Store) DB() *sql.DB {
	return s.db
}

func (s *Store) MaxLedgerSeq() (uint64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var seq uint64
	err := s.h().QueryRow("SELECT COALESCE(MAX(seq), 0) FROM ledger").Scan(&seq)
	return seq, err
}

func (s *Store) DroppedSuccessors() []SuccessorDrop {
	return append([]SuccessorDrop(nil), s.droppedAtOpen...)
}
