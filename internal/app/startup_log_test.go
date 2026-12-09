package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

func startupLinesForCategory(lines []string, cat string) []string {
	needle := " " + cat + ": "
	var out []string
	for _, line := range lines {
		if strings.Contains(line, needle) {
			out = append(out, line)
		}
	}
	return out
}

// H11-sev-ops-08 (D502.5, codex 075002Z, D504.5): real App boot control
// capturing operator-log lines strictly between entry and return of
// openForStartup (internal/app/seams.go), plus a mid-replay marker control
// proving the capture sees lines emitted inside the startup replay window.
func TestBootOpenForStartupEmitsStartAndEndThroughAppSeam(t *testing.T) {
	run := func(t *testing.T, injectMarker bool) {
		dir, keyPath, ledgerPath, dbPath := recordedBy(t, "StartupLog", func(lg *ledger.Ledger, kp *crypto.KeyPair) error {
			if _, err := lg.Append(ledger.EventBeliefUpsert, 3, map[string]any{
				"id": "b_boot_1", "statement": "startup log control one", "ring": 3, "confidence": 0.8,
			}, kp); err != nil {
				return err
			}
			_, err := lg.Append(ledger.EventBeliefUpsert, 3, map[string]any{
				"id": "b_boot_2", "statement": "startup log control two", "ring": 3, "confidence": 0.9,
			}, kp)
			return err
		})

		logs := logsink.CaptureForTest(t)

		var captured []string
		var capturedSeq uint64
		var openCalls int
		var inOpen bool

		prevOpen := openForStartup
		t.Cleanup(func() { openForStartup = prevOpen })
		openForStartup = func(ctx context.Context, path string, head store.MirrorHead, replay store.EventSource) (*store.Store, error) {
			openCalls++
			capturedSeq = head.Seq
			logs.Reset()
			inOpen = true
			st, err := prevOpen(ctx, path, head, replay)
			inOpen = false
			captured = append([]string(nil), logs.Lines()...)
			return st, err
		}

		if injectMarker {
			prevStream := recordStream
			t.Cleanup(func() { recordStream = prevStream })
			recordStream = func(path string, yield func(*ledger.Event) error) error {
				emitted := false
				return prevStream(path, func(evt *ledger.Event) error {
					if err := yield(evt); err != nil {
						return err
					}
					if inOpen && !emitted && evt.Seq == 1 {
						emitted = true
						logsink.Info("store.decision", "ops08-boot-mid-replay-marker")
					}
					return nil
				})
			}
		}

		a := New(safebootConfig(t, dir, "StartupLog", keyPath, ledgerPath, dbPath))
		if err := startLiveForTest(a); err != nil {
			stopApp(t, a)
			t.Fatalf("startLiveForTest: %v", err)
		}
		defer stopApp(t, a)
		if reason, safe := a.SafeMode(); safe {
			t.Fatalf("expected live boot, entered SAFE: %s", reason)
		}
		if openCalls != 1 {
			t.Fatalf("expected 1 openForStartup call during boot, got %d", openCalls)
		}

		idxMarker := -1
		if injectMarker {
			for i, line := range captured {
				if strings.Contains(line, "ops08-boot-mid-replay-marker") {
					idxMarker = i
					break
				}
			}
			if idxMarker < 0 {
				t.Fatalf("capture did not observe injected mid-replay marker inside openForStartup (total lines=%d):\n%s",
					len(captured), strings.Join(captured, "\n"))
			}
		}

		starts := startupLinesForCategory(captured, "store.start")
		ends := startupLinesForCategory(captured, "store.end")
		if len(starts) != 1 || len(ends) != 1 {
			t.Fatalf("openForStartup captured %d total line(s) (store.start=%d, store.end=%d, markerIdx=%d, headSeq=%d):\n%s",
				len(captured), len(starts), len(ends), idxMarker, capturedSeq, strings.Join(captured, "\n"))
		}

		idxStart, idxEnd := -1, -1
		for i, line := range captured {
			if idxStart < 0 && strings.Contains(line, " store.start: ") {
				idxStart = i
			}
			if idxEnd < 0 && strings.Contains(line, " store.end: ") {
				idxEnd = i
			}
		}
		if idxStart < 0 || idxEnd < 0 || idxStart >= idxEnd {
			t.Fatalf("store.start (%d) must precede store.end (%d):\n%s", idxStart, idxEnd, strings.Join(captured, "\n"))
		}
		if injectMarker && !(idxStart < idxMarker && idxMarker < idxEnd) {
			t.Fatalf("expected store.start (%d) < marker (%d) < store.end (%d):\n%s",
				idxStart, idxMarker, idxEnd, strings.Join(captured, "\n"))
		}
		if want := fmt.Sprintf("(head seq %d)", capturedSeq); !strings.Contains(starts[0], want) {
			t.Fatalf("store.start missing %q: %s", want, starts[0])
		}
		if want := fmt.Sprintf("store open complete: %d record(s) applied in ", capturedSeq); !strings.Contains(ends[0], want) {
			t.Fatalf("store.end missing %q: %s", want, ends[0])
		}
	}

	t.Run("ordinary_boot_zero_line_control", func(t *testing.T) { run(t, false) })
	t.Run("mid_replay_marker_control", func(t *testing.T) { run(t, true) })
}
