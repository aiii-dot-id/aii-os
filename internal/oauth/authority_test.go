package oauth

import "testing"

func TestParseHTTPSAuthority(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantHost string
		wantPort int
		wantOK   bool
	}{
		{"default port", "https://auth.example/token", "auth.example", 443, true},
		{"explicit 443 matches default", "https://auth.example:443/token", "auth.example", 443, true},
		{"leading zero 0443 matches default", "https://auth.example:0443/token", "auth.example", 443, true},
		{"explicit custom port", "https://auth.example:8443/token", "auth.example", 8443, true},
		{"leading zero custom port", "https://auth.example:008443/token", "auth.example", 8443, true},
		{"uppercase scheme and host normalized", "HTTPS://AUTH.EXAMPLE:8443/token", "auth.example", 8443, true},
		{"ipv6 default port", "https://[::1]/token", "::1", 443, true},
		{"ipv6 explicit port", "https://[::1]:8443/token", "::1", 8443, true},
		{"ipv6 uppercase hex normalized", "https://[2001:DB8::1]:443/token", "2001:db8::1", 443, true},
		{"http scheme refused", "http://auth.example/token", "", 0, false},
		{"http explicit 443 refused", "http://auth.example:443/token", "", 0, false},
		{"http leading zero 0443 refused", "http://auth.example:0443/token", "", 0, false},
		{"http explicit 8443 refused", "http://auth.example:8443/token", "", 0, false},
		{"ftp scheme refused", "ftp://auth.example/token", "", 0, false},
		{"relative path refused", "/v2/token", "", 0, false},
		{"protocol-relative refused", "//auth.example/token", "", 0, false},
		{"empty host with port refused", "https://:443/token", "", 0, false},
		{"empty host refused", "https:///token", "", 0, false},
		{"empty explicit port refused", "https://auth.example:/token", "", 0, false},
		{"ipv6 empty explicit port refused", "https://[::1]:/token", "", 0, false},
		{"port zero refused", "https://auth.example:0/token", "", 0, false},
		{"port above 65535 refused", "https://auth.example:65536/token", "", 0, false},
		{"port 70000 refused", "https://auth.example:70000/token", "", 0, false},
		{"userinfo refused", "https://user@auth.example/token", "", 0, false},
		{"user and password refused", "https://user:pass@auth.example:8443/token", "", 0, false},
		{"empty string refused", "", "", 0, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host, port, ok := ParseHTTPSAuthority(tc.raw)
			if ok != tc.wantOK || host != tc.wantHost || port != tc.wantPort {
				t.Errorf("ParseHTTPSAuthority(%q) = (%q, %d, %v), want (%q, %d, %v)",
					tc.raw, host, port, ok, tc.wantHost, tc.wantPort, tc.wantOK)
			}
		})
	}
}
