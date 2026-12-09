//go:build linux || android

package oswall

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var ErrNotInstalled = errors.New("bubblewrap is not installed")

func Program() (string, error) {
	path, err := exec.LookPath("bwrap")
	if err != nil {
		return "", ErrNotInstalled
	}
	return path, nil
}

const usernsSwitch = "/proc/sys/kernel/apparmor_restrict_unprivileged_userns"

func UsernsRestricted() bool {
	b, err := os.ReadFile(usernsSwitch)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(b)) == "1"
}

func UsernsDenial(observed string) bool {
	low := strings.ToLower(observed)
	if !strings.Contains(low, "operation not permitted") && !strings.Contains(low, "permission denied") {
		return false
	}
	for _, about := range []string{"loopback", "rtm_newaddr", "uid map", "uid_map", "gid map", "gid_map", "setgroups", "namespace", "unshare", "clone"} {
		if strings.Contains(low, about) {
			return true
		}
	}
	return false
}

func ProfileRemedy(refused string) string {
	exe, err := os.Executable()
	path := ""
	if err == nil && exe != "" {
		path = " " + strconv.Quote(exe)
	}
	return "The host refused to build the sandbox for " + refused + ". " +
		"Check the AppArmor profile for the running AII OS executable" + path +
		" and the denial in the kernel log. The Debian package ships its profile for /usr/bin/aii. " +
		"For a separate installation, an administrator must review the security policy for its actual executable path. " +
		"Retry the operation under the same user service after that review."
}

func StartWait(seconds int) time.Duration {
	switch {
	case seconds <= 0:
		seconds = DefaultStartSeconds
	case seconds > MaxStartSeconds:
		seconds = MaxStartSeconds
	}
	return time.Duration(seconds) * time.Second
}
