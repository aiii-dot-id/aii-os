package firewall

import (
	"path/filepath"
	"testing"
)

func TestPatternMatchesPathStreamAndBoundaryHelpers(t *testing.T) {
	// Verify Windows NTFS ADS stripping still catches config.json:stream while allowing tsconfig.json:stream.
	if !patternMatchesPath(canonical(streamFile(filepath.Join("/home", "config.json:secret"))), canonical("config.json")) {
		t.Fatal("expected streamFile(config.json:secret) to match config.json")
	}
	if patternMatchesPath(canonical(streamFile(filepath.Join("/home", "tsconfig.json:secret"))), canonical("config.json")) {
		t.Fatal("expected streamFile(tsconfig.json:secret) not to match config.json")
	}
}
