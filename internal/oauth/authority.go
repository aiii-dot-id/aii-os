package oauth

import (
	"net/url"
	"strings"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

func ParseHTTPSAuthority(raw string) (host string, port int, ok bool) {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" || u.User != nil {
		return "", 0, false
	}
	host = strings.ToLower(u.Hostname())
	if host == "" {
		return "", 0, false
	}
	port, ok = firewall.EffectivePort(u)
	if !ok {
		return "", 0, false
	}
	return host, port, true
}
