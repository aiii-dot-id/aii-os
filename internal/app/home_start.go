package app

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func HasIdentityEvidenceInDir(dir string) (bool, error) {
	cfgDir := filepath.Join(dir, install.ConfigDirName)
	if hit, err := isDanglingSymlink(cfgDir); hit || err != nil {
		return hit, err
	}
	cfgNew := filepath.Join(cfgDir, install.ConfigFileName)
	if install.UnderAFile(cfgNew) {
		return true, nil
	}
	for _, p := range []string{cfgNew, filepath.Join(dir, install.ConfigFileName)} {
		if hit, err := lstatPresent(p); hit || err != nil {
			return hit, err
		}
	}
	if hit, err := hasRollbackConfigEvidence(dir); hit || err != nil {
		return hit, err
	}

	def := defaultConfig()
	ledgerPath := filepath.Join(dir, def.Identity.LedgerPath)
	dataDir := filepath.Dir(ledgerPath)
	if hit, err := isDanglingSymlink(dataDir); hit || err != nil {
		return hit, err
	}
	if hit, err := isNonDirFile(dataDir); hit || err != nil {
		return hit, err
	}
	if artifact, err := ledger.RecordArtifact(ledgerPath); err != nil {
		return false, err
	} else if artifact != "" {
		return true, nil
	}
	if set, err := continuity.SetAsideIn(dataDir); err != nil {
		return false, err
	} else if set != "" {
		return true, nil
	}
	backupsDir := filepath.Join(dataDir, continuity.BackupsDirName)
	if hit, err := isDanglingSymlink(backupsDir); hit || err != nil {
		return hit, err
	}
	if backup, err := aBackupFile(backupsDir); err != nil {
		return false, err
	} else if backup != "" {
		return true, nil
	}
	if restoreArt, err := continuity.RestoreArtifactsIn(dataDir); err != nil {
		return false, err
	} else if restoreArt != "" {
		return true, nil
	}
	for _, p := range []string{
		filepath.Join(dir, def.Identity.DBPath),
		filepath.Join(dir, def.Identity.KeyPath),
	} {
		if hit, err := lstatPresent(p); hit || err != nil {
			return hit, err
		}
	}
	return false, nil
}

func lstatPresent(path string) (bool, error) {
	_, err := os.Lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return false, err
}

func isDanglingSymlink(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&fs.ModeSymlink == 0 {
		return false, nil
	}
	if _, statErr := os.Stat(path); statErr != nil {
		return true, nil
	}
	return false, nil
}

func isNonDirFile(path string) (bool, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !fi.IsDir(), nil
}
