package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func TestAPanicWhileTheStoreOpensLeavesNoDatabaseOpen(t *testing.T) {
	e1, h1 := chainedBeliefEvent(MirrorHead{}, "b1", "before panic")
	_, h2 := chainedBeliefEvent(h1, "b2", "after panic")
	sentinel := errors.New("store-open-panic-sentinel")
	dbPath := filepath.Join(t.TempDir(), "state.db")

	var handed *sql.DB
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_, _ = openSchemaWithOpener(t.Context(), dbPath, &h2, func(yield func(*ledger.Event) error) error {
			if err := yield(&e1); err != nil {
				return err
			}
			panic(sentinel)
		}, nil, true, func(p string) (*sql.DB, error) {
			db, err := sql.Open("sqlite", sqliteDSN(p))
			handed = db
			return db, err
		})
	}()
	if recovered != sentinel {
		t.Fatalf("the source's panic did not come through as it was: %v", recovered)
	}
	if handed == nil {
		t.Fatal("the opener was never called, so nothing was tested")
	}
	err := handed.PingContext(t.Context())
	if err == nil {
		_ = handed.Close()
		t.Fatal("the database the opener opened is still open after the panic")
	}
	if !strings.Contains(err.Error(), "database is closed") {
		t.Fatalf("the database answered, but not that it is closed: %v", err)
	}
}
