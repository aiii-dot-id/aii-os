package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store/compressvfs"
)

var ErrNotAtBoundary = errors.New("the projection mirror is not at the captured boundary")

type ScratchWriteError struct {
	Path string
	Err  error
}

func (e *ScratchWriteError) Error() string {
	return fmt.Sprintf("scratch write %s: %v", e.Path, e.Err)
}

func (e *ScratchWriteError) Unwrap() error { return e.Err }

type scratchSeamsKey struct{}

type ScratchSeams struct {
	MkdirAll            func(path string, perm os.FileMode) error
	CreateTemp          func(dir, pattern string) (*os.File, error)
	OpenDest            func(name string, flag int, perm os.FileMode) (*os.File, error)
	WriteDest           func(f *os.File, p []byte) (int, error)
	SyncDest            func(f *os.File) error
	CloseDest           func(f *os.File) error
	OpenSrc             func(name string) (*os.File, error)
	ReadSrc             func(f *os.File, p []byte) (int, error)
	CloseSrc            func(f *os.File) error
	BeforeRemoveScratch func(dir string)
}

func WithScratchSeams(ctx context.Context, s ScratchSeams) context.Context {
	return context.WithValue(ctx, scratchSeamsKey{}, s)
}

func scratchSeamsFrom(ctx context.Context) ScratchSeams {
	if ctx != nil {
		if s, ok := ctx.Value(scratchSeamsKey{}).(ScratchSeams); ok {
			return s
		}
	}
	return ScratchSeams{}
}

func (s ScratchSeams) mkdirAll(path string, perm os.FileMode) error {
	if s.MkdirAll != nil {
		return s.MkdirAll(path, perm)
	}
	return os.MkdirAll(path, perm)
}

func (s ScratchSeams) createTemp(dir, pattern string) (*os.File, error) {
	if s.CreateTemp != nil {
		return s.CreateTemp(dir, pattern)
	}
	return os.CreateTemp(dir, pattern)
}

func (s ScratchSeams) openDest(name string, flag int, perm os.FileMode) (*os.File, error) {
	if s.OpenDest != nil {
		return s.OpenDest(name, flag, perm)
	}
	return os.OpenFile(name, flag, perm)
}

func (s ScratchSeams) writeDest(f *os.File, p []byte) (int, error) {
	if s.WriteDest != nil {
		return s.WriteDest(f, p)
	}
	return f.Write(p)
}

func (s ScratchSeams) syncDest(f *os.File) error {
	if s.SyncDest != nil {
		return s.SyncDest(f)
	}
	return f.Sync()
}

func (s ScratchSeams) closeDest(f *os.File) error {
	if s.CloseDest != nil {
		return s.CloseDest(f)
	}
	return f.Close()
}

func (s ScratchSeams) openSrc(name string) (*os.File, error) {
	if s.OpenSrc != nil {
		return s.OpenSrc(name)
	}
	return os.Open(name)
}

func (s ScratchSeams) readSrc(f *os.File, p []byte) (int, error) {
	if s.ReadSrc != nil {
		return s.ReadSrc(f, p)
	}
	return f.Read(p)
}

func (s ScratchSeams) closeSrc(f *os.File) error {
	if s.CloseSrc != nil {
		return s.CloseSrc(f)
	}
	return f.Close()
}

const backupStepPages = 1024

type Pin struct {
	conn *sql.Conn
	head MirrorHead
}

type MirrorHead struct {
	Seq  uint64
	Hash string
}

type RuntimeFacts struct {
	LifetimeTicks int64            `json:"lifetime_ticks"`
	LastTurnSeq   int64            `json:"last_turn_seq"`
	Ephemeral     map[string]int64 `json:"ephemeral_rows"`
}

func (f RuntimeFacts) Differs(other RuntimeFacts) string {
	return f.differs(other, nil)
}

type RestoredRuntimeFacts struct {
	RuntimeFacts
	Conversions map[string]RuntimeConversion `json:"-"`
}

func (f RuntimeFacts) DiffersAfterRestore(other RestoredRuntimeFacts) string {
	return f.differs(other.RuntimeFacts, other.Conversions)
}

func (f RuntimeFacts) differs(other RuntimeFacts, changes map[string]RuntimeConversion) string {
	if f.LifetimeTicks != other.LifetimeTicks {
		return fmt.Sprintf("lifetime_ticks %d, want %d", other.LifetimeTicks, f.LifetimeTicks)
	}
	if f.LastTurnSeq != other.LastTurnSeq {
		return fmt.Sprintf("last_turn_seq %d, want %d", other.LastTurnSeq, f.LastTurnSeq)
	}
	names := map[string]bool{}
	for name := range f.Ephemeral {
		names[name] = true
	}
	for name := range other.Ephemeral {
		names[name] = true
	}
	for name, change := range changes {
		if change.Before != f.Ephemeral[name] || change.After != other.Ephemeral[name] || change.Reason == "" {
			return fmt.Sprintf("%s conversion does not match captured and restored counts", name)
		}
	}
	for _, name := range sortedKeys(names) {
		if _, converted := changes[name]; !converted && f.Ephemeral[name] != other.Ephemeral[name] {
			return fmt.Sprintf("%s holds %d rows, want %d", name, other.Ephemeral[name], f.Ephemeral[name])
		}
	}
	return ""
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Store) UncompressedSizeBytes() (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var pageCount, pageSize int64
	if err := s.db.QueryRow(`PRAGMA page_count`).Scan(&pageCount); err != nil {
		return 0, fmt.Errorf("query database page_count: %w", err)
	}
	if err := s.db.QueryRow(`PRAGMA page_size`).Scan(&pageSize); err != nil {
		return 0, fmt.Errorf("query database page_size: %w", err)
	}
	if pageCount < 0 || pageSize <= 0 {
		return 0, fmt.Errorf("invalid database page geometry: count=%d size=%d", pageCount, pageSize)
	}
	return pageCount * pageSize, nil
}

func (s *Store) PinAt(ctx context.Context, seq uint64, hash string) (*Pin, error) {
	if s.readOnly {
		return nil, fmt.Errorf("pin: a read-only mount is not a state to capture")
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("pin: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		conn.Close()
		return nil, fmt.Errorf("pin: begin: %w", err)
	}
	p := &Pin{conn: conn}
	head, err := readMirrorHead(ctx, conn)
	if err != nil {
		p.Release()
		return nil, fmt.Errorf("pin: %w", err)
	}

	if head.Hash != hash {
		p.Release()
		return nil, fmt.Errorf("%w: mirror at record %d (%s), record captured at %d (%s)",
			ErrNotAtBoundary, head.Seq, shortHash(head.Hash), seq, shortHash(hash))
	}
	p.head = head
	return p, nil
}

func (p *Pin) Head() MirrorHead { return p.head }

func (p *Pin) Facts(ctx context.Context) (RuntimeFacts, error) {
	return readRuntimeFacts(ctx, p.conn)
}

func (p *Pin) BackupTo(ctx context.Context, dst string) (retErr error) {
	if err := checkNoDatabaseSidecars(dst); err != nil {
		return err
	}

	reserved, err := os.OpenFile(dst, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("backup destination: %w", err)
	}
	defer func() {
		if retErr != nil {
			removeDatabaseFiles(dst)
		}
	}()
	if err := reserved.Close(); err != nil {
		return err
	}
	return backupConnection(ctx, p.conn, databaseURI(dst))
}

func checkNoDatabaseSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); err == nil {
			return fmt.Errorf("destination has an existing SQLite sidecar: %s", path+suffix)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func backupConnection(ctx context.Context, conn *sql.Conn, destinationURI string) error {
	return conn.Raw(func(dc any) error {
		src, ok := dc.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		})
		if !ok {
			return fmt.Errorf("backup: the driver connection offers no online backup")
		}
		b, err := src.NewBackup(destinationURI)
		if err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		for {
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("backup: %w", errors.Join(err, b.Finish()))
			}
			more, err := b.Step(backupStepPages)
			if err != nil {
				return fmt.Errorf("backup: %w", errors.Join(err, b.Finish()))
			}
			if !more {
				break
			}
		}
		if err := b.Finish(); err != nil {
			return fmt.Errorf("backup: %w", err)
		}
		return nil
	})
}

func (p *Pin) Release() {
	if p == nil || p.conn == nil {
		return
	}

	p.conn.ExecContext(context.Background(), "ROLLBACK")
	p.conn.Close()
	p.conn = nil
}

func InspectCopy(ctx context.Context, path, scratchDir string) (MirrorHead, RuntimeFacts, error) {
	if err := compressvfs.Register(); err != nil {
		return MirrorHead{}, RuntimeFacts{}, fmt.Errorf("inspect: %w", err)
	}
	if _, err := os.Stat(path); err != nil {
		return MirrorHead{}, RuntimeFacts{}, fmt.Errorf("inspect: %w", err)
	}

	if err := checkNoDatabaseSidecars(path); err != nil {
		return MirrorHead{}, RuntimeFacts{}, fmt.Errorf("inspect requires a standalone image: %w", err)
	}
	if err := integrityOnScratchCopy(ctx, path, scratchDir); err != nil {
		return MirrorHead{}, RuntimeFacts{}, err
	}
	db, err := sql.Open("sqlite", databaseURI(path)+"?vfs="+compressvfs.Name+"&mode=ro&immutable=1&_pragma=query_only(1)")
	if err != nil {
		return MirrorHead{}, RuntimeFacts{}, fmt.Errorf("inspect: %w", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := pragmaClean(ctx, db, "foreign_key_check", ""); err != nil {
		return MirrorHead{}, RuntimeFacts{}, err
	}
	head, err := readMirrorHead(ctx, db)
	if err != nil {
		return MirrorHead{}, RuntimeFacts{}, fmt.Errorf("inspect: %w", err)
	}
	facts, err := readRuntimeFacts(ctx, db)
	if err != nil {
		return MirrorHead{}, RuntimeFacts{}, fmt.Errorf("inspect: %w", err)
	}
	return head, facts, nil
}

func integrityOnScratchCopy(ctx context.Context, path, scratchDir string) (retErr error) {

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("integrity check: %w", err)
	}
	seams := scratchSeamsFrom(ctx)
	_, statErr := os.Stat(scratchDir)
	made := errors.Is(statErr, os.ErrNotExist)
	if err := seams.mkdirAll(scratchDir, 0o700); err != nil {
		return fmt.Errorf("integrity check: scratch folder: %w", &ScratchWriteError{Path: scratchDir, Err: err})
	}
	if made {
		defer func() {
			if err := os.Remove(scratchDir); err != nil && !errors.Is(err, os.ErrNotExist) {
				retErr = errors.Join(retErr, fmt.Errorf("integrity check: scratch folder not removed: %w", err))
			}
		}()
	}
	out, err := seams.createTemp(scratchDir, ".integrity-*.db")
	if err != nil {
		return fmt.Errorf("integrity check: scratch copy: %w", &ScratchWriteError{Path: scratchDir, Err: err})
	}
	copyPath := out.Name()
	defer func() {
		for _, p := range []string{copyPath + "-wal", copyPath + "-shm", copyPath + "-journal", copyPath} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				retErr = errors.Join(retErr, fmt.Errorf("integrity check: scratch copy not removed: %w", err))
			}
		}
	}()
	in, err := seams.openSrc(path)
	if err != nil {
		var closeErr error
		if cerr := seams.closeDest(out); cerr != nil {
			closeErr = &ScratchWriteError{Path: copyPath, Err: cerr}
		}
		return errors.Join(fmt.Errorf("integrity check: %w", err), closeErr)
	}

	copyErr := copyToScratch(ctx, copyPath, out, in, seams)
	inCloseErr := seams.closeSrc(in)
	var outCloseErr error
	if cerr := seams.closeDest(out); cerr != nil {
		outCloseErr = &ScratchWriteError{Path: copyPath, Err: cerr}
	}
	if err := errors.Join(copyErr, inCloseErr, outCloseErr); err != nil {
		return fmt.Errorf("integrity check: scratch copy: %w", err)
	}
	db, err := sql.Open("sqlite", databaseURI(copyPath)+"?vfs="+compressvfs.Name+"&mode=rw&_pragma=query_only(1)")
	if err != nil {
		return fmt.Errorf("integrity check: %w", err)
	}
	db.SetMaxOpenConns(1)
	return errors.Join(pragmaClean(ctx, db, "integrity_check", "ok"), db.Close())
}

func copyToScratch(ctx context.Context, dstPath string, dst, src *os.File, seams ScratchSeams) error {
	buf := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rerr := seams.readSrc(src, buf)
		if n > 0 {
			p := buf[:n]
			for len(p) > 0 {
				nw, werr := seams.writeDest(dst, p)
				if nw > 0 {
					p = p[nw:]
				}
				if werr != nil {
					return &ScratchWriteError{Path: dstPath, Err: werr}
				}
				if nw == 0 {
					return &ScratchWriteError{Path: dstPath, Err: io.ErrShortWrite}
				}
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return rerr
		}
	}
}

func pragmaClean(ctx context.Context, db *sql.DB, pragma, clean string) error {
	rows, err := db.QueryContext(ctx, "PRAGMA "+pragma)
	if err != nil {
		return fmt.Errorf("%s: %w", pragma, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return fmt.Errorf("%s: %w", pragma, err)
	}
	var problems []string
	for rows.Next() {
		cells := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range cells {
			ptrs[i] = &cells[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("%s scan: %w", pragma, err)
		}
		line := strings.TrimSpace(fmt.Sprint(cells...))
		if clean != "" && len(cells) == 1 && fmt.Sprint(cells[0]) == clean {
			continue
		}
		if len(problems) < 5 {
			problems = append(problems, line)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%s: %w", pragma, err)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s reports damage in the copy: %s", pragma, strings.Join(problems, "; "))
	}
	return nil
}

func readMirrorHead(ctx context.Context, q queryer) (MirrorHead, error) {
	var (
		evt  ledger.Event
		typ  string
		ring sql.NullInt64
	)
	err := q.QueryRowContext(ctx,
		`SELECT seq, prev, ts, type, ring, content FROM ledger ORDER BY seq DESC LIMIT 1`,
	).Scan(&evt.Seq, &evt.Prev, &evt.Timestamp, &typ, &ring, &evt.Content)
	if errors.Is(err, sql.ErrNoRows) {
		return MirrorHead{}, nil
	}
	if err != nil {
		return MirrorHead{}, fmt.Errorf("read the mirror head: %w", err)
	}
	if !ring.Valid {
		return MirrorHead{}, fmt.Errorf("mirror record %d carries no ring — its entry hash cannot be recomputed", evt.Seq)
	}
	evt.Type, evt.Ring = ledger.EventType(typ), int(ring.Int64)
	return MirrorHead{Seq: evt.Seq, Hash: evt.EntryHash()}, nil
}

func CheckAcknowledgedPrefix(path string, through uint64) (retErr error) {
	s, err := OpenReadOnly(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &MirrorReadError{Cause: err}
	}
	defer func() { retErr = errors.Join(retErr, s.Close()) }()
	raw, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return err
	}
	seq, err := s.acknowledgedSequence(string(raw))
	if err != nil {
		return err
	}
	if seq > through {
		return &MirrorAheadError{Mirror: seq, Record: through}
	}
	return nil
}

func (s *Store) acknowledgedSequence(target string) (uint64, error) {
	shape, err := s.liveShape("ledger")
	if err != nil {
		return 0, &MirrorReadError{Cause: err}
	}
	if len(shape) == 0 {
		return 0, nil
	}
	column := "seq"
	if _, exists := shape[column]; !exists {
		column = declaredRenames(target)["ledger"]["seq"]
	}
	if _, exists := shape[column]; column == "" || !exists {
		return 0, &MirrorReadError{Cause: fmt.Errorf("ledger has no declared readable sequence column")}
	}
	quoted := quoteIdentifier(column)

	rowidAlias := false
	if shape[column].Type == "INTEGER" && shape[column].PK == 1 {
		if err := s.h().QueryRow(`SELECT NOT EXISTS(SELECT 1 FROM pragma_index_list('ledger') WHERE origin='pk')
			AND EXISTS(SELECT 1 FROM pragma_table_list WHERE schema='main' AND name='ledger' COLLATE NOCASE AND type='table' AND wr=0)`).Scan(&rowidAlias); err != nil {
			return 0, &MirrorReadError{Cause: err}
		}
	}
	if !rowidAlias {
		var invalid bool
		if err := s.h().QueryRow("SELECT EXISTS(SELECT 1 FROM ledger WHERE typeof(" + quoted + ") != 'integer')").Scan(&invalid); err != nil {
			return 0, &MirrorReadError{Cause: err}
		}
		if invalid {
			return 0, &MirrorReadError{Cause: fmt.Errorf("ledger acknowledgment column %s contains non-integer values", column)}
		}
	}
	var seq uint64
	if err := s.h().QueryRow("SELECT COALESCE(MAX(" + quoted + "),0) FROM ledger").Scan(&seq); err != nil {
		return 0, &MirrorReadError{Cause: err}
	}
	return seq, nil
}

func readRuntimeFacts(ctx context.Context, q queryer) (RuntimeFacts, error) {
	f := RuntimeFacts{Ephemeral: map[string]int64{}}
	err := q.QueryRowContext(ctx,
		`SELECT lifetime_ticks FROM identity_lifetime WHERE singleton_id = 'current'`).Scan(&f.LifetimeTicks)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return f, fmt.Errorf("read the lived clock: %w", err)
	}
	if err := q.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(turn_seq), 0) FROM conversations`).Scan(&f.LastTurnSeq); err != nil {
		return f, fmt.Errorf("read the last turn: %w", err)
	}
	for _, name := range append(EphemeralTables(), historicalCommunicationTables()...) {
		var n int64
		var exists bool
		if err := q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=? COLLATE NOCASE)", name).Scan(&exists); err != nil {
			return f, fmt.Errorf("inspect source catalog for %s: %w", name, err)
		}
		if !exists {
			f.Ephemeral[name] = 0
			continue
		}
		if err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+name).Scan(&n); err != nil {
			return f, fmt.Errorf("count %s: %w", name, err)
		}
		f.Ephemeral[name] = n
	}
	return f, nil
}

func removeDatabaseFiles(path string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		os.Remove(path + suffix)
	}
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func ProveRestore(ctx context.Context, dbCopy, ledgerCopy, scratchDir string, verified MirrorHead) (_ MirrorHead, _ RestoredRuntimeFacts, retErr error) {
	if err := ctx.Err(); err != nil {
		return MirrorHead{}, RestoredRuntimeFacts{}, fmt.Errorf("restore proof: %w", err)
	}
	seams := scratchSeamsFrom(ctx)
	if err := seams.mkdirAll(scratchDir, 0o700); err != nil {
		return MirrorHead{}, RestoredRuntimeFacts{}, fmt.Errorf("restore proof: %w", &ScratchWriteError{Path: scratchDir, Err: err})
	}
	defer func() {
		if seams.BeforeRemoveScratch != nil {
			seams.BeforeRemoveScratch(scratchDir)
		}
		if err := os.RemoveAll(scratchDir); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("restore proof: scratch not removed: %w", err))
		}
	}()
	scratch := filepath.Join(scratchDir, "aii.db")
	if err := copyFileSyncedContext(ctx, dbCopy, scratch); err != nil {
		return MirrorHead{}, RestoredRuntimeFacts{}, fmt.Errorf("restore proof: %w", err)
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		if err := copyFileSyncedContext(ctx, dbCopy+suffix, scratch+suffix); err != nil {
			var swe *ScratchWriteError
			if errors.As(err, &swe) || !errors.Is(err, os.ErrNotExist) {
				return MirrorHead{}, RestoredRuntimeFacts{}, fmt.Errorf("restore proof: copy recovery file %s: %w", suffix, err)
			}
		}
	}
	st, err := OpenAndReplay(ctx, scratch, verified, func(yield func(*ledger.Event) error) error { return ledger.Stream(ledgerCopy, yield) })
	if err != nil {
		return MirrorHead{}, RestoredRuntimeFacts{}, fmt.Errorf("restore proof: the database copy does not open as the runtime opens it: %w", err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("restore proof: close: %w", err))
		}
	}()
	head, err := readMirrorHead(ctx, st.db)
	if err != nil {
		return MirrorHead{}, RestoredRuntimeFacts{}, fmt.Errorf("restore proof: %w", err)
	}
	facts, err := readRuntimeFacts(ctx, st.db)
	if err != nil {
		return MirrorHead{}, RestoredRuntimeFacts{}, fmt.Errorf("restore proof: %w", err)
	}
	return head, RestoredRuntimeFacts{RuntimeFacts: facts, Conversions: st.schemaConversions}, nil
}

func copyFileSynced(src, dst string) error {
	return copyFileSyncedContext(context.Background(), src, dst)
}

func copyFileSyncedContext(ctx context.Context, src, dst string) error {
	seams := scratchSeamsFrom(ctx)
	in, err := seams.openSrc(src)
	if err != nil {
		return err
	}
	out, err := seams.openDest(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errors.Join(&ScratchWriteError{Path: dst, Err: err}, seams.closeSrc(in))
	}
	copyErr := copyToScratch(ctx, dst, out, in, seams)
	inCloseErr := seams.closeSrc(in)
	if copyErr != nil || inCloseErr != nil {
		var outCloseErr error
		if cerr := seams.closeDest(out); cerr != nil {
			outCloseErr = &ScratchWriteError{Path: dst, Err: cerr}
		}
		return errors.Join(copyErr, inCloseErr, outCloseErr)
	}
	if err := seams.syncDest(out); err != nil {
		var outCloseErr error
		if cerr := seams.closeDest(out); cerr != nil {
			outCloseErr = &ScratchWriteError{Path: dst, Err: cerr}
		}
		return errors.Join(&ScratchWriteError{Path: dst, Err: err}, outCloseErr)
	}
	if err := seams.closeDest(out); err != nil {
		return &ScratchWriteError{Path: dst, Err: err}
	}
	return nil
}
