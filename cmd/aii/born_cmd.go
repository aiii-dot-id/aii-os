package main

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/install"
)

func slotBorn(dir string) install.Birth {
	cfg, err := app.ReadConfig(install.ConfigPathIn(dir))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return install.BornAt(dir, install.ResolveLedgerPath(dir, ""))
	case err != nil:
		return install.Birth{State: install.CouldNotTell, Why: fmt.Sprintf("its config could not be read (%v)", err)}
	}
	return install.BornAt(dir, install.ResolveLedgerPath(dir, cfg.Identity.LedgerPath))
}
