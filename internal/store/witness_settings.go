package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const witnessRequestBytesMaxKey = "witness.request_bytes_max"

func (s *Store) WitnessRequestBytesMax(def, min, max int64) (int64, bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var v string
	err := s.h().QueryRow(`SELECT value FROM runtime_meta WHERE key = ?`, witnessRequestBytesMaxKey).Scan(&v)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return def, false, nil
	case err != nil:
		return 0, false, err
	}
	n, perr := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if perr != nil || n < min || n > max {
		return 0, true, fmt.Errorf("%s is stored as %q, not a whole number of bytes from %d to %d", witnessRequestBytesMaxKey, v, min, max)
	}
	return n, true, nil
}

func (s *Store) SetWitnessRequestBytesMax(n, min, max int64) error {
	if n < min || n > max {
		return fmt.Errorf("%d bytes is outside %d to %d", n, min, max)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return setRuntimeMeta(s.w(), witnessRequestBytesMaxKey, strconv.FormatInt(n, 10))
}

func (s *Store) ClearWitnessRequestBytesMax() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.w().Exec(`DELETE FROM runtime_meta WHERE key = ?`, witnessRequestBytesMaxKey)
	return err
}
