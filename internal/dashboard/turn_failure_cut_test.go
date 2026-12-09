package dashboard

import (
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/llm"
)

// A REPLY THE TRANSPORT CUT IS CLASSED AS IT WAS BEFORE IT WAS TYPED
// (H10.S19): by the network under it, never as a provider's failure in its
// own words, since it has none. A provider's error event keeps its words.
// Plant: drop the Transport test in turnFailure, and the cut rows are red.
func TestACutReplyIsClassedByTheNetworkUnderIt(t *testing.T) {
	reset := &net.OpError{Op: "read", Net: "tcp", Err: errors.New("connection reset by peer")}
	for _, c := range []struct {
		name            string
		err             error
		failure, reason string
	}{
		{"cut by a reset", fmt.Errorf("LLM call: %w", &llm.StreamFailure{Transport: true, Err: fmt.Errorf("read response stream: %w", reset)}), "provider_failed", "connection reset by peer"},
		{"cut mid-chunk", &llm.StreamFailure{Transport: true, Err: fmt.Errorf("read response stream: %w", io.ErrUnexpectedEOF)}, "", ""},
		{"the provider's error event", &llm.StreamFailure{Text: "server overloaded"}, "provider_failed", "server overloaded"},
	} {
		if failure, reason := turnFailure(c.err); failure != c.failure || reason != c.reason {
			t.Errorf("%s: %q %q, want %q %q", c.name, failure, reason, c.failure, c.reason)
		}
	}
}
