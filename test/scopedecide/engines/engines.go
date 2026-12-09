package engines

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

var faultBeforeEmit func() error

func Main(args []string, stdout, stderr io.Writer) int {
	if err := run(args, stdout); err != nil {
		fmt.Fprintf(stderr, "engines: %v\n", err)
		return 1
	}
	return 0
}

func run(args []string, stdout io.Writer) error {
	if len(args) != 3 || args[0] != "-run" {
		return errors.New("usage: engines -run RUN LOGS")
	}
	runTok, logsRef := args[1], args[2]
	logFiles, _, err := endline.ReadRef(logsRef, runTok, "-", "logs")
	if err != nil {
		return err
	}
	counts := map[string]int{
		"blink-chrome":      0,
		"blink-edge":        0,
		"gecko-firefox":     0,
		"webkit-playwright": 0,
	}
	for _, entry := range logFiles {
		if err := countLog(entry, counts); err != nil {
			return err
		}
	}
	if faultBeforeEmit != nil {
		if err := faultBeforeEmit(); err != nil {
			return err
		}
	}
	line := fmt.Sprintf(
		"blink-chrome %d, blink-edge %d, gecko-firefox %d, webkit-playwright %d\n",
		counts["blink-chrome"],
		counts["blink-edge"],
		counts["gecko-firefox"],
		counts["webkit-playwright"],
	)
	if _, err := io.WriteString(stdout, line); err != nil {
		return fmt.Errorf("writing engine counts: %w", err)
	}
	return nil
}

func countLog(entry string, counts map[string]int) error {
	sum, logPath, ok := strings.Cut(entry, " ")
	if !ok || len(sum) != 64 || strings.Trim(sum, "0123456789abcdef") != "" || logPath == "" {
		return fmt.Errorf("the list entry %q is not a log's digest and its path", entry)
	}
	f, err := opener.Read(logPath, opener.Digest(sum))
	if err != nil {
		return fmt.Errorf("cannot read browser log %s as its job left it: %w", logPath, err)
	}
	for _, line := range strings.Split(string(f.Bytes()), "\n") {
		trimmed := strings.TrimLeft(line, " \t\r\v\f")
		if strings.HasPrefix(trimmed, "--- PASS: ") {
			fields := strings.Fields(trimmed)
			if len(fields) >= 3 {
				if eng, ok := engineOf(fields[2]); ok {
					counts[eng]++
				}
			}
		}
	}
	return nil
}

func engineOf(testName string) (string, bool) {
	slash := strings.LastIndexByte(testName, '/')
	if slash < 0 {
		return "", false
	}
	last := testName[slash+1:]
	return stripRepeatSuffix(last), true
}

func stripRepeatSuffix(seg string) string {
	hash := strings.LastIndexByte(seg, '#')
	if hash < 0 || hash == len(seg)-1 {
		return seg
	}
	for i := hash + 1; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return seg
		}
	}
	return seg[:hash]
}
