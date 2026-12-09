//go:build unix && !android && !ios

package app

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// Deliver the real signal to a disposable process while the first founding
// request is still in flight. Only its normal Run and Shutdown can pass.
func TestDesktopRemembersStopDuringStartup(t *testing.T) {
	const childArg = "desktop-stop-child"
	if n := len(os.Args); n >= 3 && os.Args[n-2] == childArg {
		fmt.Printf("before Run: SIGINT ignored=%t, SIGTERM ignored=%t\n", signal.Ignored(syscall.SIGINT), signal.Ignored(syscall.SIGTERM))
		a, _ := newNetworkReturnApp(t, os.Args[n-1])
		ring5RetryFirst = 250 * time.Millisecond
		a.Run()
		select {
		case <-a.stopDone:
			if a.stopErr != nil {
				t.Fatal(a.stopErr)
			}
		default:
			t.Fatal("Run returned before shutdown finished")
		}
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		signal  os.Signal
		request int32
	}{
		{"early-term", syscall.SIGTERM, 1},
		{"early-int", syscall.SIGINT, 1},
		// Only the running setup dashboard schedules the founding retry.
		{"after-start-term", syscall.SIGTERM, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			reached, release := make(chan struct{}), make(chan struct{})
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/genesis/bundle" && requests.Add(1) == tc.request {
					close(reached)
					select {
					case <-release:
					case <-r.Context().Done():
					case <-ctx.Done():
					}
				}
				http.Error(w, "fixture offline", http.StatusServiceUnavailable)
			}))
			defer srv.Close()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestDesktopRemembersStopDuringStartup$", "--", childArg, srv.URL)
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"HOME=" + cmd.Dir, "TMPDIR=" + cmd.Dir, "GORACE=atexit_sleep_ms=0"}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			var exit error
			go func() { exit = cmd.Wait(); close(done) }()
			defer func() { cancel(); <-done }()
			select {
			case <-reached:
			case <-done:
				t.Fatalf("fixture exited before the startup boundary: %v\n%s", exit, output.Bytes())
			case <-ctx.Done():
				t.Fatalf("fixture did not reach request %d: %v", tc.request, ctx.Err())
			}
			if err := cmd.Process.Signal(tc.signal); err != nil {
				t.Fatal(err)
			}
			close(release)
			<-done
			completed := bytes.Contains(output.Bytes(), []byte("=== FIRSTBOOT ==="))
			if exit != nil || !completed {
				t.Fatalf("after %v at request %d: exit=%v, completed startup=%t\n%s", tc.signal, tc.request, exit, completed, output.Bytes())
			}
		})
	}
}
