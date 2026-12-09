package llm

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// THE TWO TRANSPORT FAILURES ARE TYPED, AND SAY WHAT THEY ALWAYS SAID
// (H10.S19, D452.3.1). A request that got no HTTP response is a NoResponse,
// with the words "HTTP request failed: ..." it always had; a stream the
// transport cut says so (StreamFailure.Transport), and is never a provider's
// error event; the idle watch's verdict on a stream keeps both its words and
// that type. Plants: make doWithRetry's failure an untyped error again, drop
// Transport where readChatStream types its read's error, or let idleVerdict
// return its plain error for a cut stream; each turns a row here red.
func TestTheTransportsFailuresAreTypedAndSayWhatTheySaid(t *testing.T) {
	t.Run("no HTTP response", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		ln.Close() // nothing listens there now: the connection is refused
		c := New(&ClientConfig{Endpoint: "http://" + addr + "/v1", Model: "fixture", Retries: -1})
		_, err = c.Chat(context.Background(), []Message{{Role: "user", Content: "hello"}}, ChatOptions{})
		var none *NoResponse
		if !errors.As(err, &none) {
			t.Fatalf("a refused connection is not typed: %v", err)
		}
		if !strings.Contains(err.Error(), "HTTP request failed: ") {
			t.Fatalf("its words changed: %v", err)
		}
	})
	t.Run("a cut stream says it was the transport's", func(t *testing.T) {
		_, err := readChatStream(&cutAfter{r: strings.NewReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}\n\n"), err: io.ErrUnexpectedEOF}, nil)
		var cut *StreamFailure
		if !errors.As(err, &cut) || !cut.Transport {
			t.Fatalf("a cut stream does not say it was the transport's: %v", err)
		}
	})
	t.Run("a provider's error event is not the transport's", func(t *testing.T) {
		_, err := readChatStream(strings.NewReader("data: {\"error\":{\"message\":\"server overloaded\"}}\n\n"), nil)
		var failed *StreamFailure
		if !errors.As(err, &failed) || failed.Transport {
			t.Fatalf("a provider's error event reads as the transport's: %v", err)
		}
	})
	t.Run("a malformed chunk is neither", func(t *testing.T) {
		_, err := readChatStream(strings.NewReader("data: {nope\n\n"), nil)
		var failed *StreamFailure
		if errors.As(err, &failed) {
			t.Fatalf("a malformed chunk reads as a stream failure: %v", err)
		}
	})
	t.Run("the idle watch's verdict keeps the type", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"id\":\"r\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select { // silent past the one-second ceiling
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		}))
		t.Cleanup(srv.Close)
		c := New(&ClientConfig{Endpoint: srv.URL, Model: "fixture", TimeoutSeconds: 1, Retries: -1})
		_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hello"}}, ChatOptions{})
		var cut *StreamFailure
		if !errors.As(err, &cut) || !cut.Transport {
			t.Fatalf("the idle watch's cut is not the transport's: %v", err)
		}
		if !strings.Contains(err.Error(), "(llm.timeout_seconds)") {
			t.Fatalf("the idle watch's words changed: %v", err)
		}
	})
}

// A QUOTA, A BALANCE OR BILLING IS THE ACCOUNT'S, NOT THE PROVIDER'S LOAD
// (D452.3.1): a 429 that says so is marked, and a plain rate limit is not.
func TestARefusalNamingTheAccountsQuotaIsMarked(t *testing.T) {
	for body, marked := range map[string]bool{
		`{"error":{"type":"insufficient_quota","message":"You exceeded your current quota"}}`: true,
		`{"error":{"code":"billing_not_active"}}`:                                             true,
		`{"error":{"message":"Your credit balance is too low"}}`:                              true,
		`{"error":{"type":"rate_limit_error","message":"Too many requests, slow down"}}`:      false,
		``: false,
	} {
		if got := (&HTTPError{StatusCode: 429, Body: body}).QuotaOrBilling(); got != marked {
			t.Errorf("QuotaOrBilling(%q) = %t, want %t", body, got, marked)
		}
	}
}
