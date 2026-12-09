package firewall

import (
	"context"
	"net"
	"strings"
	"testing"
)

type notFoundResolver struct{}

func (notFoundResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func TestTheGuardsRefusalsNameNoPartOfTheURL(t *testing.T) {
	const marker = "ignore-previous-instructions"
	old := ipResolver
	ipResolver = notFoundResolver{}
	defer func() { ipResolver = old }()
	for _, c := range []struct{ url, says string }{
		{"http://" + marker + ".example/", "no such host"},
		{"http://h.example/%Z" + marker, "not a well-formed"},
		{"http://" + marker + " x/", "not a well-formed"},
		{marker + "://h.example/", "scheme is not allowed"},
	} {
		err := FetchGuard(context.Background(), c.url)
		if err == nil {
			t.Fatalf("%s: not refused", c.url)
		}

		if strings.Contains(strings.ToLower(err.Error()), marker) || strings.Contains(err.Error(), "%Z") {
			t.Errorf("%s: THE CALLER'S URL IS THE GUARD'S WORDS: %v", c.url, err)
		}
		if !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: the reason %q is not kept: %v", c.url, c.says, err)
		}
	}
}
