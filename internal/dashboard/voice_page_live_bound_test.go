package dashboard

import (
	"fmt"
	"slices"
	"testing"
)

func TestAPagesSessionsAreLetGoOfPastTheirBoundAndWhenItGoes(t *testing.T) {
	var told []string
	s := &Server{}
	s.SetVoiceSessionsForgotten(func(ids []string) { told = append(told, ids...) })
	cl := &wsClient{}
	var dropped []string
	cl.vmu.Lock()
	for i := 0; i < pageSessionsKept+2; i++ {
		dropped = append(dropped, cl.noteOpenedLocked(fmt.Sprintf("vs-%d", i))...)
	}
	kept := slices.Clone(cl.opened)
	cl.vmu.Unlock()
	if !slices.Equal(dropped, []string{"vs-0", "vs-1"}) || len(kept) != pageSessionsKept || kept[0] != "vs-2" {
		t.Fatalf("past its bound the page let go of %v and kept %d from %q, want [vs-0 vs-1] and %d from vs-2", dropped, len(kept), first(kept), pageSessionsKept)
	}
	s.forgetVoiceSessions(dropped)
	if !slices.Equal(told, dropped) {
		t.Fatalf("the sessions let go of were told as %v, want %v", told, dropped)
	}
	s.forgetVoiceSessions(cl.takeOpened())
	if len(told) != pageSessionsKept+2 {
		t.Fatalf("when the page went %d sessions were told, want all %d", len(told), pageSessionsKept+2)
	}
	cl.vmu.Lock()
	left := len(cl.opened)
	cl.vmu.Unlock()
	if left != 0 {
		t.Fatalf("the page that went still keeps %d sessions", left)
	}
}

func first(ids []string) string {
	if len(ids) == 0 {
		return ""
	}
	return ids[0]
}
