package main

import (
	"fmt"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/install"
)

func restartCommands(ns *install.NotServingError, dir string) string {
	if !ns.NoProof {
		return ""
	}
	slot := filepath.Base(dir)
	return fmt.Sprintf(" with: aii stop %s, then aii register %s", slot, slot)
}
