//go:build !windows

package tools

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

const shellDialect = "bash"

const shellRelayDescription = ""

func shellCommand(command, _ string, _ bool) (shellStart, error) {
	return shellStart{bin: "bash", argv: []string{"-c", command}}, nil
}

func shellEnv(sandbox string) []string {
	return []string{
		"PATH=" + shellPath(runtime.GOOS),
		"HOME=" + sandbox,
		"LANG=C.UTF-8",
	}
}

func shellPath(goos string) string {
	const system = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	if goos == "darwin" {
		return "/opt/homebrew/bin:/opt/homebrew/sbin:" + system
	}
	return system
}

func prepareTree(cmd *exec.Cmd, t *shellTree) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pgid: t.k.n}
}

type shellTree struct {
	left *leftJobs
	k    *keeper
}

func (t *shellTree) hold(left *leftJobs) error {
	k, err := left.start()
	if err != nil {
		return err
	}
	t.left, t.k = left, k
	return nil
}

func (t *shellTree) adopt(*exec.Cmd, bool) error { return nil }

func (t *shellTree) kill(*exec.Cmd) error { return t.left.cancel(t.k) }

func (t *shellTree) abandon() error { return t.left.abandon(t.k) }

func (t *shellTree) keep(killed bool) keepOutcome { return t.left.keep(t.k, killed) }

func (t *shellTree) close() {}

func normalizeShellOutput(b []byte) []byte { return b }

func invocationExempt(token string) bool {
	clean := filepath.Clean(token)
	return filepath.IsAbs(clean) && (strings.HasPrefix(clean, "/usr/") || strings.HasPrefix(clean, "/bin/") ||
		clean == "/usr" || clean == "/bin" || clean == "/lib" || clean == "/etc/alternatives" ||
		clean == "/dev/null" || clean == "/dev/zero" || clean == "/dev/stdin" || clean == "/dev/stdout" || clean == "/dev/stderr")
}
