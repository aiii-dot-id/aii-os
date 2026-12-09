package testnet

import (
	"context"
	"errors"
	"fmt"
	"net"
)

const NetworkHost = "192.0.2.1"

type Dashboard struct {
	primary net.IP
}

type reportedListener struct {
	net.Listener
	addr net.TCPAddr
}

func (l reportedListener) Addr() net.Addr { return &l.addr }

func (d *Dashboard) Listen(network, address string) (net.Listener, error) {
	addr, err := net.ResolveTCPAddr(network, address)
	if err != nil {
		return nil, err
	}
	if addr.IP.IsLoopback() {
		return net.ListenTCP(network, addr)
	}
	actual := *addr
	switch {
	case addr.IP.IsUnspecified():
		if addr.IP.To4() == nil {
			actual.IP = net.IPv6loopback
		} else {
			actual.IP = net.IPv4(127, 0, 0, 1)
		}
	case addr.IP.Equal(net.ParseIP(NetworkHost)):

		var failures []error
		for _, ip := range []net.IP{net.IPv4(127, 0, 0, 2), net.IPv6loopback} {
			actual.IP = ip
			ln, err := net.ListenTCP(network, &actual)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			d.primary = ip
			addr.Port = ln.Addr().(*net.TCPAddr).Port
			return reportedListener{ln, *addr}, nil
		}
		return nil, fmt.Errorf("fixture requires a second loopback endpoint: %w", errors.Join(failures...))
	default:
		return nil, fmt.Errorf("dashboard fixture refuses listener on %s", address)
	}
	ln, err := net.ListenTCP(network, &actual)
	if err != nil {
		return nil, err
	}
	addr.Port = ln.Addr().(*net.TCPAddr).Port
	return reportedListener{ln, *addr}, nil
}

func (d *Dashboard) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	addr, err := net.ResolveTCPAddr(network, address)
	if err != nil {
		return nil, err
	}
	if addr.IP.Equal(net.ParseIP(NetworkHost)) {
		addr.IP = d.primary
	}
	if !addr.IP.IsLoopback() {
		return nil, fmt.Errorf("dashboard fixture refuses connection to %s", address)
	}
	var dialer net.Dialer
	return dialer.DialContext(ctx, network, addr.String())
}
