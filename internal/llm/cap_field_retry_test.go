package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func capRefusal(param string) string {
	return `{"error":{"message":"Unsupported parameter: '` + param + `' is not supported with this model.","type":"invalid_request_error","param":"` + param + `","code":"unsupported_parameter"}}`
}

const capAnswer = `{"id":"c","object":"chat.completion","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`

type capServer struct {
	mu   sync.Mutex
	seen []map[string]any
	srv  *httptest.Server
}

func newCapServer(t *testing.T, refuse func(caps map[string]any) string) *capServer {
	s := &capServer{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("a request that does not decode: %v", err)
		}
		caps := map[string]any{}
		for _, k := range []string{"max_tokens", "max_completion_tokens"} {
			if v, ok := body[k]; ok {
				caps[k] = v
			}
		}
		s.mu.Lock()
		s.seen = append(s.seen, caps)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if refusal := refuse(caps); refusal != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(refusal))
			return
		}
		_, _ = w.Write([]byte(capAnswer))
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *capServer) requests() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]map[string]any(nil), s.seen...)
}

func refusesMaxTokensOnly(caps map[string]any) string {
	if _, ok := caps["max_tokens"]; ok {
		return capRefusal("max_tokens")
	}
	return ""
}

func capClient(url string, admit CapFieldAdmission, noStream bool, extra map[string]any) *Client {
	return New(&ClientConfig{Entry: "Vendor Entry", Endpoint: url, APIKey: "k", Model: "gpt-new", Provider: "openai", Retries: -1, TimeoutSeconds: 5,
		MaxOutputTokens: 1234, NoStream: noStream, CapFieldRetry: admit, Extra: extra})
}

func ask(t *testing.T, c *Client) error {
	t.Helper()
	_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "go"}}, ChatOptions{})
	return err
}

func oneCap(t *testing.T, seen []map[string]any) {
	t.Helper()
	for i, caps := range seen {
		if len(caps) != 1 {
			t.Fatalf("request %d carried the cap fields %v; every request carries exactly one", i+1, caps)
		}
	}
}

func TestARefusedMaxTokensIsSentOnceMoreAsMaxCompletionTokens(t *testing.T) {
	for _, c := range []struct {
		name     string
		noStream bool
		admit    CapFieldAdmission
		why      string
	}{
		{"streamed, no row", false, CapFieldNoModelRow, "the providers table has no row for this model"},
		{"whole, no row", true, CapFieldNoModelRow, "the providers table has no row for this model"},
		{"streamed, row unset", false, CapFieldRowUnset, "the providers table's row for this model has no cap field recorded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			logs := logsink.CaptureForTest(t)
			s := newCapServer(t, refusesMaxTokensOnly)
			client := capClient(s.srv.URL, c.admit, c.noStream, nil)
			if err := ask(t, client); err != nil {
				t.Fatalf("the request sent again with max_completion_tokens should have been answered: %v", err)
			}
			seen := s.requests()
			if len(seen) != 2 {
				t.Fatalf("%d requests, want 2: the refused one and the one sent again (%v)", len(seen), seen)
			}
			oneCap(t, seen)
			if seen[0]["max_tokens"] != float64(1234) || seen[1]["max_completion_tokens"] != float64(1234) {
				t.Fatalf("want max_tokens 1234, then max_completion_tokens 1234: %v", seen)
			}
			if err := ask(t, client); err != nil {
				t.Fatal(err)
			}
			if seen = s.requests(); len(seen) != 3 || seen[2]["max_completion_tokens"] != float64(1234) {
				t.Fatalf("after one answer the client sends max_completion_tokens at once: %v", seen)
			}
			if n := strings.Count(logs.String(), "refused max_tokens and took max_completion_tokens"); n != 1 {
				t.Fatalf("the learning is said %d times, want once:\n%s", n, logs.String())
			}
			if !logs.Contains(c.why) || !logs.Contains("gpt-new") || !logs.Contains(`provider "Vendor Entry"`) {
				t.Fatalf("the log line names the provider entry whose table needs the row, the model and the case (%q):\n%s", c.why, logs.String())
			}
			if !client.ModelContractMatches(false, false, nil) || !client.CapFieldAdmissionMatches(c.admit) {
				t.Fatal("learning changed the configured contract: a reload would replace the client for nothing")
			}
		})
	}
}

func TestARefusedMaxTokensIsNotResentWhereNotAdmitted(t *testing.T) {
	for _, noStream := range []bool{false, true} {
		s := newCapServer(t, refusesMaxTokensOnly)
		client := capClient(s.srv.URL, CapFieldNoRetry, noStream, nil)
		err := ask(t, client)
		var refused *HTTPError
		if !errors.As(err, &refused) || refused.StatusCode != http.StatusBadRequest {
			t.Fatalf("noStream=%t: want the provider's 400, got %v", noStream, err)
		}
		if seen := s.requests(); len(seen) != 1 || seen[0]["max_tokens"] == nil {
			t.Fatalf("noStream=%t: want one request with max_tokens, got %v", noStream, seen)
		}
	}
}

func TestAnotherRefusedParameterIsNotResentAsTheCap(t *testing.T) {
	s := newCapServer(t, func(map[string]any) string { return capRefusal("temperature") })
	client := capClient(s.srv.URL, CapFieldNoModelRow, true, nil)
	if err := ask(t, client); err == nil {
		t.Fatal("a refusal of temperature was answered")
	}
	for _, caps := range s.requests() {
		if _, ok := caps["max_completion_tokens"]; ok {
			t.Fatalf("a refusal of another parameter was answered with max_completion_tokens: %v", s.requests())
		}
	}
	if n := len(s.requests()); n != 1 {
		t.Fatalf("%d requests, want 1", n)
	}
}

func TestASecondRefusalIsReturnedAndNothingIsLearned(t *testing.T) {
	logs := logsink.CaptureForTest(t)
	s := newCapServer(t, func(caps map[string]any) string {
		if _, ok := caps["max_tokens"]; ok {
			return capRefusal("max_tokens")
		}
		return capRefusal("max_completion_tokens")
	})
	client := capClient(s.srv.URL, CapFieldNoModelRow, true, nil)
	err := ask(t, client)
	var refused *HTTPError
	if !errors.As(err, &refused) || !strings.Contains(refused.Body, `"param":"max_completion_tokens"`) {
		t.Fatalf("want the second request's own refusal, got %v", err)
	}
	if n := len(s.requests()); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
	if !logs.Contains("failed too; nothing is learned") || !logs.Contains(`"param":"max_tokens"`) {
		t.Fatalf("the log names the first refusal:\n%s", logs.String())
	}
	_ = ask(t, client)
	if seen := s.requests(); len(seen) != 4 || seen[2]["max_tokens"] == nil {
		t.Fatalf("nothing was to be learned: the next call starts from max_tokens again: %v", seen)
	}
}

func TestConcurrentCallsLearnTheCapFieldOnce(t *testing.T) {
	logs := logsink.CaptureForTest(t)
	s := newCapServer(t, refusesMaxTokensOnly)
	client := capClient(s.srv.URL, CapFieldNoModelRow, false, nil)
	var wg sync.WaitGroup
	var failed atomic.Int32
	for range 8 {
		wg.Go(func() {
			if _, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "go"}}, ChatOptions{}); err != nil {
				failed.Add(1)
			}
		})
	}
	wg.Wait()
	if failed.Load() != 0 {
		t.Fatalf("%d of 8 calls failed", failed.Load())
	}
	oneCap(t, s.requests())
	if n := strings.Count(logs.String(), "refused max_tokens and took max_completion_tokens"); n != 1 {
		t.Fatalf("the learning is said %d times, want once", n)
	}
}

func TestAnExtraCapFieldNeverJoinsTheLearnedOne(t *testing.T) {
	s := newCapServer(t, refusesMaxTokensOnly)
	client := capClient(s.srv.URL, CapFieldNoModelRow, true, map[string]any{"max_tokens": 5, "seed": 7})
	if err := ask(t, client); err != nil {
		t.Fatal(err)
	}
	if err := ask(t, client); err != nil {
		t.Fatal(err)
	}
	seen := s.requests()
	if len(seen) != 3 {
		t.Fatalf("%d requests, want 3: %v", len(seen), seen)
	}
	oneCap(t, seen)
	if seen[0]["max_tokens"] != float64(1234) || seen[1]["max_completion_tokens"] != float64(1234) || seen[2]["max_completion_tokens"] != float64(1234) {
		t.Fatalf("want the typed cap 1234 in one field each time, max_tokens then max_completion_tokens: %v", seen)
	}
}

func TestAStreamedResendsRefusalIsItsOwnAnswer(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rung := "whole"
		if body["stream"] == true {
			rung = "plain"
			if _, ok := body["stream_options"]; ok {
				rung = "usage"
			}
		}
		field := "max_completion_tokens"
		if _, ok := body["max_tokens"]; ok {
			field = "max_tokens"
		}
		mu.Lock()
		seen = append(seen, rung+" "+field)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if field == "max_tokens" || rung == "usage" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"refused on the ` + rung + ` rung","type":"invalid_request_error","param":"` + field + `","code":"unsupported_parameter"}}`))
			return
		}
		_, _ = w.Write([]byte(capAnswer))
	}))
	t.Cleanup(srv.Close)
	client := capClient(srv.URL, CapFieldNoModelRow, false, nil)
	err := ask(t, client)
	var refused *HTTPError
	if !errors.As(err, &refused) || !strings.Contains(refused.Body, `"param":"max_completion_tokens"`) || !strings.Contains(refused.Body, "the usage rung") {
		t.Fatalf("want the resend's own refusal, on the rung it was sent on: %v", err)
	}
	mu.Lock()
	got := strings.Join(seen, ", ")
	mu.Unlock()
	if got != "usage max_tokens, usage max_completion_tokens" {
		t.Fatalf("requests: %s; want the refused one and one resend, both on the first rung", got)
	}
	_ = ask(t, client)
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 3 || seen[2] != "usage max_tokens" {
		t.Fatalf("nothing was to be learned: the next call starts from max_tokens again: %v", seen)
	}
}

func TestTheResendGoesOnTheRungTheRefusalCameFrom(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rung := "whole"
		if body["stream"] == true {
			rung = "plain"
			if _, ok := body["stream_options"]; ok {
				rung = "usage"
			}
		}
		field := "max_completion_tokens"
		if _, ok := body["max_tokens"]; ok {
			field = "max_tokens"
		}
		mu.Lock()
		seen = append(seen, rung+" "+field)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case rung == "usage":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Unrecognized request argument supplied: stream_options","type":"invalid_request_error","param":"stream_options","code":null}}`))
		case field == "max_tokens":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(capRefusal("max_tokens")))
		default:
			_, _ = w.Write([]byte(capAnswer))
		}
	}))
	t.Cleanup(srv.Close)
	client := capClient(srv.URL, CapFieldNoModelRow, false, nil)
	if err := ask(t, client); err != nil {
		t.Fatalf("the resend on the plain stream should have been answered: %v", err)
	}
	for range 2 {
		if err := ask(t, client); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(seen, ", "); got != "usage max_tokens, plain max_tokens, plain max_completion_tokens, usage max_completion_tokens, plain max_completion_tokens, plain max_completion_tokens" {
		t.Fatalf("requests: %s; want the ladder to the plain stream and the resend there, then an ordinary call that steps down, then the plain stream at once", got)
	}
}

func TestTheResendTeachesNothingAboutTheStream(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		rung := "whole"
		if body["stream"] == true {
			rung = "plain"
			if _, ok := body["stream_options"]; ok {
				rung = "usage"
			}
		}
		field := "max_completion_tokens"
		if _, ok := body["max_tokens"]; ok {
			field = "max_tokens"
		}
		mu.Lock()
		seen = append(seen, rung+" "+field)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case field == "max_tokens" && rung != "whole":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"bad request","type":"invalid_request_error","param":null,"code":null}}`))
		case field == "max_tokens":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(capRefusal("max_tokens")))
		default:
			_, _ = w.Write([]byte(capAnswer))
		}
	}))
	t.Cleanup(srv.Close)
	client := capClient(srv.URL, CapFieldNoModelRow, false, nil)
	for range 2 {
		if err := ask(t, client); err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(seen, ", "); got != "usage max_tokens, plain max_tokens, whole max_tokens, whole max_completion_tokens, usage max_completion_tokens" {
		t.Fatalf("requests: %s; want the resend on the whole read, then the next call streamed with the learned field", got)
	}
}

func TestAFailedResendIsNotAskedAgain(t *testing.T) {
	var asked atomic.Int64
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, old := body["max_tokens"]
		mu.Lock()
		seen = append(seen, map[bool]string{true: "max_tokens", false: "max_completion_tokens"}[old])
		mu.Unlock()
		if old {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(capRefusal("max_tokens")))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"the server had an error while processing your request\",\"type\":\"server_error\"}}\n\ndata: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)
	client := New(&ClientConfig{Endpoint: srv.URL, APIKey: "k", Model: "gpt-new", Provider: "openai", Retries: 1, RetryBackoffMS: 1, TimeoutSeconds: 5,
		MaxOutputTokens: 1234, CapFieldRetry: CapFieldNoModelRow})
	err := ask(t, client)
	var failed *StreamFailure
	if !errors.As(err, &failed) || failed.Generated || !strings.Contains(failed.Text, "the server had an error") {
		t.Fatalf("want the resend's own pre-content stream failure: %v", err)
	}
	mu.Lock()
	got := strings.Join(seen, ", ")
	mu.Unlock()
	if got != "max_tokens, max_completion_tokens" {
		t.Fatalf("requests in that call: %s; want the refused one and the one resend", got)
	}
	_ = ask(t, client)
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 3 || seen[2] != "max_tokens" {
		t.Fatalf("nothing was to be learned: the next call starts from max_tokens: %v", seen)
	}
}

func TestAnOrdinaryPreContentFailureIsStillAskedAgain(t *testing.T) {
	var asked atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if asked.Add(1) == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"the server had an error while processing your request\",\"type\":\"server_error\"}}\n\ndata: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(capAnswer))
	}))
	t.Cleanup(srv.Close)
	client := New(&ClientConfig{Endpoint: srv.URL, APIKey: "k", Model: "gpt-new", Provider: "openai", Retries: 1, RetryBackoffMS: 1, TimeoutSeconds: 5,
		MaxOutputTokens: 1234, CapFieldRetry: CapFieldNoModelRow})
	if err := ask(t, client); err != nil {
		t.Fatalf("an ordinary pre-content failure is asked again and answered: %v", err)
	}
	if n := asked.Load(); n != 2 {
		t.Fatalf("%d requests, want 2", n)
	}
}
