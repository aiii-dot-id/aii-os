package app

import (
	"context"
	"testing"
)

func TestASessionsSpeechMarkKeepsTheNewestSpeech(t *testing.T) {
	h := &voiceHandle{}
	h.noteSpeechGen(5)
	h.noteSpeechGen(3)
	if g := h.speechGen.Load(); g != 5 {
		t.Fatalf("a mark published after a newer one lowered it to %d, want 5", g)
	}
	h.noteSpeechGen(7)
	if g := h.speechGen.Load(); g != 7 {
		t.Fatalf("a newer mark was not kept: %d, want 7", g)
	}
}

func movingTo(t *testing.T) *heardRoute {
	t.Helper()
	r := newHeardRoute(t, "", true)
	r.a.voicePageLive = func(heard string) (string, []string) {
		if heard != "vs-gone" {
			return "", nil
		}
		return r.out.id, []string{r.out.id}
	}
	return r
}

func TestAReplyMovingWhileSpeechIsHalfPublishedIsSuperseded(t *testing.T) {
	r := movingTo(t)
	verdict := replyAdmitted
	prev := voiceSpeechBetween
	voiceSpeechBetween = func(h *voiceHandle) {
		if h == r.out {
			voiceSpeechBetween = prev
			verdict = r.a.synthesizeReply(context.Background(), "vs-gone", 1, "words spoken over while they moved")
		}
	}
	t.Cleanup(func() { voiceSpeechBetween = prev })
	r.out.speechHeard()
	awaitAppWork(t, r.a)
	if verdict != replySuperseded {
		t.Fatalf("a reply that moved while speech was half published was not superseded: %v", verdict)
	}
	if n := len(r.outOn.synthed()); n != 0 {
		t.Fatalf("the live session was asked to speak it (%d)", n)
	}
}

func TestSpeechBetweenAMovedRepliesEligibilityAndItsAdmissionSupersedesIt(t *testing.T) {
	r := movingTo(t)
	prev := voicePageAdmitting
	voicePageAdmitting = func(h *voiceHandle) { h.speechHeard() }
	t.Cleanup(func() { voicePageAdmitting = prev })
	if v := r.a.synthesizeReply(context.Background(), "vs-gone", 1, "words spoken over before they were admitted"); v != replySuperseded {
		t.Fatalf("a reply spoken over before its admission was admitted: %v", v)
	}
	awaitAppWork(t, r.a)
	if n := len(r.outOn.synthed()); n != 0 {
		t.Fatalf("the live session was asked to speak it (%d)", n)
	}
}

func TestASessionsMarkGoesWithItsPageWhicheverEndsFirst(t *testing.T) {
	count := func(a *App) int {
		return a.speechMarks.kept()
	}
	t.Run("the session ends, then its page lets it go", func(t *testing.T) {
		r := newHeardRoute(t, "", false)
		before := count(r.a)
		r.hear.speechHeard()
		r.a.voiceSessionEnded(r.hear)
		r.a.forgetVoiceSessions([]string{r.hear.id})
		if n := count(r.a); n != before {
			t.Fatalf("the marks kept are %d, want %d as before", n, before)
		}
	})
	t.Run("its page lets it go, then the session ends", func(t *testing.T) {
		r := newHeardRoute(t, "", false)
		before := count(r.a)
		r.hear.speechHeard()
		r.a.forgetVoiceSessions([]string{r.hear.id})
		r.a.voiceSessionEnded(r.hear)
		if n := count(r.a); n != before {
			t.Fatalf("a session its page let go of left its mark behind at its end: %d kept, want %d", n, before)
		}
	})
}
