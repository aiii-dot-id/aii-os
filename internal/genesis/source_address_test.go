package genesis

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis/sourceaddr"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt/packagetest"
	"github.com/aiii-dot-id/aii-os/internal/testnet"
)

func TestThePacketLeavesFromTheAddressRing0CameFrom(t *testing.T) {
	pairs, missing := testnet.SourcePairs()
	for _, m := range missing {
		t.Logf("not covered on this machine: %s", m)
	}
	if len(pairs) == 0 {
		t.Skip("this machine has no two loopback addresses of one family to leave from")
	}
	chain := mintedChain(t)
	for _, pair := range pairs {
		t.Run(pair.Family, func(t *testing.T) {
			t.Logf("%s; Ring 0 is fetched from %s, every other request leaves from %s unless it is bound", pair, pair.Other, pair.Listen)
			var standIn testnet.TokenStandIn
			ring0URL, stop := pair.Serve(standIn.Handler("ring0", chain.ring0))
			defer stop()
			ring5URL, stop := pair.Serve(standIn.Handler("ring5", nil))
			defer stop()
			mux := http.NewServeMux()
			mux.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", chain.keyBundle))
			mux.Handle("/bootstrap", standIn.Handler("packet", chain.packet))
			bootstrapURL, stop := pair.Serve(mux)
			defer stop()
			ring0Host := hostOf(t, ring0URL)

			c := NewClient(ring0URL, ring5URL, bootstrapURL).WithPatience(1, 0)
			c.SetTrustRootForTest(chain.root)

			transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				d := net.Dialer{Timeout: 5 * time.Second}
				if addr == ring0Host {
					d.LocalAddr = testnet.TCPAddr(pair.Other)
				}
				return d.DialContext(ctx, network, addr)
			}}
			defer transport.CloseIdleConnections()
			c.httpClient.Transport = transport

			ring0, err := c.FetchRing0()
			if err != nil {
				t.Fatalf("Ring 0: %v", err)
			}
			if _, err := c.FetchRing5(); err == nil {
				t.Fatal("precondition: the Ring 5 stand-in serves nothing that verifies")
			}

			other := NewClient("", "", bootstrapURL).WithPatience(1, 0)
			other.SetTrustRootForTest(chain.root)
			other.httpClient.Transport = transport
			other.SetToken(ring0.Token)
			if _, err := other.FetchBootstrap(); !refused402(err) {
				t.Fatalf("the token presented from another address: %v, want a 402", err)
			}

			c.SetToken(ring0.Token)
			packet, err := c.FetchBootstrap()

			seen := standIn.Seen()
			for _, s := range seen {
				t.Logf("stand-in: %s", s)
			}
			if err != nil {
				t.Fatalf("the packet, asked for with its own Ring 0's token: %v", err)
			}
			if packet.Content != chainPacketMarkdown {
				t.Fatalf("the packet that verified is not the stand-in's: %q", packet.Content)
			}
			want := []testnet.Seen{
				{What: "ring0", From: pair.Other.WithZone(""), Verdict: "issued tok-1"},
				{What: "ring5", From: pair.Listen, Verdict: "served"},
				{What: "ring5", From: pair.Listen, Verdict: "served"},
				{What: "ring5", From: pair.Listen, Verdict: "served"},
				{What: "key bundle", From: pair.Listen, Verdict: "served"},
				{What: "packet", From: pair.Listen, Verdict: "refused (402)"},
				{What: "key bundle", From: pair.Listen, Verdict: "served"},
				{What: "packet", From: pair.Other.WithZone(""), Verdict: "accepted"},
			}
			if !slices.Equal(seen, want) {
				t.Fatalf("the stand-in saw %v, want %v", seen, want)
			}
		})
	}
}

func TestThePacketMeetsTheBaseTransportsProxyRefusal(t *testing.T) {
	chain := mintedChain(t)
	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	var standIn testnet.TokenStandIn
	ring0URL, stop := local.Serve(standIn.Handler("ring0", chain.ring0))
	defer stop()
	ring5URL, stop := local.Serve(standIn.Handler("ring5", nil))
	defer stop()
	mux := http.NewServeMux()
	mux.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", chain.keyBundle))
	mux.Handle("/bootstrap", standIn.Handler("packet", chain.packet))
	bootstrapURL, stop := local.Serve(mux)
	defer stop()
	refusedHere := errors.New("the packet's path is refused by this test's proxy callback")
	var mu sync.Mutex
	var asked []string
	base := &http.Transport{Proxy: func(r *http.Request) (*url.URL, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.URL.Path)
		if r.URL.Path == "/bootstrap" {
			return nil, refusedHere
		}
		return nil, nil
	}}
	defer base.CloseIdleConnections()

	c := NewClient(ring0URL, ring5URL, bootstrapURL).WithPatience(1, 0)
	c.SetTrustRootForTest(chain.root)
	c.httpClient.Transport = base
	ring0, err := c.FetchRing0()
	if err != nil {
		t.Fatalf("Ring 0: %v", err)
	}
	_, _ = c.FetchRing5()
	c.SetToken(ring0.Token)
	_, err = c.FetchBootstrap()
	seen := standIn.Seen()
	for _, s := range seen {
		t.Logf("stand-in: %s", s)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Logf("the base's callback was asked about %v; the packet's fetch: %v", asked, err)
	if !errors.Is(err, refusedHere) {
		t.Fatalf("the packet's fetch: %v, want the base transport's refusal", err)
	}
	if len(seen) == 0 || seen[len(seen)-1].What != "key bundle" || slices.ContainsFunc(seen, func(s testnet.Seen) bool { return s.What == "packet" }) {
		t.Fatalf("the stand-in saw %v, want the key bundle last and no packet request", seen)
	}
	want := []string{"/genesis/bundle", "/v1/ring5/pubkey.bundle", "/v1/ring5/bundle", "/v1/ring5/manifest", "/bootstrap/pubkey.bundle", "/bootstrap"}
	if !slices.Equal(asked, want) {
		t.Fatalf("the base's callback was asked about %v, want %v", asked, want)
	}
}

func TestAClientNoSeamWasCalledOnDialsThePacketWithSourceaddrsOwnDial(t *testing.T) {
	chain := mintedChain(t)
	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	var standIn testnet.TokenStandIn
	ring0URL, stop := local.Serve(standIn.Handler("ring0", chain.ring0))
	defer stop()
	mux := http.NewServeMux()
	mux.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", chain.keyBundle))
	mux.Handle("/bootstrap", standIn.Handler("packet", chain.packet))
	var connections atomic.Int32
	l, err := net.ListenTCP("tcp", testnet.TCPAddr(local.Listen))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(mux)
	_ = srv.Listener.Close()
	srv.Listener = l
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	bootstrapHost := l.Addr().String()

	var baseDials atomic.Int32
	base := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr == bootstrapHost {
			baseDials.Add(1)
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
	}}
	defer base.CloseIdleConnections()
	c := NewClient(ring0URL, "", srv.URL).WithPatience(1, 0)
	c.SetTrustRootForTest(chain.root)
	c.httpClient.Transport = base
	if c.given != nil {
		t.Fatal("a client no transport was given to has a given dial")
	}
	ring0, err := c.FetchRing0()
	if err != nil {
		t.Fatalf("Ring 0: %v", err)
	}
	c.SetToken(ring0.Token)
	packet, err := c.FetchBootstrap()
	if err != nil {
		t.Fatalf("the packet: %v", err)
	}
	t.Logf("stand-in: %v; the bootstrap host saw %d connection(s), %d of them dialed by the base", standIn.Seen(), connections.Load(), baseDials.Load())
	if packet.Content != chainPacketMarkdown {
		t.Fatalf("the packet that verified is not the stand-in's: %q", packet.Content)
	}
	if b, n := baseDials.Load(), connections.Load(); b != 1 || n != 2 {
		t.Fatalf("the bootstrap host saw %d connection(s), %d dialed by the base: want 2, and 1 (the key bundle's)", n, b)
	}
}

func TestAGoneTokenAddressIsSaidAtOnceAndNotAskedFromAgain(t *testing.T) {
	chain := mintedChain(t)
	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	var standIn testnet.TokenStandIn
	mux := http.NewServeMux()
	mux.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", chain.keyBundle))
	mux.Handle("/bootstrap", standIn.Handler("packet", chain.packet))
	bootstrapURL, stop := local.Serve(mux)
	defer stop()
	saved := fetchBackoff
	fetchBackoff = 20 * time.Second
	defer func() { fetchBackoff = saved }()

	c := NewClient("", "", bootstrapURL)
	c.SetTrustRootForTest(chain.root)
	var dials atomic.Int32
	c.given = func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, &net.OpError{Op: "dial", Net: "tcp4", Err: &os.SyscallError{Syscall: "bind", Err: syscall.EADDRNOTAVAIL}}
	}
	c.token, c.tokenFrom = "tok-1", local.Listen
	began := time.Now()
	_, err := c.FetchBootstrap()
	took := time.Since(began)
	t.Logf("the packet's fetch, in %s, after %d dial(s): %v", took, dials.Load(), err)
	if !AddressUnusable(err) || took > 10*time.Second {
		t.Fatalf("a token address that cannot be bound: %v after %s, want AddressUnusable at once", err, took)
	}
	if n := dials.Load(); n != 1 {
		t.Fatalf("the bound dial was made %d times, want once", n)
	}
	if seen := standIn.Seen(); !slices.Equal(seen, []testnet.Seen{{What: "key bundle", From: local.Listen, Verdict: "served"}}) {
		t.Fatalf("the stand-in saw %v, want the key bundle alone", seen)
	}
}

func TestAnUntouchedClientsPacketTransportStartsFromTheDefaultOne(t *testing.T) {
	c := NewClient("http://127.0.0.1:1", "http://127.0.0.1:1", "http://127.0.0.1:1")
	if c.given != nil || c.httpClient.Transport != nil {
		t.Fatalf("an untouched client holds a given dial (%t) or a transport of its own (%T)", c.given != nil, c.httpClient.Transport)
	}
	def, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		t.Fatalf("the default transport is %T", http.DefaultTransport)
	}
	packet, err := c.boundTo(netip.MustParseAddr("127.0.0.1"))
	if err != nil {
		t.Fatalf("an untouched client's packet transport: %v", err)
	}
	bound, ok := packet.httpClient.Transport.(*http.Transport)
	if !ok || bound == def {
		t.Fatalf("the packet's transport is %T, the default one itself %t: want a copy of it", bound, bound == def)
	}
	defer bound.CloseIdleConnections()
	if bound.MaxIdleConns != def.MaxIdleConns || bound.IdleConnTimeout != def.IdleConnTimeout || bound.TLSHandshakeTimeout != def.TLSHandshakeTimeout ||
		bound.ExpectContinueTimeout != def.ExpectContinueTimeout || bound.ForceAttemptHTTP2 != def.ForceAttemptHTTP2 || (bound.Proxy == nil) != (def.Proxy == nil) {
		t.Fatalf("the packet's transport is not a copy of the default one: idle %d/%d, idle timeout %s/%s, TLS handshake %s/%s, HTTP/2 %t/%t, proxy %t/%t",
			bound.MaxIdleConns, def.MaxIdleConns, bound.IdleConnTimeout, def.IdleConnTimeout, bound.TLSHandshakeTimeout, def.TLSHandshakeTimeout,
			bound.ForceAttemptHTTP2, def.ForceAttemptHTTP2, bound.Proxy != nil, def.Proxy != nil)
	}
	if bound.DialContext == nil || bound.DialTLSContext != nil {
		t.Fatal("the packet's transport has no dial of its own, or a TLS dial that would skip it")
	}
}

func TestABoundHostWithNoAddressOfTheFamilyIsAnAddressThePairCannotUse(t *testing.T) {
	chain := mintedChain(t)
	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	defer SetFetchBackoffForTest(time.Millisecond)()
	for _, tc := range []struct {
		name     string
		dns      *net.DNSError
		unusable bool
	}{
		{"the name has no address of the family", &net.DNSError{Err: "no such host", Name: "bootstrap.test", IsNotFound: true}, true},
		{"the resolver timed out", &net.DNSError{Err: "i/o timeout", Name: "bootstrap.test", IsTimeout: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var standIn testnet.TokenStandIn
			mux := http.NewServeMux()
			mux.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", chain.keyBundle))
			mux.Handle("/bootstrap", standIn.Handler("packet", chain.packet))
			bootstrapURL, stop := local.Serve(mux)
			defer stop()
			c := NewClient("", "", bootstrapURL).WithPatience(1, 0)
			c.SetTrustRootForTest(chain.root)
			c.given = func(context.Context, string, string) (net.Conn, error) {
				return nil, &net.OpError{Op: "dial", Net: "tcp4", Err: tc.dns}
			}
			c.token, c.tokenFrom = "tok-1", local.Listen
			_, err := c.FetchBootstrap()
			t.Logf("the packet's fetch: %v", err)
			if err == nil || AddressUnusable(err) != tc.unusable {
				t.Fatalf("a bound dial whose resolver said %q: %v, AddressUnusable %t, want %t", tc.dns.Err, err, AddressUnusable(err), tc.unusable)
			}
			if seen := standIn.Seen(); !slices.Equal(seen, []testnet.Seen{{What: "key bundle", From: local.Listen, Verdict: "served"}}) {
				t.Fatalf("the stand-in saw %v, want the key bundle alone", seen)
			}
		})
	}
}

type wrapping struct {
	next *http.Transport
	mu   sync.Mutex
	saw  []string
}

func (w *wrapping) RoundTrip(r *http.Request) (*http.Response, error) {
	w.mu.Lock()
	w.saw = append(w.saw, r.URL.Path)
	w.mu.Unlock()
	return w.next.RoundTrip(r)
}

func TestAWrappedTransportIsNeverDroppedForThePacket(t *testing.T) {
	chain := mintedChain(t)
	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	var standIn testnet.TokenStandIn
	ring0URL, stop := local.Serve(standIn.Handler("ring0", chain.ring0))
	defer stop()
	mux := http.NewServeMux()
	mux.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", chain.keyBundle))
	mux.Handle("/bootstrap", standIn.Handler("packet", chain.packet))
	bootstrapURL, stop := local.Serve(mux)
	defer stop()
	w := &wrapping{next: &http.Transport{}}
	defer w.next.CloseIdleConnections()

	c := NewClient(ring0URL, "", bootstrapURL).WithPatience(1, 0)
	c.SetTrustRootForTest(chain.root)
	c.httpClient.Transport = w
	ring0, err := c.FetchRing0()
	if err != nil {
		t.Fatalf("Ring 0: %v", err)
	}
	if !ring0.From.IsValid() {
		t.Fatal("precondition: the wrapped transport's Ring 0 answer reports no connection, so nothing would be bound")
	}
	c.SetToken(ring0.Token)
	_, err = c.FetchBootstrap()
	seen := standIn.Seen()
	w.mu.Lock()
	saw := append([]string(nil), w.saw...)
	w.mu.Unlock()
	t.Logf("stand-in: %v; the wrapper was handed %v; the packet's fetch: %v", seen, saw, err)
	if err == nil {
		t.Fatal("the packet was fetched through a transport that is not the client's")
	}
	if slices.ContainsFunc(seen, func(s testnet.Seen) bool { return s.What == "packet" }) || len(seen) != len(saw) {
		t.Fatalf("the stand-in saw %v and the wrapper was handed %v: a request left without the wrapper", seen, saw)
	}
	unsupported(t, err)
}

func unsupported(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, sourceaddr.ErrUnsupportedTransport) {
		t.Fatalf("the packet's fetch: %v, want sourceaddr.ErrUnsupportedTransport", err)
	}
}

func refused402(err error) bool {
	var refused *StatusError
	return errors.As(err, &refused) && refused.Artifact == "bootstrap" && refused.StatusCode == http.StatusPaymentRequired
}

func hostOf(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Host
}

const chainPacketMarkdown = "A stand-in packet: nothing here is read by an identity."

var minted struct {
	sync.Once
	root                     *publicKeyEnvelope
	ring0, keyBundle, packet []byte
	err                      error
}

type mintedArtifacts struct {
	root                     *publicKeyEnvelope
	ring0, keyBundle, packet []byte
}

func mintedChain(t *testing.T) mintedArtifacts {
	t.Helper()
	minted.Do(func() {
		root, err := packagetest.NewRole("aiii_root_sourceaddr_test", "root")
		if err != nil {
			minted.err = err
			return
		}
		key, err := packagetest.NewRole("aiii_bootstrap_sourceaddr_test", "bootstrap")
		if err != nil {
			minted.err = err
			return
		}
		minted.root = root.Env
		if minted.ring0, err = root.Sign("ring0.bundle", map[string]any{
			"laws": "A stand-in for an address test: not a constitution.", "purpose": "address test",
			"ring0_version": 1, "ordinal": 1, "timestamp": time.Now().Unix(),
		}); err != nil {
			minted.err = err
			return
		}
		if minted.keyBundle, err = root.Sign("bootstrap.pubkey", key.Env); err != nil {
			minted.err = err
			return
		}
		minted.packet, minted.err = key.Sign("bootstrap.packet", map[string]any{"kind": "bootstrap", "bootstrap_markdown": chainPacketMarkdown})
	})
	if minted.err != nil {
		t.Fatalf("mint the throwaway chain: %v", minted.err)
	}
	return mintedArtifacts{minted.root, minted.ring0, minted.keyBundle, minted.packet}
}
