package firewall

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestAFetchFailureIsSaidFromAFixedList(t *testing.T) {
	in := func(err error) error {
		return &url.Error{Op: "Get", URL: "https://MARK.example/MARK?MARK", Err: err}
	}
	dial := func(err error) error { return &net.OpError{Op: "dial", Net: "tcp", Err: err} }
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"a typed refusal wrapped with text", in(fmt.Errorf("refusing MARK at 10.0.0.1: %w", ErrEgressBlocked)),
			"the egress guard refused it: the address is not one this fetch may reach"},
		{"a typed refusal inside two url errors", in(in(fmt.Errorf("MARK: %w", ErrEgressBlocked))),
			"the egress guard refused it: the address is not one this fetch may reach"},
		{"a redirect refused by the egress policy", in(&RedirectRefused{Err: fmt.Errorf("https://MARK/ is 10.0.0.1: %w", ErrEgressBlocked)}),
			"a redirect was refused: its target is not an address this fetch may reach"},
		{"a redirect to an unparseable address", in(&RedirectRefused{Err: fmt.Errorf("unparseable url MARK: %w", errUnparseableURL)}),
			"a redirect was refused: its target is not a well-formed http or https address"},
		{"a redirect refused by a guard of the caller's own", in(&RedirectRefused{Err: errors.New("MARK is not in the profile")}),
			"a redirect was refused: its target did not pass the egress guard"},
		{"a redirect whose check was cancelled", in(&RedirectRefused{Err: fmt.Errorf("MARK: %w", context.Canceled)}),
			"a redirect was refused: the request was cancelled before it was answered"},
		{"cancelled", in(fmt.Errorf("MARK: %w", context.Canceled)), "the request was cancelled before it was answered"},
		{"a deadline", in(fmt.Errorf("MARK: %w", context.DeadlineExceeded)), "the request timed out before it was answered"},
		{"too many redirects", in(ErrTooManyRedirects), "the page redirected too many times"},
		{"a refused connection", in(dial(&os.SyscallError{Syscall: "connect", Err: syscall.ECONNREFUSED})), "the connection was refused"},
		{"a reset connection", in(dial(&os.SyscallError{Syscall: "read", Err: syscall.ECONNRESET})), "the connection was reset"},
		{"an unreachable network", in(dial(&os.SyscallError{Syscall: "connect", Err: syscall.ENETUNREACH})), "the network or the host could not be reached"},
		{"a connection error that is not a plain errno", in(dial(&os.SyscallError{Syscall: "connect", Err: errors.New("MARK refused at 10.0.0.1")})), "the connection failed"},
		{"a connection error with no system error", in(dial(errors.New("MARK"))), "the connection failed"},
		{"a malformed redirect", in(fmt.Errorf("failed to parse Location header %q: %w", "https://MARK/", errors.New("invalid"))),
			"the request failed before an answer could be read"},
		{"no error at all", nil, "the request failed before an answer could be read"},
	} {
		got := FetchFailure(c.err)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
		if strings.Contains(got, "MARK") {
			t.Errorf("%s: an error's own text is said: %q", c.name, got)
		}
	}
}
