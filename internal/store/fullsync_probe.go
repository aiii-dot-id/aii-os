package store

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

var fullSyncProbe = probeFullSync

type fullSyncRefused struct{ err error }

func (r *fullSyncRefused) Error() string { return "F_FULLFSYNC refused: " + r.err.Error() }
func (r *fullSyncRefused) Unwrap() error { return r.err }

func probeDir(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve the store's path: %w", err)
	}
	return filepath.Dir(resolved), nil
}

func sayIfFullSyncRefused(path string) {
	err := fullSyncProbe(path)
	var refused *fullSyncRefused
	switch {
	case err == nil:
	case errors.As(err, &refused):
		logsink.Warn("store.refusal", "the drive refused a full sync of a test file beside the store (%v)", refused.err)
	default:
		logsink.Warn("store.error", "could not test whether the drive beside the store takes a full sync (%v)", err)
	}
}
