//go:build linux && !android

package main

import (
	"path/filepath"

	"github.com/aiii-dot-id/aii-os/internal/app"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

func checkSlotShell(dir string) error {
	cfg, err := app.ReadConfig(install.ConfigPathIn(dir))
	if err != nil {
		return err
	}
	disabled, err := cfg.Tools.ToolDisabled("shell")
	if err != nil {
		return err
	}
	if cfg.Tools.SandboxOff || disabled {
		return nil
	}
	cwd := cfg.Tools.CWD
	if !filepath.IsAbs(cwd) {
		cwd = filepath.Join(dir, cwd)
	}
	return tools.ProbeShellWall(cwd, tools.ShellWallSettings{Devices: cfg.Tools.ShellWallDevices, StartSeconds: cfg.Tools.WallStartSeconds})
}
