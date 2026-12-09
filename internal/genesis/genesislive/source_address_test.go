package genesislive

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/sourceaddr"
	"github.com/aiii-dot-id/aii-os/internal/testnet"
	"github.com/aiii-dot-id/aii-os/internal/tlsfault/tlsfaulttest"
)

func TestTheWarmersPacketLeavesFromTheAddressRing0CameFrom(t *testing.T) {
	pairs, missing := testnet.SourcePairs()
	for _, m := range missing {
		t.Logf("not covered on this machine: %s", m)
	}
	if len(pairs) == 0 {
		t.Skip("this machine has no two loopback addresses of one family to leave from")
	}
	hosts := []string{"genesis.aiii.id", "firewall.aiii.id", "bootstrap.aiii.id"}
	now := time.Now()
	cert := tlsfaulttest.Certificate(t, hosts, now.Add(-time.Hour), now.Add(time.Hour))
	pool := x509.NewCertPool()
	pool.AddCert(cert.Leaf)
	for _, pair := range pairs {
		t.Run(pair.Family, func(t *testing.T) {
			t.Logf("%s; genesis.aiii.id is reached from %s, every other host from %s unless the dial is bound", pair, pair.Other, pair.Listen)
			var standIn testnet.TokenStandIn
			genesis := http.NewServeMux()
			genesis.Handle("/genesis/bundle", standIn.Handler("ring0", []byte("ring0 bytes")))
			genesis.Handle("/genesis/pubkey", standIn.Handler("root key", []byte("root key bytes")))
			firewall := standIn.Handler("ring5", []byte("ring5 bytes"))
			bootstrap := http.NewServeMux()
			bootstrap.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", []byte("key bundle bytes")))
			bootstrap.Handle("/bootstrap", standIn.Handler("packet", []byte("packet bytes")))
			servers := map[string]string{}
			for i, h := range []http.Handler{genesis, firewall, bootstrap} {
				servers[hosts[i]] = serveTLS(t, pair, h, cert)
			}
			dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
				host, _, _ := net.SplitHostPort(addr)
				to, ok := servers[host]
				if !ok {
					return nil, fmt.Errorf("this test dials its stand-ins alone, not %s", addr)
				}
				if _, bound := sourceaddr.Local(ctx); bound {
					return sourceaddr.DialContext(ctx, network, to)
				}
				d := net.Dialer{Timeout: 5 * time.Second}
				if host == "genesis.aiii.id" {
					d.LocalAddr = testnet.TCPAddr(pair.Other)
				}
				return d.DialContext(ctx, network, to)
			}
			transport := &http.Transport{DialContext: dial, TLSClientConfig: &tls.Config{RootCAs: pool}}
			defer transport.CloseIdleConnections()
			savedSeam, savedPause := seam, pause
			seam, pause = &http.Client{Timeout: 5 * time.Second, Transport: transport}, func(time.Duration) {}
			defer func() { seam, pause = savedSeam, savedPause }()
			t.Setenv("AII_GENESIS_CACHE", filepath.Join(t.TempDir(), "genesis-live-v1.json"))

			a, err := load()
			if err == nil {

				if _, gerr := Get(BootstrapURL+"/bootstrap", a.Token); gerr == nil || !strings.Contains(gerr.Error(), "HTTP 402") {
					t.Errorf("the token presented from another address: %v, want HTTP 402", gerr)
				}
			}
			seen := standIn.Seen()
			for _, s := range seen {
				t.Logf("stand-in: %s", s)
			}
			if err != nil {
				t.Fatalf("a cold round: %v", err)
			}
			if string(a.BootstrapPacket) != "packet bytes" || a.Token != "tok-1" {
				t.Fatalf("the round kept packet %q and token %q", a.BootstrapPacket, a.Token)
			}
			other, ring0From := pair.Listen, pair.Other.WithZone("")
			want := []testnet.Seen{
				{What: "ring0", From: ring0From, Verdict: "issued tok-1"},
				{What: "root key", From: ring0From, Verdict: "served"},
				{What: "ring5", From: other, Verdict: "served"},
				{What: "ring5", From: other, Verdict: "served"},
				{What: "ring5", From: other, Verdict: "served"},
				{What: "key bundle", From: other, Verdict: "served"},
				{What: "packet", From: ring0From, Verdict: "accepted"},
				{What: "packet", From: other, Verdict: "refused (402)"},
			}
			if !slices.Equal(seen, want) {
				t.Fatalf("the stand-in saw %v, want %v", seen, want)
			}
		})
	}
}

func serveTLS(t *testing.T, pair testnet.SourcePair, h http.Handler, cert tls.Certificate) string {
	t.Helper()
	l, err := net.ListenTCP("tcp", testnet.TCPAddr(pair.Listen))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(h)
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return l.Addr().String()
}

func TestTheWarmersPacketClientKeepsTheSeamClientsPolicy(t *testing.T) {
	hosts := []string{"genesis.aiii.id", "firewall.aiii.id", "bootstrap.aiii.id"}
	now := time.Now()
	cert := tlsfaulttest.Certificate(t, hosts, now.Add(-time.Hour), now.Add(time.Hour))
	pool := x509.NewCertPool()
	pool.AddCert(cert.Leaf)
	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	var standIn testnet.TokenStandIn
	var pointedTo atomic.Int32
	genesis := http.NewServeMux()
	genesis.Handle("/genesis/bundle", standIn.Handler("ring0", []byte("ring0 bytes")))
	genesis.Handle("/genesis/pubkey", standIn.Handler("root key", []byte("root key bytes")))
	bootstrap := http.NewServeMux()
	bootstrap.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", []byte("key bundle bytes")))
	bootstrap.HandleFunc("/bootstrap", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	})
	bootstrap.HandleFunc("/elsewhere", func(w http.ResponseWriter, _ *http.Request) {
		pointedTo.Add(1)
		_, _ = w.Write([]byte("not the packet"))
	})
	servers := map[string]string{}
	for i, h := range []http.Handler{genesis, standIn.Handler("ring5", []byte("ring5 bytes")), bootstrap} {
		servers[hosts[i]] = serveTLS(t, local, h, cert)
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		to, ok := servers[host]
		if !ok {
			return nil, fmt.Errorf("this test dials its stand-ins alone, not %s", addr)
		}
		return sourceaddr.DialContext(ctx, network, to)
	}}
	defer transport.CloseIdleConnections()
	errNoRedirect := errors.New("the seam client follows no redirect")
	var refused atomic.Int32
	savedSeam, savedPause := seam, pause
	seam = &http.Client{Timeout: 5 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		refused.Add(1)
		return errNoRedirect
	}}
	pause = func(time.Duration) {}
	defer func() { seam, pause = savedSeam, savedPause }()
	t.Setenv("AII_GENESIS_CACHE", filepath.Join(t.TempDir(), "genesis-live-v1.json"))

	_, err := load()
	t.Logf("a cold round: %v; the redirect refused %d time(s); its target asked %d time(s)", err, refused.Load(), pointedTo.Load())
	if !errors.Is(err, errNoRedirect) {
		t.Fatalf("a cold round whose packet is redirected: %v, want the seam client's refusal of the redirect", err)
	}
	if n := pointedTo.Load(); n != 0 {
		t.Fatalf("the redirect's target was asked %d time(s)", n)
	}
}
