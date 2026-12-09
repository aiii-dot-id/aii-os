package broker

import (
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/firewall"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

func httpMethodOf(op string) string {
	switch op {
	case opHTTPGet:
		return http.MethodGet
	case opHTTPPost:
		return http.MethodPost
	case opHTTPPut:
		return http.MethodPut
	case opHTTPPatch:
		return http.MethodPatch
	case opHTTPDelete:
		return http.MethodDelete
	}
	return ""
}

func forbiddenRequestHeader(name string) bool {
	switch strings.ToLower(name) {
	case "authorization", "proxy-authorization", "host", "content-length", "transfer-encoding", "connection", "cookie", "set-cookie", "upgrade", "te", "trailer", "user-agent":
		return true
	}
	return strings.HasPrefix(strings.ToLower(name), "proxy-")
}

func validHeaderToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

func (b *Binding) scopeDenies(op, capability string) ([]byte, bool) {
	sc := b.scope.Load()
	if sc == nil {
		return nil, false
	}
	if !effectsAllow(sc.Effects, op) {
		r, _ := errorReply(rpcForbidden,
			fmt.Sprintf("operation %s declares effects %s; %s is outside that class", sc.Operation, sc.Effects, op),
			&errorData{ReasonCode: reasonPolicyDeny, DeniedAt: deniedAtCapEval})
		return r, true
	}
	if sc.Declared && capability != "" {
		for _, c := range sc.Capabilities {
			if c == capability {
				return nil, false
			}
		}
		r, _ := errorReply(rpcForbidden,
			fmt.Sprintf("operation %s did not declare %s among its capabilities", sc.Operation, capability),
			&errorData{ReasonCode: reasonNotInEnvelope, DeniedAt: deniedAtCapEval})
		return r, true
	}
	return nil, false
}

func (b *Binding) scopeDeniesNet(host string, port int) ([]byte, bool) {
	sc := b.scope.Load()
	if sc == nil || !sc.Declared {
		return nil, false
	}
	if anyScopeMatches(netEnvelopeScopes(sc.Capabilities), host, port) {
		return nil, false
	}
	r, _ := errorReply(rpcForbidden,
		fmt.Sprintf("operation %s did not declare %s:%s:%d among its capabilities", sc.Operation, capNetOutbound, host, port),
		&errorData{ReasonCode: reasonNotInEnvelope, DeniedAt: deniedAtCapEval})
	return r, true
}

func localTarget(host string, port int, scopes []firewall.LocalScope) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return firewall.IsLocalIP(ip.Unmap().AsSlice())
	}
	for _, s := range scopes {
		if s.CoversName(host, port) {
			return true
		}
	}
	return false
}

func (b *Binding) envelopeHas(capability string) bool {
	return slices.Contains(b.envelope, capability)
}

func (b *Binding) scopeDeniesLocal() ([]byte, bool) {
	sc := b.scope.Load()
	if sc == nil || !sc.Declared {
		return nil, false
	}
	for _, c := range sc.Capabilities {
		if c == capNetLocal {
			return nil, false
		}
	}
	r, _ := errorReply(rpcForbidden,
		fmt.Sprintf("operation %s did not declare %s among its capabilities", sc.Operation, capNetLocal),
		&errorData{ReasonCode: reasonNotInEnvelope, DeniedAt: deniedAtCapEval})
	return r, true
}
