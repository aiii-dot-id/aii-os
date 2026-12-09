package tools

import (
	"bufio"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type AccountHomeReach string

const (
	AccountHomeNarrow AccountHomeReach = "narrow"

	AccountHomeCovered AccountHomeReach = "covered"

	AccountHomeUnknown AccountHomeReach = "unknown"
)

var errAccountHomeUnavailable = errors.New("account home record unavailable")

const (
	shellAccountHomeCoveredLinuxSentence   = " Shell commands can write anywhere in the account's home; that includes files the account reads later, such as when a terminal opens outside the wall."
	shellAccountHomeCoveredMacSentence     = " With the home folder granted, shell commands can change files in it, including shell settings files."
	shellAccountHomeCoveredWindowsSentence = " With shell write access to this account's local home, commands can change files in its standard PowerShell profile and Startup locations."
	shellAccountHomeCoveredNeutralSentence = " Shell commands can write anywhere in the account's home, and the wall makes no promise about the account's own settings files."
	shellAccountHomeOffSentence            = " With the sandbox off, shell commands run with no operating-system wall and can write anywhere in the account's home directory."
	shellAccountHomeUnknownSentence        = " This host could not read the account's home directory, so whether the shell's writable area includes it is unknown."
)

var accountHomeDir = defaultAccountHomeDir

func AccountHomeDirForTest(fn func() (string, error)) func() {
	prev := accountHomeDir
	accountHomeDir = fn
	return func() { accountHomeDir = prev }
}

func accountHomeFromPasswd(r io.Reader, uid int) (string, error) {
	wantUID := strconv.Itoa(uid)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSuffix(sc.Text(), "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, ":")
		if len(fields) < 6 {
			continue
		}
		if fields[2] != wantUID {
			continue
		}
		home := fields[5]
		if home == "" {
			return "", errAccountHomeUnavailable
		}
		return home, nil
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", errAccountHomeUnavailable
}

func isWindowsRemotePath(path string) bool {
	if len(path) >= 8 && strings.EqualFold(path[:8], `\\?\UNC\`) {
		return true
	}
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
		return false
	}
	return strings.HasPrefix(path, `\\`) || strings.HasPrefix(path, `//`)
}

type windowsVolumeKind int

const (
	windowsVolumeUnknown windowsVolumeKind = iota
	windowsVolumeLocal
	windowsVolumeRemote
)

var windowsVolumeLocality = defaultWindowsVolumeLocality

func accountHomeWarningScopeFor(platformScope, rawHome, resolvedHome string) string {
	if platformScope != "windows" {
		return platformScope
	}
	if isWindowsRemotePath(rawHome) || isWindowsRemotePath(resolvedHome) {
		return "neutral"
	}
	if windowsVolumeLocality(rawHome) != windowsVolumeLocal || windowsVolumeLocality(resolvedHome) != windowsVolumeLocal {
		return "neutral"
	}
	return "windows"
}

func resolveAccountHome() (raw string, resolved string, ok bool) {
	home, err := accountHomeDir()
	if err != nil {
		return "", "", false
	}
	if home == "" || !filepath.IsAbs(home) {
		return "", "", false
	}
	return home, resolveForContainment(filepath.Clean(home)), true
}

func IsRecordedAccountHome(dir string) bool {
	if dir == "" {
		return false
	}
	home, err := accountHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return false
	}
	homeInfo, err := os.Stat(home)
	if err != nil || !homeInfo.IsDir() {
		return false
	}
	dirInfo, err := os.Stat(dir)
	if err != nil || !dirInfo.IsDir() {
		return false
	}
	return os.SameFile(dirInfo, homeInfo)
}

func (r *Registry) AccountHomeStateIn(safe bool) (off bool, reach AccountHomeReach, scope string) {
	if r == nil {
		return false, AccountHomeUnknown, AccountHomeWarningScope
	}
	if r.SandboxOffIn(safe) {
		return true, AccountHomeCovered, AccountHomeWarningScope
	}
	rawHome, home, ok := resolveAccountHome()
	if !ok {
		return false, AccountHomeUnknown, AccountHomeWarningScope
	}
	scope = accountHomeWarningScopeFor(AccountHomeWarningScope, rawHome, home)
	r.regMu.RLock()
	sandbox := r.sandbox
	extras := append([]string(nil), r.rootsInForceLocked(safe)...)
	r.regMu.RUnlock()

	if sandbox != "" && within(resolveForContainment(sandbox), home) {
		return false, AccountHomeCovered, scope
	}
	for _, root := range extras {
		if root != "" && within(resolveForContainment(root), home) {
			return false, AccountHomeCovered, scope
		}
	}
	return false, AccountHomeNarrow, scope
}

func (r *Registry) AccountHomeState() (off bool, reach AccountHomeReach, scope string) {
	if r == nil {
		return false, AccountHomeUnknown, AccountHomeWarningScope
	}
	return r.AccountHomeStateIn(r.inSafe())
}

func (r *Registry) AccountHomeReachIn(safe bool) AccountHomeReach {
	_, reach, _ := r.AccountHomeStateIn(safe)
	return reach
}

func (r *Registry) AccountHomeReach() AccountHomeReach {
	_, reach, _ := r.AccountHomeState()
	return reach
}

func shellAccountHomeSuffixFor(reach AccountHomeReach, sandboxOff bool, scope string) string {
	if sandboxOff {
		return shellAccountHomeOffSentence
	}
	switch reach {
	case AccountHomeCovered:
		switch scope {
		case "linux":
			return shellAccountHomeCoveredLinuxSentence
		case "darwin":
			return shellAccountHomeCoveredMacSentence
		case "windows":
			return shellAccountHomeCoveredWindowsSentence
		default:
			return shellAccountHomeCoveredNeutralSentence
		}
	case AccountHomeUnknown:
		return shellAccountHomeUnknownSentence
	default:
		return ""
	}
}
