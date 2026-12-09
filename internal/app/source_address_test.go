package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/genesis"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesislive"
	"github.com/aiii-dot-id/aii-os/internal/genesis/genesistest"
	"github.com/aiii-dot-id/aii-os/internal/genesis/sourceaddr"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/testnet"
)

func TestTheFirstBootAsksForThePacketFromTheAddressRing0CameFrom(t *testing.T) {
	pairs, missing := testnet.SourcePairs()
	for _, m := range missing {
		t.Logf("not covered on this machine: %s", m)
	}
	if len(pairs) == 0 {
		t.Skip("this machine has no two loopback addresses of one family to leave from")
	}
	root := genesistest.NewRoot(t)
	live, err := genesislive.Fetch()
	if err != nil {
		t.Fatalf("Ring 5 comes from the real servers: %v", err)
	}
	keyBundle, packet, prompt := root.BootstrapArtifacts(t)
	saved := foundingBackoff
	foundingBackoff = func(int) time.Duration { return 0 }
	t.Cleanup(func() { foundingBackoff = saved })
	t.Cleanup(genesis.SetFetchBackoffForTest(time.Millisecond))
	for _, pair := range pairs {
		t.Run(pair.Family, func(t *testing.T) {
			t.Logf("%s; the genesis host is reached from %s, every other host from %s unless the dial is bound", pair, pair.Other, pair.Listen)
			logs := logsink.CaptureForTest(t)
			var standIn testnet.TokenStandIn
			genesisURL, stop := pair.Serve(standIn.Handler("ring0", root.Ring0Bundle(t)))
			defer stop()
			firewall := http.NewServeMux()
			firewall.Handle("/v1/ring5/pubkey.bundle", standIn.Handler("ring5", live.Ring5PubkeyBundle))
			firewall.Handle("/v1/ring5/bundle", standIn.Handler("ring5", live.Ring5Bundle))
			firewall.Handle("/v1/ring5/manifest", standIn.Handler("ring5", live.Ring5Manifest))
			firewallURL, stop := pair.Serve(firewall)
			defer stop()
			bootstrap := http.NewServeMux()
			bootstrap.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", keyBundle))
			bootstrap.Handle("/bootstrap", standIn.Handler("packet", packet))
			bootstrapURL, stop := pair.Serve(bootstrap)
			defer stop()
			u, err := url.Parse(genesisURL)
			if err != nil {
				t.Fatal(err)
			}
			transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				if _, bound := sourceaddr.Local(ctx); bound {
					return sourceaddr.DialContext(ctx, network, addr)
				}
				d := net.Dialer{Timeout: 5 * time.Second}
				if addr == u.Host {
					d.LocalAddr = testnet.TCPAddr(pair.Other)
				}
				return d.DialContext(ctx, network, addr)
			}}
			defer transport.CloseIdleConnections()

			a := firstbootApp(t, t.TempDir())
			a.ring0Content, a.ring5Content, a.bootstrapText = "", "", ""
			a.genesisClient = genesis.NewClient(genesisURL, firewallURL, bootstrapURL)
			a.genesisClient.SetTransportForTest(transport)
			limited := a.fetchFoundingArtifacts(Config{})

			seen := standIn.Seen()
			for _, s := range seen {
				t.Logf("stand-in: %s", s)
			}
			t.Logf("outcome: Ring 0 verified %t, Ring 5 verified %t, packet verified %t, limited %v", a.ring0Content != "", a.ring5Content != "", a.bootstrapText != "", limited)
			if a.ring0Content == "" || a.ring5Content == "" || a.bootstrapText != prompt || limited != nil {
				t.Fatalf("the first boot did not verify all three founding artifacts:\n%s", logs)
			}
			ring0From, other := pair.Other.WithZone(""), pair.Listen
			want := []testnet.Seen{
				{What: "ring0", From: ring0From, Verdict: "issued tok-1"},
				{What: "ring5", From: other, Verdict: "served"},
				{What: "ring5", From: other, Verdict: "served"},
				{What: "ring5", From: other, Verdict: "served"},
				{What: "key bundle", From: other, Verdict: "served"},
				{What: "packet", From: ring0From, Verdict: "accepted"},
			}
			if !slices.Equal(seen, want) {
				t.Fatalf("the stand-in saw %v, want %v", seen, want)
			}
			if logs.Contains("refused the genesis token") || logs.Contains("staged again") {
				t.Fatalf("a pair whose packet left from its Ring 0's address was staged again:\n%s", logs)
			}

			picked := genesis.NewClient("", "", bootstrapURL).WithPatience(1, 0)
			picked.SetTransportForTest(transport)
			picked.SetToken("tok-1")
			_, err = picked.FetchBootstrap()
			var refused *genesis.StatusError
			if !errors.As(err, &refused) || refused.StatusCode != http.StatusPaymentRequired {
				t.Fatalf("the token presented from %s: %v, want a 402", other, err)
			}
			if last := standIn.Seen(); last[len(last)-1] != (testnet.Seen{What: "packet", From: other, Verdict: "refused (402)"}) {
				t.Fatalf("the stand-in's last decision: %v", last[len(last)-1])
			}
		})
	}
}

func TestARequestToAPlatformServerIsRefusedBeforeAnyDialTheBoundPacketsToo(t *testing.T) {
	ctx := context.WithValue(t.Context(), platformControl{}, true)
	var standIn testnet.TokenStandIn
	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	genesisURL, stop := local.Serve(standIn.Handler("ring0", genesistest.NewRoot(t).Ring0Bundle(t)))
	defer stop()

	dialsBefore, _ := platformDials()
	refusedBefore := platformControlRefusals.Load()
	c := genesis.NewClient(genesisURL, "", "https://bootstrap.aiii.id").WithPatience(1, 0).WithLifetime(ctx)
	ring0, err := c.FetchRing0()
	if err != nil {
		t.Fatalf("Ring 0 from the stand-in: %v", err)
	}
	c.SetToken(ring0.Token)
	_, err = c.FetchBootstrap()
	dialsAfter, _ := platformDials()
	t.Logf("the client's request to bootstrap.aiii.id: %v", err)
	if !errors.Is(err, errPlatformDial) || !strings.Contains(err.Error(), "https://bootstrap.aiii.id/bootstrap/pubkey.bundle") {
		t.Fatalf("the client's request to the platform's bootstrap host: %v, want the request guard's refusal, naming it", err)
	}
	if got := platformControlRefusals.Load(); got != refusedBefore+1 || dialsAfter != dialsBefore {
		t.Fatalf("the request guard refused %d, and the dial guard %d: want the request refused before any dial", got-refusedBefore, dialsAfter-dialsBefore)
	}

	for _, host := range []string{"bootstrap.aiii.id", "BOOTSTRAP.aiii.id", "bootstrap.aiii.id."} {
		var dialed atomic.Int32
		bound, err := sourceaddr.Transport(nil, func(context.Context, string, string) (net.Conn, error) {
			dialed.Add(1)
			return nil, errors.New("this control dials nothing")
		}, ring0.From)
		if err != nil {
			t.Fatalf("the packet's transport on the default one: %v", err)
		}
		before := platformControlRefusals.Load()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/bootstrap", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Genesis-Token", ring0.Token)
		resp, err := (&http.Client{Transport: bound}).Do(req)
		if resp != nil {
			resp.Body.Close()
		}
		bound.CloseIdleConnections()
		t.Logf("the packet's request to %s: %v", host, err)
		if !errors.Is(err, errPlatformDial) || !strings.Contains(err.Error(), "https://"+host+"/bootstrap") {
			t.Fatalf("the packet's request to %s: %v, want the request guard's refusal, naming it as spelled", host, err)
		}
		if got := platformControlRefusals.Load(); got != before+1 || dialed.Load() != 0 {
			t.Fatalf("%s: the request guard refused %d and the dial was made %d times: want one refusal and no dial", host, got-before, dialed.Load())
		}
	}
	if seen := standIn.Seen(); len(seen) != 1 || seen[0].What != "ring0" {
		t.Fatalf("the stand-in saw %v, want the one Ring 0 request", seen)
	}
}

func TestABoundPacketHostWithNoAddressOfTheFamilyIsStagedAgain(t *testing.T) {
	root := genesistest.NewRoot(t)
	keyBundle, packet, prompt := root.BootstrapArtifacts(t)
	saved := foundingBackoff
	foundingBackoff = func(int) time.Duration { return 0 }
	t.Cleanup(func() { foundingBackoff = saved })
	t.Cleanup(genesis.SetFetchBackoffForTest(time.Millisecond))
	logs := logsink.CaptureForTest(t)

	local := testnet.SourcePair{Family: "IPv4", Listen: netip.MustParseAddr("127.0.0.1")}
	var standIn testnet.TokenStandIn
	genesisURL, stop := local.Serve(standIn.Handler("ring0", root.Ring0Bundle(t)))
	defer stop()
	bootstrap := http.NewServeMux()
	bootstrap.Handle("/bootstrap/pubkey.bundle", standIn.Handler("key bundle", keyBundle))
	bootstrap.Handle("/bootstrap", standIn.Handler("packet", packet))
	bootstrapURL, stop := local.Serve(bootstrap)
	defer stop()
	var boundDials atomic.Int32
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if _, bound := sourceaddr.Local(ctx); bound {
			boundDials.Add(1)
			if issued := slices.IndexFunc(standIn.Seen(), func(s testnet.Seen) bool { return s.Verdict == "issued tok-2" }); issued < 0 {
				return nil, &net.OpError{Op: "dial", Net: network, Err: &net.DNSError{Err: "no such host", Name: addr, IsNotFound: true}}
			}
			return sourceaddr.DialContext(ctx, network, addr)
		}
		return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr)
	}}
	defer transport.CloseIdleConnections()

	a := firstbootApp(t, t.TempDir())
	a.ring0Content, a.bootstrapText = "", ""
	a.genesisClient = genesis.NewClient(genesisURL, "", bootstrapURL)
	a.genesisClient.SetTransportForTest(transport)
	limited := a.fetchFoundingArtifacts(Config{})

	seen := standIn.Seen()
	for _, s := range seen {
		t.Logf("stand-in: %s", s)
	}
	t.Logf("outcome: Ring 0 verified %t, packet verified %t, limited %v; %d bound dial(s)", a.ring0Content != "", a.bootstrapText != "", limited, boundDials.Load())
	if a.ring0Content == "" || a.bootstrapText != prompt || limited != nil {
		t.Fatalf("the first boot did not verify the pair after staging it again:\n%s", logs)
	}
	want := []testnet.Seen{
		{What: "ring0", From: local.Listen, Verdict: "issued tok-1"},
		{What: "key bundle", From: local.Listen, Verdict: "served"},
		{What: "ring0", From: local.Listen, Verdict: "issued tok-2"},
		{What: "key bundle", From: local.Listen, Verdict: "served"},
		{What: "packet", From: local.Listen, Verdict: "accepted"},
	}
	if !slices.Equal(seen, want) {
		t.Fatalf("the stand-in saw %v, want %v", seen, want)
	}
	if !logs.Contains("could not be asked for from the address RING0 came over") || !logs.Contains("again over IPv4 alone, attempt 2 of 3") || logs.Contains("attempt 3 of 3") {
		t.Fatalf("the log does not say the address could not be used and the pair was staged again over IPv4:\n%s", logs)
	}
}
