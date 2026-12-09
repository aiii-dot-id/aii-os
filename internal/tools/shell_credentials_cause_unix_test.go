//go:build (darwin && !ios) || (linux && !android)

package tools

import (
	"errors"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func storesToldFresh(t *testing.T) {
	t.Helper()
	forget := func() {
		storesTold.mu.Lock()
		storesTold.told = nil
		storesTold.mu.Unlock()
	}
	forget()
	t.Cleanup(forget)
}

func logged(log *logsink.Capture, line string) int {
	all := log.String()
	n := strings.Count(all, line)
	if esc := strings.ReplaceAll(line, `"`, `\"`); esc != line {
		n += strings.Count(all, esc)
	}
	return n
}

func causeOf(t *testing.T, err error, kind storeCause, data string) *storeRefusal {
	t.Helper()
	var cause *storeRefusal
	if !errors.As(err, &cause) {
		t.Fatalf("the cause must be carried as a kind (%s): %T %v", kind, err, err)
	}
	if cause.cause != kind || cause.data != data {
		t.Fatalf("the cause must be the kind %q about %q: it is %q about %q (%v)", kind, data, cause.cause, cause.data, err)
	}
	return cause
}

func TestStoreRefusalKindNoAbsoluteHome(t *testing.T) {
	for _, home := range []string{"", "relative/home", "/"} {
		_, err := credentialStorePaths(runtime.GOOS, home, func(string) string { return "" })
		causeOf(t, err, storeNoHome, home)
	}
	if _, err := credentialStorePaths(runtime.GOOS, "/n22/decoy-home", func(string) string { return "" }); err != nil {
		t.Fatalf("CONTROL: an absolute home has a list: %v", err)
	}
}

func TestStoreRefusalKindOverrideNotAbsolute(t *testing.T) {
	for _, key := range []string{"GNUPGHOME", "AWS_SHARED_CREDENTIALS_FILE", "AWS_CONFIG_FILE", "AZURE_CONFIG_DIR", "CLOUDSDK_CONFIG", "NETRC", "CHROME_USER_DATA_DIR"} {
		for _, value := range []string{"relative/place", "/"} {
			_, err := credentialStorePaths(runtime.GOOS, "/n22/decoy-home", func(k string) string {
				if k == key {
					return value
				}
				return ""
			})
			causeOf(t, err, storeOverrideNotAbsolute, key)
		}
	}
}

func TestTheOperatorIsToldOfAStoreRefusalOnceForEachKindAndWhatItIsAbout(t *testing.T) {
	storesToldFresh(t)
	log := logsink.CaptureForTest(t)
	causes := []*storeRefusal{
		{cause: storeHoldsIdentity, data: "/n22/decoy-home/.aws"},
		{cause: storeNoAccount, data: "4242", err: errors.New("user: unknown userid 4242")},
		{cause: storeOtherAccount, data: "4242"},
		{cause: storeNoHome, data: "relative/home"},
		{cause: storeOverrideNotAbsolute, data: "N22_DECOY_VARIABLE"},
		{cause: storeNotAbsolute, data: "relative/.ssh"},
		{cause: storeNotIdentified, data: "/n22/decoy-home/.loop", err: syscall.ELOOP},
	}
	for _, c := range causes {
		for range 3 {
			tellStoreRefusal(c)
		}
		if n := logged(log, c.told()); n != 1 {
			t.Errorf("%s: told %d times in three refusals, want once: %q", c.cause, n, c.told())
		}
	}
	if n := len(log.Lines()); n != len(causes) {
		t.Errorf("the log holds %d lines for %d causes:\n%s", n, len(causes), log.String())
	}

	other := &storeRefusal{cause: storeOverrideNotAbsolute, data: "N22_ANOTHER_VARIABLE"}
	tellStoreRefusal(other)
	if n := logged(log, other.told()); n != 1 {
		t.Errorf("the same kind about another variable must be told: %d", n)
	}

	before := len(log.Lines())
	tellStoreRefusal(&storeRefusal{cause: storeNoAccount, data: "4242", err: errors.New("user: lookup userid 4242: input/output error")})
	if after := len(log.Lines()); after != before {
		t.Errorf("the same kind about the same user id was told again for the system's other words:\n%s", log.String())
	}

	tellStoreRefusal(&wrappedForTest{causes[3]})
	plain := errors.New("an error that carries no kind")
	tellStoreRefusal(plain)
	tellStoreRefusal(plain)
	if after := len(log.Lines()); after != before+1 || logged(log, storeRefusalSaid+plain.Error()) != 1 {
		t.Errorf("a wrapped cause must not be told again and an error with no kind told once (%d lines after %d):\n%s", after, before, log.String())
	}
}

type wrappedForTest struct{ err error }

func (w *wrappedForTest) Error() string { return "wrapped: " + w.err.Error() }
func (w *wrappedForTest) Unwrap() error { return w.err }
