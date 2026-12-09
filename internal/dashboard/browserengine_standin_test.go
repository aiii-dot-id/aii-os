package dashboard

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"
)

const (
	rigStandInTag         = "aii-rig-standin"
	tempProbeOutputPrefix = "AII_OBSERVED_TEMP="
)

func standInArgs(mode string, extra ...string) []string {
	args := make([]string, 0, 4+len(extra))
	args = append(args, "-test.run=^TestBrowserRigStandInHelper$", "--", rigStandInTag, mode)
	args = append(args, extra...)
	return args
}

func TestBrowserRigStandInHelper(t *testing.T) {
	args := flag.Args()
	if len(args) < 2 || args[0] != rigStandInTag {
		return
	}
	switch args[1] {
	case "sleep":
		time.Sleep(60 * time.Second)
	case "fail-stderr":
		if len(args) >= 3 {
			fmt.Fprintln(os.Stderr, args[2])
		}
		os.Exit(1)
	case "sleep-ms":
		d := 200 * time.Millisecond
		if len(args) >= 3 {
			if parsed, err := time.ParseDuration(args[2]); err == nil && parsed > 0 {
				d = parsed
			}
		}
		time.Sleep(d)
		return
	case "handoff-then-exit":
		if len(args) < 4 {
			fmt.Fprintln(os.Stderr, "handoff-then-exit requires stderr message and descendant duration")
			os.Exit(2)
		}
		child := exec.Command(os.Args[0], standInArgs("sleep-ms", args[3])...)
		if err := child.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "spawn descendant: %v\n", err)
			os.Exit(3)
		}
		if len(args) >= 5 && args[4] != "" {
			_ = os.WriteFile(args[4], []byte("handed-off"), 0o600)
		}
		fmt.Fprintln(os.Stderr, args[2])
		os.Exit(1)
	case "write-file":
		if len(args) < 4 {
			fmt.Fprintln(os.Stderr, "write-file requires path and body")
			os.Exit(2)
		}
		if err := os.WriteFile(args[2], []byte(args[3]), 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "write %s: %v\n", args[2], err)
			os.Exit(3)
		}
		return
	case "print-temp":
		fmt.Println(tempProbeOutputPrefix + os.TempDir())
		return
	case "print-temp-exit":
		fmt.Println(tempProbeOutputPrefix + os.TempDir())
		code := 1
		if len(args) >= 3 {
			if parsed, err := strconv.Atoi(args[2]); err == nil && parsed > 0 {
				code = parsed
			}
		}
		os.Exit(code)
	default:
		fmt.Fprintf(os.Stderr, "unknown stand-in mode %q\n", args[1])
		os.Exit(4)
	}
}
