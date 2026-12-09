//go:build (darwin && !ios) || (linux && !android)

package install

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/hostcap"
)

func run(name string, args ...string) (string, error) {
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return "", fmt.Errorf("subprocesses unavailable: %s", cap.Reason)
	}
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

var errNoAnswerInTime = errors.New("did not answer in time")

func runWithin(deadline time.Time, name string, args ...string) (string, error) {
	if cap := hostcap.Can(hostcap.Subprocess); !cap.Available {
		return "", fmt.Errorf("subprocesses unavailable: %s", cap.Reason)
	}
	ctx, cancel := context.WithDeadline(context.Background(), deadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 200 * time.Millisecond
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), errNoAnswerInTime
	}
	return string(out), err
}
