package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// A STREAM THE TRANSPORT CUT IS TYPED, AND READS AS IT DID (H10.S19,
// D452.3.1). A reply whose body read failed mid-stream (the connection reset
// or closed, the idle watch ended it) is a StreamFailure, in every dialect,
// so a caller can tell the network cutting a reply from the provider's own
// error event and from a malformed chunk, which stay what they were. Its
// text is the read's error as before, the transport's error is under it, it
// carries no words of the provider's, and it says whether the reply had
// begun.

// cutAfter reads r, and then fails with err where r would end.
type cutAfter struct {
	r   io.Reader
	err error
}

func (c *cutAfter) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if err == io.EOF {
		return n, c.err
	}
	return n, err
}

func TestAStreamTheTransportCutIsTypedInEveryDialect(t *testing.T) {
	const anthStart = "data: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"usage\":{\"input_tokens\":1,\"output_tokens\":0}}}\n\n"
	const anthText = "data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
		"data: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"half\"}}\n\n"
	anth := func(r io.Reader) error { _, err := readAnthropicStream(r, nil); return err }
	chat := func(r io.Reader) error { _, err := readChatStream(r, nil); return err }
	responses := func(r io.Reader) error { _, err := readResponsesStream(r, nil); return err }
	gemini := func(r io.Reader) error { _, err := readGeminiStream(r, nil); return err }
	reset := errors.New("read tcp 127.0.0.1:50000->127.0.0.1:8080: connection reset by peer")
	for _, c := range []struct {
		name      string
		read      func(io.Reader) error
		stream    string
		cut       error
		text      string // what the error said before it was typed
		generated bool
	}{
		{"chat completions, before any reply", chat, "", reset, "read response stream: " + reset.Error(), false},
		{"chat completions, after text", chat, "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}\n\n", io.ErrUnexpectedEOF, "read response stream: unexpected EOF", true},
		{"responses, after a delta", responses, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"half\"}\n\n", reset, "read response stream: " + reset.Error(), true},
		{"gemini, after a part", gemini, sse(`{"candidates":[{"content":{"parts":[{"text":"half"}]}}]}`), reset, "read response stream: " + reset.Error(), true},
		{"anthropic, inside a text block", anth, anthStart + anthText, reset, reset.Error(), true},
		{"anthropic, before any block", anth, anthStart, io.ErrUnexpectedEOF, "unexpected EOF", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := c.read(&cutAfter{r: strings.NewReader(c.stream), err: c.cut})
			var failed *StreamFailure
			if !errors.As(err, &failed) {
				t.Fatalf("a stream the transport cut is not typed: %v", err)
			}
			if !errors.Is(err, c.cut) {
				t.Fatalf("the transport's error is not under it: %v", err)
			}
			if err.Error() != c.text {
				t.Fatalf("its words changed: %q, were %q", err.Error(), c.text)
			}
			if failed.Text != "" {
				t.Fatalf("a cut stream carries words of the provider's: %q", failed.Text)
			}
			if failed.Generated != c.generated {
				t.Fatalf("Generated = %t, want %t", failed.Generated, c.generated)
			}
		})
	}
	t.Run("a stop is not a cut", func(t *testing.T) {
		err := chat(&cutAfter{r: strings.NewReader(""), err: context.Canceled})
		var failed *StreamFailure
		if errors.As(err, &failed) || !errors.Is(err, context.Canceled) {
			t.Fatalf("the caller's stop read as the transport's cut: %v", err)
		}
	})
}

// Through Chat: a reply the connection dropped after its first event is the
// typed cut, and it is not asked again, as a begun reply never is.
func TestAReplyTheConnectionDroppedIsTypedAndNotAskedAgain(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"id\":\"r\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // the connection goes, mid-reply
	}))
	t.Cleanup(srv.Close)
	c := New(&ClientConfig{Endpoint: srv.URL, Model: "fixture", RetryBackoffMS: 1})
	_, err := c.Chat(context.Background(), []Message{{Role: "user", Content: "hello"}}, ChatOptions{})
	var failed *StreamFailure
	if !errors.As(err, &failed) {
		t.Fatalf("a reply the connection dropped is not typed: %v", err)
	}
	if !strings.Contains(err.Error(), "read response stream") {
		t.Fatalf("its words changed: %v", err)
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("a reply the connection dropped was asked %d times", n)
	}
}
