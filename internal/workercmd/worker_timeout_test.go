package workercmd

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/bbb"
)

func runWorkerHelper(t *testing.T, outerTimeout time.Duration, workerArgs ...string) (string, error, error) {
	t.Helper()
	var stdinBuf bytes.Buffer
	if err := bbb.WriteFrame(&stdinBuf, []byte(`{}`), bbb.MaxControlFrameBytes); err != nil {
		t.Fatalf("encode request frame: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), outerTimeout)
	defer cancel()
	args := append([]string{"-test.run=^TestWorkerInvokeTimeoutRefusalNamesBound$", "--"}, workerArgs...)
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = append(os.Environ(), "AII_WORKERCMD_HELPER=1")
	cmd.Stdin = &stdinBuf
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	return stderr.String(), runErr, ctx.Err()
}

func TestWorkerInvokeTimeoutRefusalNamesBound(t *testing.T) {
	if os.Getenv("AII_WORKERCMD_HELPER") == "1" {
		sep := -1
		for i, a := range os.Args {
			if a == "--" {
				sep = i
				break
			}
		}
		if sep < 0 {
			os.Exit(99)
		}
		os.Exit(Run(os.Args[sep+1:]))
	}

	loopWasm := filepath.Join("..", "pluginworker", "testdata", "loop.wasm")
	if _, err := os.Stat(loopWasm); err != nil {
		t.Fatalf("loop.wasm fixture missing: %v", err)
	}

	t.Run("worker invoke timeout exits ExitInvocation and names bound on fatal line", func(t *testing.T) {
		stderr, err, ctxErr := runWorkerHelper(t, 10*time.Second, "-invoke-timeout=150ms", loopWasm)
		if ctxErr != nil {
			t.Fatalf("outer test watchdog fired (%v) before worker timeout; stderr=%s", ctxErr, stderr)
		}
		if err == nil {
			t.Fatalf("worker exited 0 on infinite loop; stderr=%s", stderr)
		}
		var fatalLine string
		for _, line := range strings.Split(stderr, "\n") {
			if strings.Contains(line, "aii-plugin-worker: event=fatal stage=invoke") {
				fatalLine = line
				break
			}
		}
		if fatalLine == "" {
			t.Fatalf("stderr missing fatal invoke line: %s", stderr)
		}
		if !strings.Contains(fatalLine, "150ms") || !strings.Contains(fatalLine, "bound") {
			t.Fatalf("worker fatal invoke line %q must name the invocation bound (150ms)", fatalLine)
		}
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != bbb.ExitInvocation {
			t.Fatalf("exit = %v, want ExitInvocation (%d); stderr=%s", err, bbb.ExitInvocation, stderr)
		}
	})

	t.Run("outer watchdog expiry is detected independently of worker timeout exit", func(t *testing.T) {
		stderr, err, ctxErr := runWorkerHelper(t, 120*time.Millisecond, "-invoke-timeout=10s", loopWasm)
		if !errors.Is(ctxErr, context.DeadlineExceeded) {
			t.Fatalf("expected outer watchdog context.DeadlineExceeded, got ctxErr=%v runErr=%v stderr=%s", ctxErr, err, stderr)
		}
		if err == nil {
			t.Fatalf("watchdog-killed worker must not return nil error")
		}
		if strings.Contains(stderr, "event=fatal stage=invoke") {
			t.Fatalf("outer watchdog kill must not be mistaken for worker invoke timeout: %s", stderr)
		}
	})

	defaultMsg := invokeTimeoutRefusal(bbb.DefaultInvokeTimeout)
	for _, want := range []string{"90 s", "60 s", "30 s", "broker HTTP ceiling"} {
		if !strings.Contains(defaultMsg, want) {
			t.Fatalf("default invokeTimeoutRefusal = %q, missing %q", defaultMsg, want)
		}
	}
}
