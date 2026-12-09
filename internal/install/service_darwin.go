//go:build darwin && !ios

package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/hostcap"
)

const Unit = "id.aiii.aii-os."

var agentDirRel = filepath.Join("Library", "LaunchAgents")

func Register(slot string) (started bool, notes []string, err error) {
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return false, []string{"cannot register a service here: " + cap.Reason}, nil
	}
	if err := OwnAccount(); err != nil {
		return false, nil, err
	}

	root, err := Root()
	if err != nil {
		return false, nil, err
	}
	home, err := operatorHome()
	if err != nil {
		return false, nil, err
	}
	dir := filepath.Join(root, slot)
	label := Unit + slot
	agentDir := filepath.Join(home, agentDirRel)
	if err := os.MkdirAll(agentDir, 0o755); err != nil {
		return false, nil, fmt.Errorf("create %s: %w", agentDir, err)
	}
	path := filepath.Join(agentDir, label+".plist")

	exe, err := os.Executable()
	if err != nil {
		return false, nil, fmt.Errorf("locate the running binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	if err := os.MkdirAll(filepath.Join(dir, "log"), 0o700); err != nil {
		return false, nil, fmt.Errorf("create %s: %w", filepath.Join(dir, "log"), err)
	}

	if published, err := atomicfile.WriteReplace(path, []byte(agentPlist(label, exe, dir)), 0o644); err != nil {
		if published {
			return false, nil, fmt.Errorf("write %s: published but not durable: %w", path, err)
		}
		return false, nil, fmt.Errorf("write %s: %w", path, err)
	}

	domain := "gui/" + strconv.Itoa(os.Getuid())
	if out, err := run("launchctl", "bootout", domain+"/"+label); err != nil && exitStatus(err) != launchctlNothingThere {
		return false, notes, fmt.Errorf("unload %s to replace it: %v: %s", label, err, out)
	}
	if out, err := run("launchctl", "bootstrap", domain, path); err != nil {
		return false, notes, fmt.Errorf("load %s: %v: %s", label, err, out)
	}
	notes = append(notes, "it will start again at login; macOS lists it under Settings → General → Login Items")
	return true, notes, nil
}

func Unregister(slot string) error {
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return fmt.Errorf("cannot unregister a service here: %s", cap.Reason)
	}
	if err := OwnAccount(); err != nil {
		return err
	}
	home, err := operatorHome()
	if err != nil {
		return err
	}
	label := Unit + slot
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if out, err := run("launchctl", "bootout", domain+"/"+label); err != nil && exitStatus(err) != launchctlNothingThere {
		return fmt.Errorf("unload %s: %v: %s", label, err, out)
	}
	if err := os.Remove(filepath.Join(home, agentDirRel, label+".plist")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove plist: %w", err)
	}
	return nil
}

func StartCommand(slot, dir string) string {
	return "aii register " + slot
}

func agentPlist(label, exe, dir string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + xmlText(label) + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + xmlText(exe) + `</string>
		<string>-dir</string>
		<string>` + xmlText(dir) + `</string>
	</array>
	<key>WorkingDirectory</key>
	<string>` + xmlText(dir) + `</string>
	<key>StandardErrorPath</key>
	<string>` + xmlText(filepath.Join(dir, "log", "stderr.log")) + `</string>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ProcessType</key>
	<string>` + agentProcessType + `</string>
</dict>
</plist>
`
}

const agentProcessType = "Interactive"

func Stop(slot string) error {
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return fmt.Errorf("cannot stop a service here: %s", cap.Reason)
	}
	if err := OwnAccount(); err != nil {
		return err
	}
	label := Unit + slot
	target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + label
	deadline := time.Now().Add(StopWait)
	if out, err := runWithin(deadline, "launchctl", "kill", "SIGTERM", target); err != nil {
		switch {
		case errors.Is(err, errNoAnswerInTime):
			return &StopError{Err: ErrStopUnknown, Seen: "launchctl kill did not answer within " + StopWait.String(), Cause: err}
		case exitStatus(err) == launchctlNothingThere:
			return ErrNotRunning
		}
		return fmt.Errorf("stop %s: %v: %s", label, err, strings.TrimSpace(out))
	}
	return awaitStopped("launchd", target, deadline, StopWait, func(deadline time.Time) (stopLook, error) {
		out, err := runWithin(deadline, "launchctl", "print", target)
		switch {
		case errors.Is(err, errNoAnswerInTime):
			return lookNeither, err
		case err != nil && exitStatus(err) == launchctlNoSuchService:
			return lookGone, nil
		case err != nil:
			return lookNeither, fmt.Errorf("ask launchd whether %s stopped: %v: %s", target, err, strings.TrimSpace(out))
		}
		return readLaunchd(out), nil
	})
}

var launchdLine = regexp.MustCompile(`(?m)^\t(state|pid) = (.*?)\s*$`)

func readLaunchd(out string) stopLook {
	var states, pids []string
	for _, m := range launchdLine.FindAllStringSubmatch(out, -1) {
		if m[1] == "state" {
			states = append(states, m[2])
		} else {
			pids = append(pids, m[2])
		}
	}
	if len(states) != 1 || len(pids) > 1 {
		return lookNeither
	}
	switch {
	case states[0] == "not running" && len(pids) == 0:
		return lookGone
	case states[0] == "running" && len(pids) == 1 && pids[0] != "" && strings.Trim(pids[0], "0123456789") == "":
		return lookRunning
	}
	return lookNeither
}

const launchctlNothingThere = 3

const launchctlNoSuchService = 113

func exitStatus(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}
