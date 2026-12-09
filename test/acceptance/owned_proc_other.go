//go:build acceptance && !linux

package main

import (
	"context"
	"fmt"
	"runtime"
	"time"
)

type ownedChild struct {
	pid int
}

func checkEndpointFree(string) error {
	return fmt.Errorf("owned launcher socket-ownership verification is not supported on %s", runtime.GOOS)
}

func startOwnedChild(string, string, string, string) (*ownedChild, error) {
	return nil, fmt.Errorf("owned launcher process ownership is not supported on %s", runtime.GOOS)
}

func (*ownedChild) waitExit(time.Duration) (bool, error) { return true, nil }

func (*ownedChild) stop(time.Duration) error { return nil }

func waitEndpointOwned(context.Context, string, *ownedChild) error {
	return fmt.Errorf("owned launcher socket-ownership verification is not supported on %s", runtime.GOOS)
}
