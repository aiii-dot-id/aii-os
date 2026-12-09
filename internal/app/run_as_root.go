package app

import (
	"runtime"

	"github.com/aiii-dot-id/aii-os/internal/tools"
)

const (
	runAsRootNotice = "run_as_root"
	runAsRootSaid   = "Running as root is your choice, some protections are reduced. Run with an ordinary account to restore them."
)

var runsAsRoot = tools.ShellAccountRoot

func (a *App) remindRunAsRoot() {
	if runtime.GOOS != "linux" || !runsAsRoot() {
		return
	}
	if _, safe := a.SafeMode(); safe {
		return
	}
	a.noticeOperator(runAsRootNotice, runAsRootSaid)
}
