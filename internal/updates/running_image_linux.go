//go:build linux || android

package updates

import (
	"fmt"
	"os"
)

func osRunningImageMatchesTarget(tgt target) (bool, error) {
	if tgt.exe == "" {
		return false, fmt.Errorf("target executable path is empty")
	}
	selfInfo, err := os.Stat("/proc/self/exe")
	if err != nil {
		return false, fmt.Errorf("stat /proc/self/exe: %w", err)
	}
	tgtInfo, err := os.Stat(tgt.exe)
	if err != nil {
		return false, fmt.Errorf("stat target executable %s: %w", tgt.exe, err)
	}
	return os.SameFile(selfInfo, tgtInfo), nil
}
