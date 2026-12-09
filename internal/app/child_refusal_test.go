package app

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// guardSaid are the lines this test binary's guards write when they refuse:
// the first request to the published catalog's host (refusePublishedCatalog)
// and the first dial to a platform server (watchPlatformDials).
var guardSaid = []string{"A REFUSED REQUEST: ", "A REFUSED DIAL: "}

// refusalIn is the first line a guard wrote in a child's output, or "". A
// child that ends by an exit on purpose, inside its test, never reaches the
// count TestMain reads after m.Run: what it was refused is in its output
// alone.
func refusalIn(out []byte) string {
	for _, line := range strings.Split(string(out), "\n") {
		for _, said := range guardSaid {
			if strings.HasPrefix(line, said) {
				return line
			}
		}
	}
	return ""
}

// requireNoRefusalIn fails t when a child's output holds a guard's refusal.
func requireNoRefusalIn(t *testing.T, child string, out []byte) {
	t.Helper()
	if line := refusalIn(out); line != "" {
		t.Fatalf("%s was refused before its deliberate exit, and only its output says so: %s", child, line)
	}
}

// refusalChildEnv tells a child of this test that it is the child.
const refusalChildEnv = "AII_APP_REFUSAL_CHILD"

// A REFUSAL BEFORE A DELIBERATE EXIT IS SEEN. The child asks the published
// catalog's host through the default transport, which the hook refuses before
// any connection, and then exits on purpose as the crash children do. The
// parent finds the refusal in what the child wrote.
func TestARefusalBeforeADeliberateExitIsSeen(t *testing.T) {
	if os.Getenv(refusalChildEnv) != "" {
		resp, err := http.Get("https://" + publishedCatalogHost + "/aiii-dot-id/plugin-catalog/main/aiios-plugins-0.2.md")
		if resp != nil {
			resp.Body.Close()
		}
		if !errors.Is(err, errPublishedCatalog) {
			os.Exit(2)
		}
		os.Exit(91)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(exe, "-test.run=^TestARefusalBeforeADeliberateExitIsSeen$", "-test.count=1")
	child.Env = append(os.Environ(), refusalChildEnv+"=1")
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 91 {
		t.Fatalf("the child did not exit on purpose after its refused request: %v\n%s", err, out)
	}
	if line := refusalIn(out); !strings.Contains(line, publishedCatalogHost) {
		t.Fatalf("a request refused before a deliberate exit was not seen in the child's output (refusalIn said %q):\n%s", line, out)
	}
}
