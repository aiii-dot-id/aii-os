package app

import (
	"errors"
	"fmt"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost/pluginhosttest"
)

func TestADrainRefusalsWordsAreTheHostsForEachKind(t *testing.T) {
	const private = "/home/someone/private"
	for _, c := range []struct {
		err  error
		want string
	}{
		{pluginhosttest.Refusal("speech.session.close", `{"code":-32000,"message":"`+private+`"}`), "the engine refused the drain"},
		{fmt.Errorf("x %s: %w", private, pluginhosttest.ErrAdmissionUnknown), "the engine did not answer the drain, so whether it took it is not known"},
		{fmt.Errorf("x %s: %w", private, pluginhost.ErrNotAdmitted), "the drain did not reach the engine"},
		{pluginhost.ErrSessionDead, "the drain did not reach the engine"},
		{pluginhost.ErrStaleReply, "the session changed before the host could apply the engine's answer, and the host set it aside"},
		{fmt.Errorf("%w: %q, the driver holds %q", pluginhost.ErrStaleSession, "vs-1", "vs-2"), "the drain was not sent: the session had changed"},
		{errors.New("voicesession: anything else " + private), "the host did not send the drain to the engine"},
	} {
		if got := drainRefusedWords(c.err); got != c.want {
			t.Errorf("a drain refused with %v is told as %q, want %q", c.err, got, c.want)
		}
	}
}
