//go:build (darwin && !ios) || (linux && !android)

package install

import (
	"errors"
	"testing"
	"time"
)

// A STOP THAT COMES LATE IN THE WAIT IS SEEN. A first look
// that is slow and shows a process does not end the wait early: while time
// is left a look is begun, and the next one, which shows the job gone, is
// a stop. And a wait that ends on a process is still running, on an answer
// that shows neither is not known.
func TestAStopThatComesLateInTheWaitIsSeen(t *testing.T) {
	looks := 0
	wait := 2 * time.Second
	err := awaitStopped("stand-in", "job", time.Now().Add(wait), wait, func(time.Time) (stopLook, error) {
		looks++
		if looks == 1 {
			time.Sleep(800 * time.Millisecond)
			return lookRunning, nil
		}
		return lookGone, nil
	})
	if err != nil || looks != 2 {
		t.Fatalf("a stop seen after a slow first look: %v after %d looks, want nil after 2", err, looks)
	}
	for want, shown := range map[error]stopLook{ErrStillRunning: lookRunning, ErrStopUnknown: lookNeither} {
		wait := 300 * time.Millisecond
		err := awaitStopped("stand-in", "job", time.Now().Add(wait), wait, func(time.Time) (stopLook, error) { return shown, nil })
		if !errors.Is(err, want) {
			t.Errorf("a wait that ends on %v: %v, want %v", shown.said(), err, want)
		}
	}
}
