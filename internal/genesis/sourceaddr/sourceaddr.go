package sourceaddr

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"os"
	"sync"
	"time"
)

type Recorder struct {
	mu   sync.Mutex
	addr netip.Addr
}

func (r *Recorder) Trace(ctx context.Context) context.Context {
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) {
		addr := addrOf(info.Conn.LocalAddr())
		r.mu.Lock()
		r.addr = addr
		r.mu.Unlock()
	}})
}

func (r *Recorder) Addr() netip.Addr {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.addr
}

type localKey struct{}

func Local(ctx context.Context) (netip.Addr, bool) {
	local, ok := ctx.Value(localKey{}).(netip.Addr)
	return local, ok
}

func DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	if local, ok := Local(ctx); ok {
		d.LocalAddr = &net.TCPAddr{IP: local.AsSlice(), Zone: local.Zone()}
	}
	return d.DialContext(ctx, network, addr)
}

type Error struct {
	Local netip.Addr
	Err   error
}

func (e *Error) Error() string {
	return fmt.Sprintf("no connection from %s, the address the genesis token was issued to: %v", e.Local, e.Err)
}

func (e *Error) Unwrap() error { return e.Err }

var ErrUnsupportedTransport = errors.New("the packet's connection can be bound to an address only through an *http.Transport")

func Transport(base http.RoundTripper, dial func(ctx context.Context, network, addr string) (net.Conn, error), local netip.Addr) (*http.Transport, error) {
	if own, typed := base.(*http.Transport); base == nil || typed && own == nil {
		base = http.DefaultTransport
	}
	own, ok := base.(*http.Transport)
	if !ok {
		return nil, fmt.Errorf("%w; this one is a %T", ErrUnsupportedTransport, base)
	}
	t := own.Clone()
	if dial == nil {
		dial = DialContext
	}
	local = local.Unmap()
	network := "tcp6"
	if local.Is4() {
		network = "tcp4"
	}

	t.DialTLSContext = nil
	//lint:ignore SA1019 clearing a deprecated TLS dial a base may carry, so no connection is made unbound
	t.DialTLS = nil
	t.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		conn, err := dial(context.WithValue(ctx, localKey{}, local), network, addr)
		if err != nil {
			if bind := new(os.SyscallError); errors.As(err, &bind) && bind.Syscall == "bind" {
				return nil, &Error{Local: local, Err: err}
			}
			return nil, err
		}
		if from := addrOf(conn.LocalAddr()); from.WithZone("") != local.WithZone("") {
			_ = conn.Close()
			return nil, &Error{Local: local, Err: fmt.Errorf("the connection left from %s", from)}
		}
		return conn, nil
	}
	return t, nil
}

func addrOf(a net.Addr) netip.Addr {
	tcp, ok := a.(*net.TCPAddr)
	if !ok {
		return netip.Addr{}
	}
	return tcp.AddrPort().Addr().Unmap()
}
