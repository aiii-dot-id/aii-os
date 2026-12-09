package plugincatalog

import (
	"context"
	"errors"
	"fmt"
	"net"
	neturl "net/url"
	"os"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
)

func TestAFetchErrorNamesOnlyWhereTheFetchWent(t *testing.T) {
	plat, err := packagetest.NewRole("fetch-destination-test", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	const raw = "https://MARKUSER:MARKPASS@127.0.0.2:8443/MARKPATH/catalog?MARKQUERY=1"
	const dest = "https://127.0.0.2:8443"
	markers := []string{"MARKUSER", "MARKPASS", "MARKPATH", "MARKQUERY", "MARKLOC"}
	causes := []struct {
		name  string
		make  func(u string) error
		typed func(error) bool
	}{
		{"the guard's refusal", func(u string) error { return &neturl.Error{Op: "Get", URL: u, Err: firewall.ErrEgressBlocked} },
			func(err error) bool { return errors.Is(err, firewall.ErrEgressBlocked) }},
		{"a url error inside a url error", func(u string) error {
			return &neturl.Error{Op: "Get", URL: u, Err: &neturl.Error{Op: "Get", URL: u + "/MARKPATH", Err: firewall.ErrEgressBlocked}}
		}, func(err error) bool { return errors.Is(err, firewall.ErrEgressBlocked) }},
		{"a malformed redirect", func(u string) error {
			return &neturl.Error{Op: "Get", URL: u, Err: fmt.Errorf("failed to parse Location header %q: %w", "https://MARKLOC/x?MARKQUERY", errors.New("invalid"))}
		}, func(err error) bool { return errors.As(err, new(*neturl.Error)) }},
		{"a typed refusal wrapped with text", func(u string) error {
			return &neturl.Error{Op: "Get", URL: u, Err: fmt.Errorf("refusing https://MARKLOC/MARKPATH: %w", firewall.ErrEgressBlocked)}
		}, func(err error) bool { return errors.Is(err, firewall.ErrEgressBlocked) }},
		{"a redirect refusal with a lower-level cause", func(u string) error {
			return &neturl.Error{Op: "Get", URL: u, Err: &firewall.RedirectRefused{Err: fmt.Errorf("https://MARKLOC/?MARKQUERY: %w", firewall.ErrEgressBlocked)}}
		}, func(err error) bool { return errors.As(err, new(*firewall.RedirectRefused)) }},
		{"a connection error that is not a plain errno", func(u string) error {
			return &neturl.Error{Op: "Get", URL: u, Err: &net.OpError{Op: "dial", Net: "tcp", Err: &os.SyscallError{Syscall: "connect", Err: errors.New("MARKLOC refused")}}}
		}, func(err error) bool { return errors.As(err, new(*net.OpError)) }},
	}
	clean := func(t *testing.T, where, text string) {
		t.Helper()
		for _, m := range markers {
			if strings.Contains(text, m) {
				t.Fatalf("%s holds %s: %s", where, m, text)
			}
		}
	}
	for _, cause := range causes {
		for _, sig := range []bool{false, true} {
			what := "index"
			if sig {
				what = "index signature"
			}
			t.Run(cause.name+", the "+what, func(t *testing.T) {
				fetch := func(_ context.Context, u string, _ int64) ([]byte, error) {
					if isSignature(u) == sig {
						return nil, cause.make(u)
					}
					return []byte("an index"), nil
				}

				logs := logsink.CaptureForTest(t)
				var cat Catalog
				cat.Open("", "", plat.Env, func() string { return raw })
				cat.fetch = fetch
				err := cat.Refresh(context.Background())
				if !cause.typed(err) || !strings.Contains(err.Error(), "fetching the "+what+" from "+dest+": ") {
					t.Fatalf("the refresh's refusal lost its type or its destination: %v", err)
				}
				_, problem := cat.State()
				clean(t, "the refusal", err.Error())
				clean(t, "the Plugins page's problem", problem)
				clean(t, "the warning record", logs.String())
				if !strings.Contains(problem, dest) || !logs.Contains(dest) {
					t.Fatalf("the page or the record does not name the destination: %q", problem)
				}

				_, err = cat.FetchLine(context.Background(), "0.9")
				if !cause.typed(err) || !strings.Contains(err.Error(), " from "+dest+": ") {
					t.Fatalf("the offered line's error lost its type or its destination: %v", err)
				}
				clean(t, "the offered line's error", err.Error())
			})
		}
	}
}

func TestARefreshIsRecordedWithOnlyWhereItWent(t *testing.T) {
	plat, err := packagetest.NewRole("fetch-destination-test", packagetest.KeyTypePlatformRelease)
	if err != nil {
		t.Fatal(err)
	}
	const raw = "https://MARKUSER:MARKPASS@127.0.0.2:8443/MARKPATH/catalog?MARKQUERY=1"
	md, sig := signedIndex(t, plat, "2.0.0")
	logs := logsink.CaptureForTest(t)
	var cat Catalog
	cat.Open("", "", plat.Env, func() string { return raw })
	cat.fetch = func(_ context.Context, u string, _ int64) ([]byte, error) {
		if isSignature(u) {
			return sig, nil
		}
		return md, nil
	}
	if err := cat.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"MARKUSER", "MARKPASS", "MARKPATH", "MARKQUERY"} {
		if logs.Contains(m) {
			t.Fatalf("the record holds %s:\n%s", m, logs.String())
		}
	}
	if !logs.Contains("catalog refreshed from https://127.0.0.2:8443 — 1 plugin(s) available") {
		t.Fatalf("the record does not name where the refresh went:\n%s", logs.String())
	}
}

func isSignature(u string) bool {
	p, err := neturl.Parse(u)
	return err == nil && strings.HasSuffix(p.Path, ".sig")
}
