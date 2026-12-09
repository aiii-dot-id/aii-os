package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/foreground"
)

func TestStatusCarriesWhatThePhoneDidForTheNeedThatHoldsNow(t *testing.T) {
	a := meteredApp(t, func(w http.ResponseWriter, r *http.Request) {})
	const detail = "native-detail-7f3c"

	begun := make(chan uint64, 8)
	a.SubscribeForegroundNeed(func(needed bool, _ string, need uint64) {
		if needed {
			begun <- need
		}
	})
	defer a.SubscribeForegroundNeed(nil)
	numberOf := func() uint64 {
		t.Helper()
		select {
		case n := <-begun:
			return n
		case <-time.After(10 * time.Second):
			t.Fatal("rig: no edge carried the new need's number")
			return 0
		}
	}
	frame := func() (holds []string, os string, raw string) {
		t.Helper()
		st, err := a.statsState()
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		var f struct {
			Holds []string `json:"foreground_holds"`
			OS    string   `json:"foreground_os"`
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		return f.Holds, f.OS, string(b)
	}
	report := func(kind string, need uint64) {
		t.Helper()
		if err := a.ReportForegroundOSState(kind, kind+" "+detail, need); err != nil {
			t.Fatal(err)
		}
	}

	release := a.fg.Acquire("turn")
	first := numberOf()
	for _, kind := range []string{foreground.OSGranted, foreground.OSRefused, foreground.OSTimeout} {
		report(kind, first)
		holds, os, raw := frame()
		if len(holds) != 1 || holds[0] != "turn" {
			t.Fatalf("rig: the hold stands: %v", holds)
		}
		if os != kind {
			t.Errorf("the phone answered %s while the hold stood, and the status frame says %q; want %q", kind, os, kind)
		}
		if strings.Contains(raw, detail) {
			t.Errorf("the shell's native detail crossed the status wire after %s: %s", kind, raw)
		}
	}

	release()
	release = a.fg.Acquire("turn")
	defer release()
	second := numberOf()
	if second == first {
		t.Fatalf("rig: a new need has a number of its own: %d", second)
	}
	if _, os, _ := frame(); os != "" {
		t.Errorf("a new hold began and the phone has not answered it, and the status frame says %q from the hold before", os)
	}
	report(foreground.OSTimeout, first)
	if _, os, _ := frame(); os != "" {
		t.Errorf("a late answer to the earlier need is said of the new one: the status frame says %q", os)
	}
	report(foreground.OSGranted, second)
	if _, os, _ := frame(); os != foreground.OSGranted {
		t.Errorf("the phone answered the new hold, and the status frame says %q; want %q", os, foreground.OSGranted)
	}
	if err := a.ReportForegroundOSState(foreground.OSRefused, "", second+1); err == nil {
		t.Error("an answer for a need never issued was taken")
	}
}

func TestStatusNeverPairsOneNeedsReasonsWithAnothersAnswer(t *testing.T) {
	a := meteredApp(t, func(w http.ResponseWriter, r *http.Request) {})
	begun := make(chan uint64, 1)
	a.SubscribeForegroundNeed(func(needed bool, _ string, need uint64) {
		if needed {
			begun <- need
		}
	})
	defer a.SubscribeForegroundNeed(nil)
	answer := map[string]string{"turn": foreground.OSGranted, "work: alarm.dream": foreground.OSRefused}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			reason := "turn"
			if i%2 == 1 {
				reason = "work: alarm.dream"
			}
			release := a.fg.Acquire(reason)
			var n uint64
			select {
			case n = <-begun:
			case <-stop:
				release()
				return
			}
			if err := a.ReportForegroundOSState(answer[reason], "", n); err != nil {
				t.Error(err)
			}
			release()
			select {
			case <-stop:
				return
			default:
			}
		}
	}()

	defer func() { close(stop); <-done }()
	reads := 0
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); reads++ {
		st, err := a.statsState()
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case len(st.ForegroundHolds) == 0:
			if st.ForegroundOS != "" {
				t.Fatalf("nothing holds, and the frame says the phone answered %q", st.ForegroundOS)
			}
		case len(st.ForegroundHolds) == 1:
			if os := st.ForegroundOS; os != "" && os != answer[st.ForegroundHolds[0]] {
				t.Fatalf("the frame pairs %q with %q, another need's answer, after %d reads", st.ForegroundHolds[0], os, reads)
			}
		default:
			t.Fatalf("rig: one need holds at a time: %v", st.ForegroundHolds)
		}
	}
	if reads < 100 {
		t.Fatalf("rig: only %d reads in two seconds", reads)
	}
}
