package tools

import (
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestTheShellToolSaysAWallCauseThroughOneFunction(t *testing.T) {
	src, err := os.ReadFile("tool_shell.go")
	if err != nil {
		t.Skipf("the source is not beside the test: %v", err)
	}
	var wrapped, through []string
	for i, line := range strings.Split(string(src), "\n") {
		code := strings.TrimSpace(line)
		if strings.HasPrefix(code, "//") || strings.HasPrefix(code, "func ") {
			continue
		}
		at := "tool_shell.go:" + strconv.Itoa(i+1)
		if strings.Contains(code, "shellWallUnavailable(") {
			wrapped = append(wrapped, at)
		}
		if strings.Contains(code, "shellWallCause(") {
			through = append(through, at)
		}
	}
	t.Logf("N22_ROW ONE the wall's opening is put before a cause at %v; a cause is said through the one function at %v", wrapped, through)
	if len(wrapped) != 1 {
		t.Errorf("N22 ONE: the wall's opening is put before a cause in %d places of tool_shell.go, want one, inside the one function: %v", len(wrapped), wrapped)
	}
	if len(through) != 4 {
		t.Errorf("N22 ONE: %d places of tool_shell.go say a cause through the one function, want the four that refuse for one: %v", len(through), through)
	}
}
