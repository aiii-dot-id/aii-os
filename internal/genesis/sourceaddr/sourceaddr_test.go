package sourceaddr

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/testnet"
)

func TestAnAddressThatCannotBeBoundIsAnErrorAtTheDial(t *testing.T) {
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer srv.Close()
	gone := netip.MustParseAddr("127.0.0.1")
	var dials atomic.Int32
	transport, err := Transport(nil, func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, &net.OpError{Op: "dial", Net: "tcp4", Err: &os.SyscallError{Syscall: "bind", Err: syscall.EADDRNOTAVAIL}}
	}, gone)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.CloseIdleConnections()
	_, err = (&http.Client{Transport: transport}).Get(srv.URL)
	t.Logf("%v", err)
	var unusable *Error
	if !errors.As(err, &unusable) || unusable.Local != gone {
		t.Fatalf("a dial whose bind is refused: %v, want an Error naming %s", err, gone)
	}
	if n, d := asked.Load(), dials.Load(); n != 0 || d != 1 {
		t.Fatalf("the server was asked %d times and the dial made %d: want none, and one", n, d)
	}
}

func TestAConnectionFromAnotherAddressIsNeverUsed(t *testing.T) {
	pairs, missing := testnet.SourcePairs()
	for _, m := range missing {
		t.Logf("not covered on this machine: %s", m)
	}
	if len(pairs) == 0 {
		t.Skip("this machine has no two loopback addresses of one family to leave from")
	}
	for _, pair := range pairs {
		t.Run(pair.Family, func(t *testing.T) {
			t.Logf("%s; the dial is asked to leave from %s and leaves from %s", pair, pair.Other, pair.Listen)
			var asked atomic.Int32
			url, stop := pair.Serve(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
			defer stop()
			var dials atomic.Int32
			transport, err := Transport(nil, func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials.Add(1)
				if local, ok := Local(ctx); !ok || local != pair.Other {
					t.Errorf("the dial was asked to leave from %v (%t), want %s", local, ok, pair.Other)
				}
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			}, pair.Other)
			if err != nil {
				t.Fatal(err)
			}
			defer transport.CloseIdleConnections()
			_, err = (&http.Client{Transport: transport}).Get(url)
			t.Logf("%v", err)
			var unusable *Error
			if !errors.As(err, &unusable) || unusable.Local != pair.Other || !strings.Contains(err.Error(), "the connection left from "+pair.Listen.String()) {
				t.Fatalf("a connection from another address: %v, want an Error naming %s and the address it left from", err, pair.Other)
			}
			if n, d := asked.Load(), dials.Load(); n != 0 || d != 1 {
				t.Fatalf("the server was asked %d times and the dial made %d: want none, and one", n, d)
			}
		})
	}
}

func TestAWrappedDefaultTransportIsRefusedNotReplaced(t *testing.T) {
	saved := http.DefaultTransport
	defer func() { http.DefaultTransport = saved }()
	inner, ok := saved.(*http.Transport)
	if !ok {
		t.Fatalf("precondition: the default transport is a %T", saved)
	}
	http.DefaultTransport = roundTripper(inner.RoundTrip)
	local := netip.MustParseAddr("127.0.0.1")
	for name, base := range map[string]http.RoundTripper{"the default transport": nil, "a base": roundTripper(inner.RoundTrip)} {
		transport, err := Transport(base, nil, local)
		t.Logf("%s that wraps: %v", name, err)
		if transport != nil || !errors.Is(err, ErrUnsupportedTransport) {
			t.Fatalf("%s that wraps another: a transport was made %t, %v; want none, and ErrUnsupportedTransport", name, transport != nil, err)
		}
	}
}

func TestANilBaseOfEitherKindIsTheDefaultTransport(t *testing.T) {
	def, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Fatalf("precondition: the default transport is a %T", http.DefaultTransport)
	}
	local := netip.MustParseAddr("127.0.0.1")
	for name, base := range map[string]http.RoundTripper{"an untyped nil": nil, "a nil *http.Transport": (*http.Transport)(nil)} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s: Transport panicked: %v", name, r)
				}
			}()
			transport, err := Transport(base, nil, local)
			if err != nil || transport == nil {
				t.Fatalf("%s: %v, a transport made %t; want the default transport's copy", name, err, transport != nil)
			}
			if transport == def || transport.MaxIdleConns != def.MaxIdleConns || transport.TLSHandshakeTimeout != def.TLSHandshakeTimeout || (transport.Proxy == nil) != (def.Proxy == nil) {
				t.Fatalf("%s: the transport made is not a copy of the default one", name)
			}
		}()
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
