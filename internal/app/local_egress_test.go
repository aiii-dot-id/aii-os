package app

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/broker"
)

func TestRefuseOwnIsPreciseNotBlanket(t *testing.T) {
	own := map[int]bool{8181: true}
	mine := []net.IP{net.ParseIP("192.0.2.6"), net.ParseIP("fe80::1")}
	for _, c := range []struct {
		ip   string
		port int
		want bool
	}{
		{"127.0.0.1", 8181, true},
		{"::1", 8181, true},
		{"192.0.2.6", 8181, true},
		{"192.0.2.6", 8123, false},       // another port on this host: not the identity's
		{"192.168.1.50", 8181, false},    // the same port on another device: not this host
		{"127.0.0.1", 11434, false},      // loopback, another port: a local model
		{"169.254.169.254", 8181, false}, // not this host either; the guard refuses it on its own
	} {
		if got := refuseOwn(net.ParseIP(c.ip), c.port, own, mine, nil); got != c.want {
			t.Fatalf("%s:%d refused=%v, want %v", c.ip, c.port, got, c.want)
		}
	}
	if refuseOwn(net.ParseIP("127.0.0.1"), 8181, nil, mine, nil) {
		t.Fatal("with no listener of its own the identity refuses nothing")
	}
	enumErr := errors.New("netlink permission denied")
	if !refuseOwn(net.ParseIP("192.0.2.6"), 8181, own, nil, enumErr) {
		t.Fatal("own port must fail closed when host interface enumeration returns an error")
	}
	if refuseOwn(net.ParseIP("192.0.2.6"), 8123, own, nil, enumErr) {
		t.Fatal("unrelated port must stay reachable when host interface enumeration returns an error")
	}
	if refuseOwn(net.ParseIP("192.0.2.6"), 8181, nil, nil, enumErr) {
		t.Fatal("with no listener of its own, enumeration error refuses nothing")
	}
}

// The page shows the local list and the consent beside the grant.
func TestPluginGrantViewCarriesTheLocalList(t *testing.T) {
	v := pluginGrantView(broker.Grant{Local: []string{"192.168.1.10:8123", "homeassistant.local:*"}, PlaintextCredentials: true, Hosts: []string{"api.example.test:443"}})
	if len(v.Local) != 2 || v.Local[1] != "homeassistant.local:*" || !v.PlaintextCredentials || len(v.Hosts) != 1 {
		t.Fatalf("view: %+v", v)
	}
}

func setHostAddrsFuncForTest(t *testing.T, fn func() ([]net.Addr, error)) {
	t.Helper()
	hostAddrsCache.mu.Lock()
	prevFn := hostAddrsCache.fn
	hostAddrsCache.fn = fn
	hostAddrsCache.at = time.Time{}
	hostAddrsCache.list = nil
	hostAddrsCache.mu.Unlock()
	t.Cleanup(func() {
		hostAddrsCache.mu.Lock()
		hostAddrsCache.fn = prevFn
		hostAddrsCache.at = time.Time{}
		hostAddrsCache.list = nil
		hostAddrsCache.mu.Unlock()
	})
}

// H11-h-mobile-11 (D439.3, codex 205238Z): when net.InterfaceAddrs fails
// (e.g. Android 11+ SELinux netlink denial), own-port checks fail closed on
// the affected call rather than letting traffic reach this host's LAN IP.
// Unrelated ports stay reachable during the error, recovery is immediate on
// the next successful enumeration without waiting for hostAddrsTTL, and a
// same-port LAN peer becomes reachable again once enumeration succeeds.
func TestHostAddrsErrorFailsClosedAndRecovers(t *testing.T) {
	own := map[int]bool{8181: true}
	hostIP := net.ParseIP("192.0.2.6")
	peerIP := net.ParseIP("192.168.1.50")

	var failing atomic.Bool
	failing.Store(true)
	var calls atomic.Int32

	setHostAddrsFuncForTest(t, func() ([]net.Addr, error) {
		calls.Add(1)
		if failing.Load() {
			return nil, errors.New("route ip+net: netlinkrib: permission denied")
		}
		return []net.Addr{
			&net.IPNet{IP: hostIP, Mask: net.CIDRMask(24, 32)},
			&net.IPNet{IP: net.ParseIP("fe80::1"), Mask: net.CIDRMask(64, 128)},
		}, nil
	})

	// 1. Fail-closed on the affected call when enumeration fails.
	if !refuseOwnAtHost(hostIP, 8181, own) {
		t.Fatalf("own host IP %s:8181 was allowed while InterfaceAddrs failed; want fail-closed refusal", hostIP)
	}
	if !refuseOwnAtHost(peerIP, 8181, own) {
		t.Fatalf("same-port IP %s:8181 was allowed while InterfaceAddrs failed; want fail-closed refusal", peerIP)
	}
	if !refuseOwnAtHost(net.ParseIP("127.0.0.1"), 8181, own) {
		t.Fatal("loopback 127.0.0.1:8181 must stay refused while InterfaceAddrs fails")
	}
	// Each own-port call during failure must retry (no negative caching).
	if got := calls.Load(); got < 2 {
		t.Fatalf("InterfaceAddrs calls during failure = %d, want >= 2 (no negative caching)", got)
	}

	// 2. Unrelated ports remain reachable even while InterfaceAddrs fails.
	if refuseOwnAtHost(hostIP, 8123, own) {
		t.Fatalf("unrelated port %s:8123 was refused during InterfaceAddrs failure; want reachable", hostIP)
	}
	if refuseOwnAtHost(peerIP, 8123, own) {
		t.Fatalf("unrelated port %s:8123 was refused during InterfaceAddrs failure; want reachable", peerIP)
	}

	// 3. Immediate error-to-success recovery without waiting for hostAddrsTTL:
	//    same-port LAN peer is reachable again, while this host's own IP stays refused.
	callsBeforeRecovery := calls.Load()
	failing.Store(false)

	if refuseOwnAtHost(peerIP, 8181, own) {
		t.Fatalf("same-port LAN peer %s:8181 stayed refused after InterfaceAddrs recovered; want reachable", peerIP)
	}
	if got := calls.Load(); got != callsBeforeRecovery+1 {
		t.Fatalf("InterfaceAddrs calls after recovery = %d, want %d", got, callsBeforeRecovery+1)
	}
	if !refuseOwnAtHost(hostIP, 8181, own) {
		t.Fatalf("own host IP %s:8181 was allowed after InterfaceAddrs recovered; want refused", hostIP)
	}
	if got := calls.Load(); got != callsBeforeRecovery+1 {
		t.Fatalf("successful InterfaceAddrs list was not cached within TTL: calls = %d, want %d", got, callsBeforeRecovery+1)
	}
	if refuseOwnAtHost(hostIP, 8123, own) {
		t.Fatalf("unrelated port %s:8123 was refused after recovery; want reachable", hostIP)
	}
}

// codex 211634Z: a successful InterfaceAddrs returning zero usable IPs must
// not be cached for hostAddrsTTL, so an interface appearing immediately
// afterward is picked up on the next lookup and refused on own ports.
func TestHostAddrsEmptySuccessReenumeratesImmediately(t *testing.T) {
	own := map[int]bool{8181: true}
	hostIP := net.ParseIP("192.0.2.6")
	peerIP := net.ParseIP("192.168.1.50")

	var populated atomic.Bool
	var calls atomic.Int32

	setHostAddrsFuncForTest(t, func() ([]net.Addr, error) {
		calls.Add(1)
		if !populated.Load() {
			return []net.Addr{}, nil
		}
		return []net.Addr{
			&net.IPNet{IP: hostIP, Mask: net.CIDRMask(24, 32)},
		}, nil
	})

	// 1. Empty success: no error, no host IPs yet.
	if refuseOwnAtHost(hostIP, 8181, own) {
		t.Fatalf("empty InterfaceAddrs unexpectedly refused %s:8181", hostIP)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls after empty success = %d, want 1", got)
	}

	// 2. Interface appears immediately (within hostAddrsTTL): must re-enumerate
	//    and refuse the newly local IP while keeping same-port LAN peers reachable.
	populated.Store(true)
	if !refuseOwnAtHost(hostIP, 8181, own) {
		t.Fatalf("newly local host IP %s:8181 was allowed after empty-success cached for TTL; want refused", hostIP)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls after empty-to-populated transition = %d, want 2 (empty success must not be cached)", got)
	}
	if refuseOwnAtHost(peerIP, 8181, own) {
		t.Fatalf("same-port LAN peer %s:8181 was refused after populated enumeration; want reachable", peerIP)
	}
	// 3. Populated list IS cached within TTL.
	if got := calls.Load(); got != 2 {
		t.Fatalf("populated list was not cached within TTL: calls = %d, want 2", got)
	}
}

func TestHostAddrsConcurrentFailureAndRecovery(t *testing.T) {
	own := map[int]bool{8181: true}
	hostIP := net.ParseIP("192.0.2.6")
	peerIP := net.ParseIP("192.168.1.50")

	var failing atomic.Bool
	failing.Store(true)

	setHostAddrsFuncForTest(t, func() ([]net.Addr, error) {
		if failing.Load() {
			return nil, errors.New("permission denied")
		}
		return []net.Addr{
			&net.IPNet{IP: hostIP, Mask: net.CIDRMask(24, 32)},
		}, nil
	})

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				if id == 0 && i == 20 {
					failing.Store(false)
				}
				if !refuseOwnAtHost(hostIP, 8181, own) {
					t.Errorf("host IP %s:8181 allowed during concurrent check", hostIP)
					return
				}
				if refuseOwnAtHost(peerIP, 8123, own) {
					t.Errorf("unrelated port %s:8123 refused during concurrent check", peerIP)
					return
				}
				_ = refuseOwnAtHost(peerIP, 8181, own)
			}
		}(g)
	}
	wg.Wait()
}
