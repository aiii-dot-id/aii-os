//go:build !windows

package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestTheExemptionDoesNotDependOnWhetherTheWallHoldsTheKeptPlaces(t *testing.T) {
	ctx := context.Background()

	words := []string{
		"git log", "git log --oneline -1", "git log --format=%s",
		"go build ./...", "docker ps",
	}

	real := []string{
		"ls log", "cat log/today", "mv log x", "rm -r log", "cp log x",
		"cat vault.key", "rm vault.key", "mv vault.key x",
		"git log -- log", "git log log", "git log > log", "git < log",
		"git log; rm -r log", "git log && rm -r log", "cd log && rm *",
		"echo log | sh", "git log --oneline -1 log",
	}

	for _, walled := range []bool{false, true} {
		keepsPlaces(t, walled)

		r, _, home := newWordWall(t)
		work := filepath.Join(home, "work")

		for _, cmd := range words {
			for _, args := range []map[string]any{
				{"command": cmd},
				{"command": cmd, "cwd": work},
			} {
				res, err := r.Execute(ctx, "shell", args)
				if err != nil {
					t.Fatalf("walled=%v %q: %v", walled, cmd, err)
				}

				if res.Refused && res.ReasonCode == "SHELL_KEPT_FILE_REPLACEABLE" &&
					(strings.Contains(res.Error, "directly in a folder your shell may write") ||
						strings.Contains(res.Error, "directly in folders your shell may write")) {
					continue
				}
				if res.Refused {
					t.Errorf("walled=%v: %q was refused as a path, but it names no path (cwd=%v)",
						walled, cmd, args["cwd"] != nil)
				}
			}
		}

		for _, cmd := range real {
			for _, args := range []map[string]any{
				{"command": cmd},
				{"command": cmd, "cwd": work},
			} {
				res, err := r.Execute(ctx, "shell", args)
				if err != nil {
					t.Fatalf("walled=%v %q: %v", walled, cmd, err)
				}
				if !res.Refused {
					t.Errorf("walled=%v: %q was let through (cwd=%v)",
						walled, cmd, args["cwd"] != nil)
				}
			}
		}
	}
}
