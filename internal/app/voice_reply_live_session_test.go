package app

import (
	"context"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
)

func TestAHeardReplyWhoseSessionEndedIsSpokenOnItsPagesLiveSession(t *testing.T) {
	ctx := context.Background()
	refusals := func(r *heardRoute) []dashboard.VoiceEvent {
		r.mu.Lock()
		defer r.mu.Unlock()
		var out []dashboard.VoiceEvent
		for _, ev := range r.events {
			if ev.Type == "reply_refused" {
				out = append(out, ev)
			}
		}
		return out
	}

	pageOf := func(r *heardRoute, later ...string) {
		r.a.voicePageLive = func(heard string) (string, []string) {
			if heard != "vs-gone" {
				return "", nil
			}
			return r.out.id, append(later, r.out.id)
		}
	}
	superseded := func(t *testing.T, r *heardRoute, what string) {
		t.Helper()
		if v := r.a.synthesizeReply(ctx, "vs-gone", 1, "an answer to words since overtaken"); v != replySuperseded {
			t.Fatalf("%s: the reply was admitted: %v", what, v)
		}
		if got := refusals(r); len(got) != 1 || !got[0].Superseded {
			t.Fatalf("%s: the reply was not reported as superseded: %+v", what, got)
		}
		if who := r.spokeBy(); who != "nobody" {
			t.Fatalf("%s: the reply was spoken by %s", what, who)
		}
	}
	t.Run("the same page holds a live session", func(t *testing.T) {
		r := newHeardRoute(t, "", true)
		pageOf(r)
		if v := r.a.synthesizeReply(ctx, "vs-gone", 1, "an answer that outlasted its session"); v != replyAdmitted {
			t.Fatalf("a reply whose page holds a live session was not admitted there: %v (refusals %+v)", v, refusals(r))
		}
		awaitAppWork(t, r.a)
		if got := r.spokeBy(); got != "id.engine.b×1" {
			t.Fatalf("the reply was spoken by %s, want the page's live session on id.engine.b", got)
		}
		if refs := r.replyRefs(); len(refs) != 1 || refs[0].SessionID != r.out.id || refs[0].TextOnly {
			t.Fatalf("the reply did not reach the page as its live session's: %+v", refs)
		}
	})
	t.Run("that page holds no live session", func(t *testing.T) {
		r := newHeardRoute(t, "", true)
		r.a.voicePageLive = func(string) (string, []string) { return "", nil }
		if v := r.a.synthesizeReply(ctx, "vs-gone", 1, "an answer with nowhere to go"); v != replySuperseded {
			t.Fatalf("a reply whose page holds no live session was admitted: %v", v)
		}
		got := refusals(r)
		if len(got) != 1 || got[0].Superseded || got[0].Reason != "the session ended before its reply" {
			t.Fatalf("the reply was not refused as one whose session ended: %+v", got)
		}
		if who := r.spokeBy(); who != "nobody" {
			t.Fatalf("a refused reply was spoken by %s", who)
		}
	})
	t.Run("the live session has heard words since it opened", func(t *testing.T) {
		r := newHeardRoute(t, "", true)
		pageOf(r)
		r.out.speechHeard()
		superseded(t, r, "speech on the live session")
	})
	t.Run("a session between heard newer words and closed", func(t *testing.T) {

		r := newHeardRoute(t, "", true)
		pageOf(r, "vs-between")
		r.a.speechMarks.set("vs-between", 1)
		superseded(t, r, "speech on a session the page opened between")
	})
	t.Run("its own session heard newer words before it ended", func(t *testing.T) {
		r := newHeardRoute(t, "", true)
		pageOf(r)
		r.a.speechMarks.set("vs-gone", 2)
		superseded(t, r, "speech on its own session after its words")
	})
}
