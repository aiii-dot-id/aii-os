package execution

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/aiii-dot-id/aii-os/test/scopedecide/endline"
	"github.com/aiii-dot-id/aii-os/test/scopedecide/opener"
)

var faultAfterWrite func(dir string)

func Main(args []string, _ io.Writer, stderr io.Writer) int {
	if err := run(args); err != nil {
		fmt.Fprintf(stderr, "execution: %v\n", err)
		return 1
	}
	return 0
}

func run(args []string) error {
	if len(args) != 11 || args[0] != "-run" || args[2] != "-pkg" || args[4] != "-role" || args[6] != "-sha" {
		return errors.New("usage: execution -run RUN -pkg PKG -role ROLE -sha SHA EXPECTED LOG DIR")
	}
	runTok, pkg, role, logSum := args[1], args[3], args[5], args[7]
	expectedRef, logPath, dirPath := args[8], args[9], args[10]

	assigned, expectedFile, err := endline.ReadRef(expectedRef, runTok, pkg, role)
	if err != nil {
		return err
	}
	executed, logFile, err := readExecuted(logPath, logSum)
	if err != nil {
		return err
	}
	inputs := []opener.File{expectedFile, logFile}
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		return err
	}
	sortedAssigned := slices.Clone(assigned)
	sort.Strings(sortedAssigned)
	sort.Strings(executed)

	wantAssigned := formatLines(sortedAssigned)
	wantExecuted := formatLines(executed)

	assignedFile := filepath.Join(dirPath, "assigned")
	executedFile := filepath.Join(dirPath, "executed")
	if err := ensureFreshDestinations(assignedFile, executedFile); err != nil {
		return err
	}
	if err := writeExclusiveBytes(assignedFile, wantAssigned); err != nil {
		return fmt.Errorf("the assigned tests could not be written: %w", err)
	}
	if err := writeExclusiveBytes(executedFile, wantExecuted); err != nil {
		return fmt.Errorf("the executed tests could not be written: %w", err)
	}
	if faultAfterWrite != nil {
		faultAfterWrite(dirPath)
	}
	if err := verifyOutputs(inputs, assignedFile, executedFile, wantAssigned, wantExecuted); err != nil {
		return err
	}
	if !slices.Equal(sortedAssigned, executed) {
		return errors.New("executed top-level tests differ from assigned tests")
	}
	return nil
}

func ensureFreshDestinations(assignedFile, executedFile string) error {
	for _, p := range []string{assignedFile, executedFile} {
		_, err := os.Lstat(p)
		if err == nil {
			return fmt.Errorf("output path %s already exists", p)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("output path %s could not be checked: %w", p, err)
		}
	}
	return nil
}

func digestOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func verifyOutputs(inputs []opener.File, assignedFile, executedFile string, wantAssigned, wantExecuted []byte) error {
	gotAssigned, err := opener.Read(assignedFile, opener.Digest(digestOf(wantAssigned)))
	if err != nil {
		return fmt.Errorf("written assigned list does not match intended bytes: %w", err)
	}
	gotExecuted, err := opener.Read(executedFile, opener.Digest(digestOf(wantExecuted)))
	if err != nil {
		return fmt.Errorf("written executed list does not match intended bytes: %w", err)
	}
	if opener.Same(gotAssigned, gotExecuted) {
		return errors.New("assigned and executed records alias the same file")
	}
	for _, in := range inputs {
		if opener.Same(gotAssigned, in) || opener.Same(gotExecuted, in) {
			return errors.New("output record aliases an input file")
		}
	}
	return nil
}

func readExecuted(logPath, sum string) ([]string, opener.File, error) {
	f, err := opener.Read(logPath, opener.Digest(sum))
	if err != nil {
		return nil, opener.File{}, fmt.Errorf("the run log %s could not be read: %w", logPath, err)
	}
	return TopLevelRuns(f.Bytes()), f, nil
}

func TopLevelRuns(raw []byte) []string {
	var executed []string
	for _, line := range strings.Split(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "=== RUN   "); ok && isTopLevelName(rest) {
			executed = append(executed, rest)
		}
	}
	return executed
}

func isTopLevelName(name string) bool {
	var rest string
	switch {
	case strings.HasPrefix(name, "Test"):
		rest = name[len("Test"):]
	case strings.HasPrefix(name, "Example"):
		rest = name[len("Example"):]
	case strings.HasPrefix(name, "Fuzz"):
		rest = name[len("Fuzz"):]
	default:
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func formatLines(lines []string) []byte {
	var buf bytes.Buffer
	for _, ln := range lines {
		buf.WriteString(ln)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

func writeExclusiveBytes(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
