package llm

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const capBusy = `{"error":{"message":"the server is busy","type":"server_error"}}`

type budgetServer struct {
	mu     sync.Mutex
	bodies []string
	srv    *httptest.Server
}

func newBudgetServer(t *testing.T, reply func(n int, body string) (int, string)) *budgetServer {
	s := &budgetServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("a request that does not read: %v", err)
		}
		s.mu.Lock()
		s.bodies = append(s.bodies, string(raw))
		n := len(s.bodies)
		s.mu.Unlock()
		status, text := reply(n, string(raw))
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(text))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *budgetServer) sent() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

func capField(body string) string {
	switch {
	case strings.Contains(body, `"max_tokens"`) && !strings.Contains(body, `"max_completion_tokens"`):
		return "max_tokens"
	case strings.Contains(body, `"max_completion_tokens"`) && !strings.Contains(body, `"max_tokens"`):
		return "max_completion_tokens"
	}
	return "both or neither"
}

func capFields(bodies []string) string {
	var names []string
	for _, b := range bodies {
		names = append(names, capField(b))
	}
	return strings.Join(names, ", ")
}

func budgetClient(url string, retries int) *Client {
	return New(&ClientConfig{Entry: "Vendor Entry", Endpoint: url, APIKey: "k", Model: "gpt-new", Provider: "openai", Retries: retries,
		RetryBackoffMS: 1, TimeoutSeconds: 5, MaxOutputTokens: 1234, CapFieldRetry: CapFieldNoModelRow})
}

func TestTheCorrectedBodyIsTriedAgainWithinTheRetries(t *testing.T) {
	s := newBudgetServer(t, func(n int, body string) (int, string) {
		switch {
		case capField(body) == "max_tokens":
			return http.StatusBadRequest, capRefusal("max_tokens")
		case n == 2:
			return http.StatusServiceUnavailable, capBusy
		}
		return http.StatusOK, capAnswer
	})
	client := budgetClient(s.srv.URL, 0)
	if err := ask(t, client); err != nil {
		t.Fatalf("the corrected body's retry was answered, so the call is: %v", err)
	}
	got := s.sent()
	if len(got) != 3 || capFields(got) != "max_tokens, max_completion_tokens, max_completion_tokens" {
		t.Fatalf("%d POSTs (%s); want the refused one, the corrected body and its one retry", len(got), capFields(got))
	}
	if got[1] != got[2] {
		t.Fatalf("the retry sent other bytes than the corrected body: one body, tried again as itself")
	}
	if err := ask(t, client); err != nil {
		t.Fatal(err)
	}
	if got = s.sent(); len(got) != 4 || capField(got[3]) != "max_completion_tokens" {
		t.Fatalf("the field was learned on the retried body's 200, so the next call starts with it: %s", capFields(got))
	}
}

func TestASpentRetryBudgetOnTheCorrectedBodyLearnsNothing(t *testing.T) {
	s := newBudgetServer(t, func(n int, body string) (int, string) {
		if capField(body) == "max_tokens" {
			return http.StatusBadRequest, capRefusal("max_tokens")
		}
		return http.StatusServiceUnavailable, capBusy
	})
	client := budgetClient(s.srv.URL, 0)
	err := ask(t, client)
	var busy *HTTPError
	if !errors.As(err, &busy) || busy.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("want the corrected body's own 503 returned: %v", err)
	}
	got := s.sent()
	if capFields(got) != "max_tokens, max_completion_tokens, max_completion_tokens" {
		t.Fatalf("POSTs in the failed call: %s; want the refused one, then the corrected body and its one retry, and no further max_tokens", capFields(got))
	}
	_ = ask(t, client)
	if got = s.sent(); len(got) < 4 || capField(got[3]) != "max_tokens" {
		t.Fatalf("nothing was learned, so the next call starts with max_tokens: %s", capFields(got))
	}
}

func TestWithNoRetriesTheCorrectedBodyIsSentOnce(t *testing.T) {
	s := newBudgetServer(t, func(n int, body string) (int, string) {
		if capField(body) == "max_tokens" {
			return http.StatusBadRequest, capRefusal("max_tokens")
		}
		return http.StatusServiceUnavailable, capBusy
	})
	client := budgetClient(s.srv.URL, -1)
	err := ask(t, client)
	var busy *HTTPError
	if !errors.As(err, &busy) || busy.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("want the corrected body's own 503 returned: %v", err)
	}
	if got := s.sent(); capFields(got) != "max_tokens, max_completion_tokens" {
		t.Fatalf("POSTs: %s; want exactly the refused one and the corrected body", capFields(got))
	}
	_ = ask(t, client)
	if got := s.sent(); len(got) < 3 || capField(got[2]) != "max_tokens" {
		t.Fatalf("nothing was learned, so the next call starts with max_tokens: %s", capFields(got))
	}
}
