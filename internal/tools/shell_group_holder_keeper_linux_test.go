//go:build linux

package tools

import (
	"sync"
	"testing"
)

func keeperHook(t *testing.T, log *holderLog, acts *jobsActs) func(n int) (known, expected bool) {
	t.Helper()
	realStart, realReap := acts.start, acts.reap
	var mu sync.Mutex
	started := map[int]bool{}
	acts.start = func() (*keeper, error) {
		k, err := realStart()
		if err == nil {
			mu.Lock()
			started[k.n] = true
			mu.Unlock()
		}
		return k, err
	}
	acts.reap = func(k *keeper) {
		log.reaped(k.n)
		_ = k.cmd.Process.Kill()
		realReap(k)
	}
	return func(n int) (bool, bool) {
		mu.Lock()
		defer mu.Unlock()
		return true, started[n]
	}
}
