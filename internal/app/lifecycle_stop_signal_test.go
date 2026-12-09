package app

import (
	"os"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestWaitForRunStopLogsReceivedSignalName(t *testing.T) {
	for _, tc := range []struct {
		name string
		sig  os.Signal
	}{
		{"sigterm", syscall.SIGTERM},
		{"sigint", syscall.SIGINT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := logsink.CaptureForTest(t)
			sigCh := make(chan os.Signal, 1)
			stopCh := make(chan struct{})
			restartCh := make(chan struct{})
			sigCh <- tc.sig

			got := waitForRunStop(sigCh, stopCh, restartCh)
			if got != tc.sig {
				t.Fatalf("waitForRunStop = %v, want %v", got, tc.sig)
			}
			want := "stop signal received: " + tc.sig.String()
			if !logs.Contains(want) {
				t.Fatalf("stop log missing %q:\n%s", want, logs.String())
			}
		})
	}

	t.Run("restart_does_not_claim_signal_and_preserves_stop_cause", func(t *testing.T) {
		logs := logsink.CaptureForTest(t)
		sigCh := make(chan os.Signal, 1)
		stopCh := make(chan struct{})
		restartCh := make(chan struct{})
		close(restartCh)

		if got := waitForRunStop(sigCh, stopCh, restartCh); got != nil {
			t.Fatalf("waitForRunStop on restart = %v, want nil", got)
		}
		if logs.Contains("stop signal received:") {
			t.Fatalf("restart must not log an OS signal:\n%s", logs.String())
		}
		a := New(defaultConfig())
		if c := a.stopCause(); c != conversation.RuntimeShuttingDown {
			t.Fatalf("stopCause before restart = %v, want RuntimeShuttingDown", c)
		}
		a.restarting.Store(true)
		if c := a.stopCause(); c != conversation.RuntimeRestarting {
			t.Fatalf("stopCause during restart = %v, want RuntimeRestarting", c)
		}
	})
}
