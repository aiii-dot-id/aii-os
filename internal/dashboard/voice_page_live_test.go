package dashboard

import (
	"slices"
	"testing"
)

func TestTheLiveSessionOfAPageIsFoundOnlyThroughThatPagesOwnConnection(t *testing.T) {
	session := func(id string) *stubSession { return &stubSession{id: id, done: make(chan struct{})} }
	page := func(addr string, opened []string, current *stubSession) *wsClient {
		cl := &wsClient{addr: addr}
		cl.vmu.Lock()
		for _, id := range opened {
			cl.noteOpenedLocked(id)
		}
		if current != nil {
			cl.voice = &connVoice{session: current}
		}
		cl.vmu.Unlock()
		return cl
	}
	t.Run("the page that heard holds a live session", func(t *testing.T) {
		phone := page("192.0.2.7:51000", []string{"vs-before", "vs-heard", "vs-between", "vs-now"}, session("vs-now"))
		live, later := livePageSession([]*wsClient{phone}, "vs-heard")
		if live != "vs-now" || !slices.Equal(later, []string{"vs-between", "vs-now"}) {
			t.Fatalf("the page's live session was %q with later sessions %v, want vs-now with [vs-between vs-now]", live, later)
		}
	})
	t.Run("another page's live session is not it", func(t *testing.T) {
		phone := page("192.0.2.7:51000", []string{"vs-heard"}, nil)
		desk := page("192.0.2.9:52000", []string{"vs-desk"}, session("vs-desk"))
		if live, _ := livePageSession([]*wsClient{phone, desk}, "vs-heard"); live != "" {
			t.Fatalf("another page's session %q was taken for the page that heard", live)
		}
	})
	t.Run("a new connection from the same address is not the page", func(t *testing.T) {
		again := page("192.0.2.7:51000", []string{"vs-again"}, session("vs-again"))
		if live, later := livePageSession([]*wsClient{again}, "vs-heard"); live != "" || later != nil {
			t.Fatalf("a later connection from the same address answered for the page that heard: %q %v", live, later)
		}
	})
	t.Run("the page's session is not live", func(t *testing.T) {
		ended := session("vs-now")
		close(ended.done)
		phone := page("192.0.2.7:51000", []string{"vs-heard", "vs-now"}, ended)
		if live, _ := livePageSession([]*wsClient{phone}, "vs-heard"); live != "" {
			t.Fatalf("a session that has ended was taken as live: %q", live)
		}
		retiring := page("192.0.2.7:51000", []string{"vs-heard", "vs-next"}, session("vs-next"))
		retiring.voice.retiring.Store(true)
		if live, _ := livePageSession([]*wsClient{retiring}, "vs-heard"); live != "" {
			t.Fatalf("a session being retired was taken as live: %q", live)
		}
	})
}
