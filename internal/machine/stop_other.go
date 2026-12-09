//go:build !windows

package machine

import (
	"context"
	"sync"
)

const RelaunchesService = false

type stopChannel struct{}

func openStop(string) (stopChannel, error)                                 { return stopChannel{}, nil }
func (stopChannel) watch(context.Context, *sync.WaitGroup) <-chan struct{} { return nil }
func (stopChannel) release()                                               {}

func AccountRelaunch() func() error { return nil }
