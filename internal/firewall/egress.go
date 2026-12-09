package firewall

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var ErrEgressBlocked = errors.New("egress blocked by policy")

func FetchGuard(ctx context.Context, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("unparseable url: %w", urlCause(err))
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("the url's scheme is not allowed (http/https only)")
	}
	host := u.Hostname()
	if host == "" {
		return fmt.Errorf("url has no host")
	}
	if u.User != nil {
		return fmt.Errorf("credentials in the url are not allowed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !ip.IsGlobalUnicast() || isPrivateIP(ip) {
			return fmt.Errorf("refusing to fetch the url's address, which is not public: %w", ErrEgressBlocked)
		}
		return nil
	}

	ips, err := ipResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return fmt.Errorf("host lookup failed: %w", lookupCause(err))
	}
	addrs := make([]net.IP, len(ips))
	for i, ia := range ips {
		addrs[i] = ia.IP
	}
	for _, ip := range addrs {
		if !ip.IsGlobalUnicast() || isPrivateIP(ip) {
			return fmt.Errorf("refusing to fetch the url's host — it resolves to non-public address %s: %w", ip, ErrEgressBlocked)
		}
	}
	return nil
}

func urlCause(error) error { return errUnparseableURL }

var ErrTooManyRedirects = errors.New("too many redirects")

type RedirectRefused struct{ Err error }

func (e *RedirectRefused) Error() string { return "redirect refused: " + e.Err.Error() }
func (e *RedirectRefused) Unwrap() error { return e.Err }

var errUnparseableURL = errors.New("it is not a well-formed http or https address")

func lookupCause(err error) error {
	var de *net.DNSError
	if errors.As(err, &de) {
		switch {
		case de.IsNotFound:
			return errors.New("no such host")
		case de.IsTimeout:
			return errors.New("the lookup timed out")
		}
		return errors.New(de.Err)
	}
	return err
}

var (
	cgnatNet     = mustCIDR("100.64.0.0/10")
	siteLocalNet = mustCIDR("fec0::/10")
)

func mustCIDR(s string) *net.IPNet {
	_, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	return n
}

func isPrivateIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() ||
		cgnatNet.Contains(ip) || siteLocalNet.Contains(ip)
}

func guardedTransport(dial DialGuard, transport http.RoundTripper) http.RoundTripper {
	if transport != nil {
		return transport
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return guardedDialContext(ctx, network, addr, dial)
	}
	return t
}

type DialGuard func(ctx context.Context, host string, addr netip.AddrPort) error

func URLDialGuard(guard func(context.Context, string) error) DialGuard {
	if guard == nil {
		return nil
	}
	return func(ctx context.Context, _ string, addr netip.AddrPort) error {
		return guard(ctx, "http://"+addr.String()+"/")
	}
}

type ipAddrResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

var ipResolver ipAddrResolver = net.DefaultResolver

func guardedDialContext(ctx context.Context, network, addr string, guard DialGuard) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("guarded dial: %w", err)
	}

	var addrs []net.IPAddr
	if g := pinsFrom(ctx); g != nil {
		if ips, ok := g.Pinned(host); ok {
			for _, ip := range ips {
				addrs = append(addrs, net.IPAddr{IP: ip})
			}
		}
	}
	if addrs == nil {
		addrs, err = ipResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("guarded dial: resolving the url's host: %w", lookupCause(err))
		}
	}
	if len(addrs) == 0 {
		return nil, errors.New("guarded dial: the url's host has no addresses")
	}
	for _, a := range addrs {
		if !a.IP.IsGlobalUnicast() || isPrivateIP(a.IP) {
			if guard == nil || guard(ctx, host, dialAddr(a.IP, port)) != nil {
				return nil, fmt.Errorf("guarded dial: refusing non-public address %s for the url's host: %w", a.IP, ErrEgressBlocked)
			}
		}
	}
	var firstErr error
	for _, a := range addrs {
		c, derr := (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(a.IP.String(), port))
		if derr == nil {
			return c, nil
		}
		if firstErr == nil {
			firstErr = derr
		}
	}
	return nil, firstErr
}

func dialAddr(ip net.IP, port string) netip.AddrPort {
	a, ok := netip.AddrFromSlice(ip)
	p, err := strconv.ParseUint(port, 10, 16)
	if !ok || err != nil {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(a.Unmap(), uint16(p))
}

func GuardedClient(timeout time.Duration, guard func(context.Context, string) error, transport http.RoundTripper) *http.Client {
	if guard == nil {
		guard = FetchGuard
	}
	return GuardedClientDialing(timeout, guard, URLDialGuard(guard), transport)
}

func GuardedClientDialing(timeout time.Duration, guard func(context.Context, string) error, dial DialGuard, transport http.RoundTripper) *http.Client {
	if guard == nil {
		guard = FetchGuard
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: guardedTransport(dial, transport),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return ErrTooManyRedirects
			}
			if err := guard(req.Context(), req.URL.String()); err != nil {

				return &RedirectRefused{Err: err}
			}
			return redirectCarriesNothingOnward(req, via[0])
		},
	}
}

func redirectCarriesNothingOnward(req, first *http.Request) error {
	req.Header.Del("Referer")
	if sameOrigin(req.URL, first.URL) {
		return nil
	}
	if req.Body != nil && req.Body != http.NoBody {
		return http.ErrUseLastResponse
	}
	clear(req.Header)
	return nil
}

func sameOrigin(a, b *url.URL) bool {
	pa, oka := EffectivePort(a)
	pb, okb := EffectivePort(b)
	return oka && okb && pa == pb && strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Hostname(), b.Hostname())
}

func EffectivePort(u *url.URL) (int, bool) {
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return 0, false
		}
		return n, true
	}
	if strings.HasSuffix(u.Host, ":") {
		return 0, false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return 443, true
	case "http":
		return 80, true
	}
	return 0, false
}
