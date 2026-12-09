package dashboard

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestWorkReceiptSpendIsAnAuthenticatedBoundedOperatorRead(t *testing.T) {
	s, get := thinkingServer(t, nil, nil)
	reads := 0
	s.SwapHandler(&WSHandler{ReceiptSpend: func(_ context.Context, identity, source, inc string, ids []string) (map[string]ReceiptSpend, bool, error) {
		reads++
		if identity != "fixture" || source != "recorded" || inc != "disk" || !slices.Equal(ids, []string{"a", "b"}) {
			t.Fatalf("bad lookup: %q %q %q %q", identity, source, inc, ids)
		}
		n := 0
		return map[string]ReceiptSpend{"a": {Tokens: &n, Complete: true}}, true, nil
	}})
	const path = "/interaction/turn-spend?source=recorded&identity=fixture&incarnation=disk"
	const valid = path + "&turn_id=b&turn_id=a&turn_id=b"
	if got := get(valid, func(*http.Request) bool { return false }); got.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", got.Code)
	}
	if got := get(valid, func(r *http.Request) bool { r.Header.Set("Origin", "https://other.example"); return true }); got.Code != http.StatusForbidden {
		t.Fatalf("foreign origin: %d", got.Code)
	}
	for _, bad := range []string{path, path + "&turn_id=", path + strings.Repeat("&turn_id=a", 51)} {
		if got := get(bad, nil); got.Code != http.StatusBadRequest {
			t.Fatalf("unbounded or empty request: %d", got.Code)
		}
	}
	if reads != 0 {
		t.Fatalf("refused requests made %d reads", reads)
	}
	reply := get(valid, nil)
	if reads != 1 || reply.Code != http.StatusOK || strings.TrimSpace(reply.Body.String()) != `{"a":{"tokens":0,"complete":true}}` || reply.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("read %d times: %d %s", reads, reply.Code, reply.Body.String())
	}
}
