package app

import "testing"

func TestPreviousVoiceDeliveryDoesNotHideTheNextTypedReply(t *testing.T) {
	const ask = "CARRYOVER show the current answer"
	const answer = "The current typed answer."
	for _, tc := range []struct {
		name        string
		keepSpeaker bool
	}{
		{"speaker_closed", false},
		{"speaker_still_open", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, provider := newScriptedToolLLM(t, "CARRYOVER", nil, answer, -1)
			a, _ := liveIdentity(t, t.TempDir(), provider.URL)
			defer stopApp(t, a)
			voiceModeDoor(t, a, listenOff, speakOn)
			speaker, _ := outputHandle(t, a, "vs-carryover")
			var delivery sunkReplies
			a.voiceReplySink = delivery.sink

			ctx := t.Context()
			if err := a.acquireTurn(ctx); err != nil {
				t.Fatal(err)
			}
			a.settleVoice(ctx, "The earlier participant answer.")
			shown := a.voiceReplyShown.Load()
			a.releaseTurn()
			if !shown || len(delivery.all()) != 1 {
				t.Fatal("the preceding turn must deliver its own answer through voice")
			}
			if !tc.keepSpeaker {
				a.voiceSessions.Delete(speaker.id)
				a.voiceModes.Delete(speaker.id)
			}
			if steered, err := a.admitOperatorChat(ctx, ask); err != nil || steered {
				t.Fatalf("typed turn admission: steered=%v err=%v", steered, err)
			}
			got, err := a.observeChat(ctx, ask, func(string, string, string) {})
			if err != nil {
				t.Fatalf("typed turn failed: %v", err)
			}
			refs := delivery.all()
			if !tc.keepSpeaker {
				if len(refs) != 1 {
					t.Fatalf("closed speaker received the typed reply: %+v", refs)
				}
				if got != answer {
					t.Fatalf("next typed reply = %q, want %q", got, answer)
				}
			} else if got != "" || len(refs) < 2 {
				t.Fatalf("expected voice delivery and suppression of the typed echo: reply=%q refs=%+v", got, refs)
			}
		})
	}
}
