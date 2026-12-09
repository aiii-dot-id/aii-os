//go:build windows

package machine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"golang.org/x/sys/windows"

	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

const RelaunchesService = true

type stopChannel struct {
	h   windows.Handle
	dir string
}

func openStop(dir string) (stopChannel, error) {
	var causes []error
	for _, name := range install.StopChannelNames(dir) {
		n, err := windows.UTF16PtrFromString(name)
		if err != nil {
			causes = append(causes, fmt.Errorf("%s: %w", name, err))
			continue
		}
		h, err := windows.CreateEvent(nil, 1, 0, n)
		if err != nil && err != windows.ERROR_ALREADY_EXISTS {
			causes = append(causes, fmt.Errorf("%s: %w", name, err))
			continue
		}
		return stopChannel{h: h, dir: dir}, nil
	}
	return stopChannel{}, fmt.Errorf("no stop channel could be opened for %s, so nothing could ask this service to stop and unregistering would not reach it: %w", dir, errors.Join(causes...))
}

func (c stopChannel) watch(ctx context.Context, wg *sync.WaitGroup) <-chan struct{} {
	ch := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			ev, err := windows.WaitForSingleObject(c.h, uint32((250 * time.Millisecond).Milliseconds()))
			if err != nil {
				logsink.Error("machine.error", "the stop channel for %s could not be waited on (%v): the service stops, since it can no longer be asked to", c.dir, err)
			}
			if err != nil || ev == windows.WAIT_OBJECT_0 {
				close(ch)
				return
			}
		}
	}()
	return ch
}

func (c stopChannel) release() {
	if c.h != 0 {
		windows.CloseHandle(c.h)
	}
}

func AccountRelaunch() func() error { return install.StartRegisteredMachine }

func AccountSuccessor(string) func() error { return install.StartRegisteredMachine }
