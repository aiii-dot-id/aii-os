package store

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestAReadOnlyQuickCheckIsTypedIncomplete(t *testing.T) {
	path := filepath.Join(t.TempDir(), "aii.db")
	s, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.QuickCheck(); !errors.Is(err, ErrIncompleteCheck) {
		t.Fatalf("read-only QuickCheck: %v, want ErrIncompleteCheck", err)
	}
}
