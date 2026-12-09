package testnet

import (
	"context"
	"net"
	"testing"
)

func TestDashboardFixtureKeepsRealEndpointsOnLoopback(t *testing.T) {
	for _, host := range []string{NetworkHost, "0.0.0.0", "::"} {
		t.Run(host, func(t *testing.T) {
			var sockets Dashboard
			ln, err := sockets.Listen("tcp", net.JoinHostPort(host, "0"))
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			logical := ln.Addr().(*net.TCPAddr)
			physical := ln.(reportedListener).Listener.Addr().(*net.TCPAddr)
			if !logical.IP.Equal(net.ParseIP(host)) || !physical.IP.IsLoopback() || logical.Port != physical.Port {
				t.Fatalf("logical %v physical %v for %s", logical, physical, host)
			}
			if host == NetworkHost {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				conn, err := sockets.DialContext(ctx, "tcp", logical.String())
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				accepted, err := ln.Accept()
				if err != nil {
					t.Fatal(err)
				}
				defer accepted.Close()
				if !conn.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() || !accepted.LocalAddr().(*net.TCPAddr).IP.IsLoopback() {
					t.Fatalf("physical dial and accept: %s %s", conn.RemoteAddr(), accepted.LocalAddr())
				}
			}
		})
	}
	var sockets Dashboard
	if ln, err := sockets.Listen("tcp", "198.51.100.1:0"); err == nil {
		ln.Close()
		t.Fatal("fixture admitted an unrecognized network address")
	}
}
