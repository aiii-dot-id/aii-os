//go:build !linux && !(darwin && !ios) && !windows

package updates

import (
	"fmt"
	"os"
)

func osRunningImageMatchesTarget(tgt target) (bool, error) {
	if tgt.exe == "" {
		return false, fmt.Errorf("target executable path is empty")
	}
	exe, err := executablePath()
	if err != nil {
		return false, fmt.Errorf("locate running executable: %w", err)
	}
	selfInfo, err := os.Stat(exe)
	if err != nil {
		return false, fmt.Errorf("stat running executable %s: %w", exe, err)
	}
	tgtInfo, err := os.Stat(tgt.exe)
	if err != nil {
		return false, fmt.Errorf("stat target executable %s: %w", tgt.exe, err)
	}
	return os.SameFile(selfInfo, tgtInfo), nil
}
