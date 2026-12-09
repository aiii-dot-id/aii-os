package dashboard

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/testnet"
)

func TestEphemeralNetworkBindRetriesUntilLoopbackSharesItsPort(t *testing.T) {
	ip := testnet.NetworkHost
	var sockets testnet.Dashboard
	networkBinds, loopbackBinds := 0, 0
	listen := func(network, address string) (net.Listener, error) {
		if strings.HasPrefix(address, "127.0.0.1:") {
			loopbackBinds++
			if loopbackBinds == 1 {
				return nil, errors.New("occupied")
			}
		} else {
			networkBinds++
		}
		return sockets.Listen(network, address)
	}
	ln, loopback, pending, err := listenDashboard(net.JoinHostPort(ip, "0"), 0, listen)
	if err != nil {
		t.Fatal(err)
	}
	if pending != "" {
		t.Fatalf("unexpected pending bind %q", pending)
	}
	t.Cleanup(func() {
		ln.Close()
		loopback.Close()
	})
	_, networkPort, _ := net.SplitHostPort(ln.Addr().String())
	_, loopbackPort, _ := net.SplitHostPort(loopback.Addr().String())

	if networkBinds < 2 || loopbackBinds != networkBinds || networkPort != loopbackPort {
		t.Fatalf("did not discard the collided pair and reserve a shared port: network=%d loopback=%d ports=%s/%s",
			networkBinds, loopbackBinds, networkPort, loopbackPort)
	}
}

func TestLoopbackIsServedInTheClearBesideANetworkBind(t *testing.T) {
	ip := testnet.NetworkHost
	var sockets testnet.Dashboard
	s := New(ip, 0, &WSHandler{})
	addr, err := s.StartWithListen(t.TempDir(), sockets.Listen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Shutdown(context.Background()) })
	_, port, _ := net.SplitHostPort(addr)
	if got := s.LocalURL(); got != "http://127.0.0.1:"+port {
		t.Fatalf("the local URL is plain loopback beside the bind: %q", got)
	}
	if got := s.AddressURL(); got != "https://"+addr {
		t.Fatalf("the address URL is the TLS bind: %q", got)
	}
	res, err := http.Get("http://127.0.0.1:" + port + "/")
	if err != nil {
		t.Fatalf("loopback in the clear: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("loopback must be served: %d", res.StatusCode)
	}
	transport := testClient.Transport.(*http.Transport).Clone()
	transport.DialContext = sockets.DialContext
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: testClient.Timeout}
	res, err = client.Get("https://" + addr + "/")
	if err != nil {
		t.Fatalf("the network bind still serves TLS: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the TLS bind must be served: %d", res.StatusCode)
	}

	plain, _ := http.NewRequest("GET", "http://127.0.0.1:"+port+"/ws", nil)
	plain.Header.Set("Origin", "http://127.0.0.1:"+port)
	if u := plain.Header.Get("Origin"); !s.hostAllowed(strings.TrimPrefix(u, "http://")) || requestScheme(plain) != "http" {
		t.Fatal("a plain loopback origin is this server's own")
	}
	secure, _ := http.NewRequest("GET", "https://"+addr+"/ws", nil)
	secure.TLS = &tls.ConnectionState{}
	if requestScheme(secure) != "https" {
		t.Fatal("a TLS request is https")
	}
}

func TestTheNetworkBindServesHTTP2BesideLoopback(t *testing.T) {
	ip := testnet.NetworkHost
	var sockets testnet.Dashboard
	s := New(ip, 0, &WSHandler{})
	addr, err := s.StartWithListen(t.TempDir(), sockets.Listen)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Shutdown(context.Background()) })
	c := &http.Client{Transport: &http.Transport{
		DialContext: sockets.DialContext, ForceAttemptHTTP2: true,
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"h2", "http/1.1"}},
	}}
	defer c.CloseIdleConnections()
	res, err := c.Get("https://" + addr + "/")
	if err != nil {
		t.Fatalf("an HTTP/2 GET to the bind failed: %v", err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("the bind must serve HTTP/2: %d", res.StatusCode)
	}
	if res.ProtoMajor != 2 {
		t.Fatalf("the bind must negotiate HTTP/2, got HTTP/%d.%d", res.ProtoMajor, res.ProtoMinor)
	}

	_, port, _ := net.SplitHostPort(addr)
	lres, err := http.Get("http://127.0.0.1:" + port + "/")
	if err != nil {
		t.Fatalf("loopback: %v", err)
	}
	lres.Body.Close()
	if lres.StatusCode != http.StatusOK {
		t.Fatalf("loopback must answer: %d", lres.StatusCode)
	}
}
