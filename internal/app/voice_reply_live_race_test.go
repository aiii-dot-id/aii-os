package app

import (
	"context"
	"testing"
)

func TestAReplyMovedToItsPagesLiveSessionIsSupersededBySpeechWhileItMoves(t *testing.T) {
	r := newHeardRoute(t, "", true)
	r.a.voicePageLive = func(heard string) (string, []string) {
		if heard != "vs-gone" {
			return "", nil
		}
		return r.out.id, []string{r.out.id}
	}
	prev := voicePageRebound
	voicePageRebound = func(h *voiceHandle) { h.speechHeard() }
	t.Cleanup(func() { voicePageRebound = prev })
	if v := r.a.synthesizeReply(context.Background(), "vs-gone", 1, "words spoken over while they moved"); v != replySuperseded {
		t.Fatalf("a reply the operator spoke over while it moved was admitted: %v", v)
	}
	awaitAppWork(t, r.a)
	if n := len(r.outOn.synthed()); n != 0 {
		t.Fatalf("the live session was asked to speak a reply spoken over while it moved (%d)", n)
	}
}

func TestAnEndedSessionsSpeechMarkGoesWhenItsPageLetsItGo(t *testing.T) {
	a := newVoiceApp(t)
	a.speechMarks.set("vs-old", 3)
	a.speechMarks.set("vs-kept", 4)
	a.forgetVoiceSessions([]string{"vs-old"})
	if g := a.speechGenOf("vs-old"); g != 0 {
		t.Fatalf("a session its page let go of still has its speech kept (%d)", g)
	}
	if g := a.speechGenOf("vs-kept"); g != 4 {
		t.Fatalf("a session its page still keeps lost its speech (%d, want 4)", g)
	}
}
