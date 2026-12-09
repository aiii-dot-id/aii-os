//go:build (darwin && !ios) || (linux && !android)

package install

import (
	"errors"
	"fmt"
	"time"
)

type stopLook int

const (
	lookNeither stopLook = iota
	lookRunning
	lookGone
)

func (l stopLook) said() string {
	switch l {
	case lookRunning:
		return "it running"
	case lookGone:
		return "it gone"
	}
	return "neither a process nor none"
}

func awaitStopped(manager, job string, deadline time.Time, wait time.Duration, look func(deadline time.Time) (stopLook, error)) error {
	start := deadline.Add(-wait)
	answered, last, lastAt := false, lookNeither, time.Duration(0)
	into := func() string { return lastAt.Round(10 * time.Millisecond).String() }
	for {
		got, err := look(deadline)
		switch {
		case errors.Is(err, errNoAnswerInTime):
			if !answered {
				return &StopError{Err: ErrStopUnknown, Asked: true, Seen: fmt.Sprintf("%s did not answer within %s", manager, wait), Cause: err}
			}
			return &StopError{Err: ErrStopUnknown, Asked: true, Cause: err,
				Seen: fmt.Sprintf("%s did not answer within %s; its last answer, %s into the wait, showed %s", manager, wait, into(), last.said())}
		case err != nil:
			return err
		case got == lookGone:
			return nil
		}
		answered, last, lastAt = true, got, time.Since(start)
		pause := 100 * time.Millisecond
		if left := time.Until(deadline); left < pause {
			pause = left
		}
		if pause > 0 {
			time.Sleep(pause)
		}
		if !time.Now().Before(deadline) {

			if last == lookRunning {
				return &StopError{Err: ErrStillRunning, Asked: true, Seen: fmt.Sprintf("%s showed a process for %s at its last look, %s into the %s wait", manager, job, into(), wait)}
			}
			return &StopError{Err: ErrStopUnknown, Asked: true, Seen: fmt.Sprintf("%s's last answer for %s, %s into the %s wait, showed %s", manager, job, into(), wait, last.said())}
		}
	}
}
