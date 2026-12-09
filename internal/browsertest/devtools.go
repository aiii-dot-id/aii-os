package browsertest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func ReadDevToolsActivePort(profileDir string, exited <-chan struct{}, running func() bool, budget time.Duration) (string, string, error) {
	deadline := time.Now().Add(budget)
	path := filepath.Join(profileDir, "DevToolsActivePort")
	firstExited := false
	for {
		if raw, err := os.ReadFile(path); err == nil {
			if first, rest, ok := strings.Cut(string(raw), "\n"); ok {
				port := strings.TrimSpace(first)
				wsLine, _, _ := strings.Cut(rest, "\n")
				wsPath := strings.TrimSpace(wsLine)
				if port != "" && wsPath != "" {
					return port, wsPath, nil
				}
			}
		}
		if !firstExited && exited != nil {
			select {
			case <-exited:
				firstExited = true
				if running == nil || !running() {
					return "", "", errors.New("browser exited before serving DevToolsActivePort")
				}
			default:
			}
		} else if firstExited && (running == nil || !running()) {
			return "", "", errors.New("browser exited before serving DevToolsActivePort")
		}
		if time.Now().After(deadline) {
			return "", "", fmt.Errorf("browser served no DevToolsActivePort within %s", budget)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
