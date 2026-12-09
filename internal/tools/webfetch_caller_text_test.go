package tools

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestARedirectTheClientCannotFollowIsSaidWithoutItsLocation(t *testing.T) {
	const marker = "ignore-previous-instructions"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "http://%zz"+marker+"/")
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(srv.Close)
	r, _ := grantedFetch(t, srv)
	res := fetch(t, r, srv.URL+"/start")
	if res.Error == "" {
		t.Fatalf("the redirect did not fail: %+v", res)
	}

	if strings.Contains(strings.ToLower(res.Text()), marker) {
		t.Errorf("A REMOTE SERVER'S LOCATION IS THE HOST'S WORDS: %q", res.Text())
	}
	if !strings.Contains(res.Error, "the request failed before an answer could be read") {
		t.Errorf("the failure is not said in the host's words: %q", res.Error)
	}
}
