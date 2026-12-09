package app

import (
	"context"
	"errors"
	"fmt"
	neturl "net/url"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/sigenvelope"
	"github.com/aiii-dot-id/aii-os/internal/updates"
)

type sanitizedFetchFailure struct{ cause error }

func (e *sanitizedFetchFailure) Error() string {
	return "fetching aiii_platform_release_status.json beside the catalog from https://catalog.example.test: the request failed before an answer could be read"
}
func (e *sanitizedFetchFailure) Unwrap() error { return e.cause }

func TestAStatusListThatCannotBeFetchedIsSaidWithoutTheQuery(t *testing.T) {
	const marker = "tok-QUERYMARKER-7f3a"
	h := newListsHost(t, map[string]int64{"platform_release": 3})
	cause := &neturl.Error{Op: "Get", URL: "https://catalog.example.test/aiios-plugins.md.aiii_platform_release_status.json?" + marker, Err: errors.New("connection refused")}
	h.app.listFetch = func(context.Context, string, int64) ([]byte, error) {
		return nil, &sanitizedFetchFailure{cause: cause}
	}
	logs := logsink.CaptureForTest(t)
	c := updates.NewChecker(func() *sigenvelope.PublicKeyEnvelope { return nil }, func() string { return "0.3.0" },
		func() bool { return false }, func() string { return "" }, nil, t.TempDir(), func() bool { return false }, func() bool { return false })
	c.SetTrustLists(h.app.bringTrustLists)
	err := c.BringTrustLists(context.Background())
	if !errors.Is(err, updates.ErrReleaseListBehind) {
		t.Fatalf("the missing platform list does not hold an automatic update: %v", err)
	}
	card := c.State().Snapshot("0.3.0").Lists
	for what, text := range map[string]string{"the Updates card": card, "the warning log": logs.String()} {
		for _, want := range []string{"could not be brought here", "catalog.example.test", "no update is installed automatically"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q:\n%s", what, want, text)
			}
		}
		if strings.Contains(text, marker) {
			t.Errorf("%s carries the catalog's query:\n%s", what, text)
		}
	}
	if strings.Contains(fmt.Sprint(err), marker) {
		t.Errorf("the error carries the catalog's query: %v", err)
	}
}
