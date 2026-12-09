package app

import (
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const hostAddrsTTL = time.Minute

var hostAddrsCache struct {
	mu   sync.Mutex
	at   time.Time
	list []net.IP
	fn   func() ([]net.Addr, error)
}

func hostAddrs() ([]net.IP, error) {
	hostAddrsCache.mu.Lock()
	defer hostAddrsCache.mu.Unlock()
	if time.Since(hostAddrsCache.at) < hostAddrsTTL && len(hostAddrsCache.list) > 0 {
		return hostAddrsCache.list, nil
	}
	fn := hostAddrsCache.fn
	if fn == nil {
		fn = net.InterfaceAddrs
	}
	addrs, err := fn()
	if err != nil {
		hostAddrsCache.at = time.Time{}
		hostAddrsCache.list = nil
		return nil, err
	}
	var out []net.IP
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP != nil {
			out = append(out, n.IP)
		}
	}
	hostAddrsCache.at, hostAddrsCache.list = time.Now(), out
	return out, nil
}

func (a *App) ownPorts() map[int]bool {
	out := map[int]bool{}
	if a.dashboard == nil {
		return out
	}
	if _, p, err := net.SplitHostPort(a.dashboard.BoundAddr()); err == nil {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			out[n] = true
		}
	}
	return out
}

func (a *App) ownListener(ip net.IP, port int) bool {
	return refuseOwnAtHost(ip, port, a.ownPorts())
}

func refuseOwnAtHost(ip net.IP, port int, ownPorts map[int]bool) bool {
	if !ownPorts[port] {
		return false
	}
	addrs, err := hostAddrs()
	return refuseOwn(ip, port, ownPorts, addrs, err)
}

func refuseOwn(ip net.IP, port int, ownPorts map[int]bool, addrs []net.IP, addrsErr error) bool {
	if !ownPorts[port] {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if addrsErr != nil {
		return true
	}
	for _, own := range addrs {
		if own.Equal(ip) {
			return true
		}
	}
	return false
}

func (a *App) applyLocalFetch(cfg Config, reg interface {
	SetLocalFetch([]string, func(net.IP, int) bool) []string
}) {
	if reg == nil {
		return
	}
	rejected := reg.SetLocalFetch(cfg.Tools.LocalHosts, a.ownListener)
	if len(rejected) > 0 {
		logsink.Warn("config.refusal", "tools.local_hosts entries ignored: %s", strings.Join(rejected, "; "))
	} else if n := len(cfg.Tools.LocalHosts); n > 0 {
		logsink.Warn("config.decision", "web_fetch may reach %d local device(s) the operator named (tools.local_hosts)", n)
	}
}
