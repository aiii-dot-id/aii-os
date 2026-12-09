package genesis

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/sourceaddr"
	"github.com/aiii-dot-id/aii-os/internal/testnet"
)

func TestAnIPv6SourceTheMachineNoLongerHoldsIsUnusableAtThePacketDial(t *testing.T) {
	loopback := netip.IPv6Loopback()
	gone := netip.MustParseAddr("fd00:5eed:a11:6e6e::1")
	held, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("this machine's addresses cannot be listed: %v", err)
	}
	sawLoopback := false
	for _, a := range held {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(ipnet.IP)
		if !ok {
			continue
		}
		switch addr.Unmap() {
		case gone:
			t.Fatalf("precondition: an interface of this machine holds %s, the address this test needs to be held by none", gone)
		case loopback:
			sawLoopback = true
		}
	}
	if !sawLoopback {
		if runtime.GOOS == "linux" {
			t.Fatalf("precondition: no interface of this machine holds %s; on Linux this test runs over IPv6 loopback and does not skip", loopback)
		}
		t.Skipf("no interface of this %s machine holds %s, and this test runs over IPv6 loopback", runtime.GOOS, loopback)
	}
	t.Logf("IPv6: listening on %s; the packet is asked for from %s, then from %s, which no interface holds", loopback, loopback, gone)

	chain := mintedChain(t)
	pair := testnet.SourcePair{Family: "IPv6", Listen: loopback}
	var standIn testnet.TokenStandIn
	ring0URL, stop := pair.Serve(standIn.Handler("ring0", chain.ring0))
	defer stop()
	mux := http.NewServeMux()
	mux.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", chain.keyBundle))
	mux.Handle("/bootstrap", standIn.Handler("packet", chain.packet))
	bootstrapURL, stop := pair.Serve(mux)
	defer stop()
	saved := fetchBackoff
	fetchBackoff = 20 * time.Second
	defer func() { fetchBackoff = saved }()

	c := NewClient(ring0URL, "", bootstrapURL)
	c.SetTrustRootForTest(chain.root)
	ring0, err := c.FetchRing0()
	if err != nil {
		t.Fatalf("Ring 0 over IPv6 loopback: %v", err)
	}
	if ring0.From != loopback {
		t.Fatalf("Ring 0's answer came over %s, want %s", ring0.From, loopback)
	}
	c.SetToken(ring0.Token)

	packet, err := c.FetchBootstrap()
	if err != nil {
		t.Fatalf("the packet, asked for from %s, which this machine holds: %v", loopback, err)
	}
	if packet.Content != chainPacketMarkdown {
		t.Fatalf("the packet that verified is not the stand-in's: %q", packet.Content)
	}
	before := standIn.Seen()

	type dial struct{ network, addr string }
	var mu sync.Mutex
	var dials []dial
	c.given = func(ctx context.Context, network, addr string) (net.Conn, error) {
		mu.Lock()
		dials = append(dials, dial{network, addr})
		mu.Unlock()
		return sourceaddr.DialContext(ctx, network, addr)
	}
	c.issued.from = gone
	c.SetToken(ring0.Token)
	if c.tokenFrom != gone {
		t.Fatalf("precondition: the token is bound to %s, want %s", c.tokenFrom, gone)
	}
	began := time.Now()
	_, err = c.FetchBootstrap()
	took := time.Since(began)
	t.Logf("the packet's fetch from %s, in %s: %v", gone, took, err)
	if !AddressUnusable(err) {
		t.Fatalf("a packet bound to %s, which no interface holds: %v, want AddressUnusable", gone, err)
	}
	var bind *os.SyscallError
	if !errors.As(err, &bind) || bind.Syscall != "bind" {
		t.Fatalf("the packet's fetch from %s failed, but not on the kernel's refusal to bind it: %v", gone, err)
	}
	if took > 10*time.Second {
		t.Fatalf("the unusable address was said after %s: the packet was asked for again", took)
	}
	mu.Lock()
	made := slices.Clone(dials)
	mu.Unlock()
	if len(made) != 1 || made[0].network != "tcp6" || made[0].addr != hostOf(t, bootstrapURL) {
		t.Fatalf("the packet's bound dials after the loss were %+v, want exactly one tcp6 dial to %s", made, hostOf(t, bootstrapURL))
	}
	after := standIn.Seen()
	for _, s := range after[len(before):] {
		t.Logf("stand-in after the loss: %s", s)
		if s.What == "packet" {
			t.Fatalf("the bootstrap host was asked for the packet after its token's address was gone: %s", s)
		}
	}
	wantBefore := []testnet.Seen{
		{What: "ring0", From: loopback, Verdict: "issued tok-1"},
		{What: "key bundle", From: loopback, Verdict: "served"},
		{What: "packet", From: loopback, Verdict: "accepted"},
	}
	if !slices.Equal(before, wantBefore) {
		t.Fatalf("the positive control's stand-in saw %v, want %v", before, wantBefore)
	}
}
