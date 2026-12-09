package app

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/identity"
)

func TestTimerBacklogAndCancelFaultControl(t *testing.T) {
	var calls atomic.Int32
	seen := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			fmt.Fprint(w, `{"data":[]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		calls.Add(1)
		seen <- requestText(t, string(b))
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, textReply("ok"))
	}))
	defer srv.Close()

	a, _ := liveIdentity(t, t.TempDir(), srv.URL)
	defer stopApp(t, a)
	if err := a.acquireTurn(t.Context()); err != nil {
		t.Fatal(err)
	}

	every := int64(500)
	base := time.Now().UTC().UnixMilli() - 5000
	if err := a.store.SetAlarm("repeat_ctrl", "timers", "wall", base, &every, `{"message":"CTRL-1"}`); err != nil {
		t.Fatal(err)
	}
	al, _, _ := a.store.AlarmByID("repeat_ctrl")
	for i, msg := range []string{"CTRL-1", "CTRL-2", "CTRL-3"} {
		dl := base + int64(i)*every
		if i > 0 {
			if _, err := a.store.UpdateAlarmDeadlineCAS("repeat_ctrl", base+int64(i-1)*every, dl); err != nil {
				t.Fatal(err)
			}
		}
		al.Deadline = dl
		al.Payload = `{"message":"` + msg + `"}`
		if res := a.timeFac.InvokeAlarmOwner(t.Context(), a.timerOwner, al); !res.Accepted {
			t.Fatalf("tick %d refused: %+v", i+1, res)
		}
	}

	if err := a.store.SetAlarm("cancel_ctrl", "timers", "wall", base, nil, `{"message":"CANCELLED-CTRL"}`); err != nil {
		t.Fatal(err)
	}
	alCancel, _, _ := a.store.AlarmByID("cancel_ctrl")
	if res := a.timeFac.InvokeAlarmOwner(t.Context(), a.timerOwner, alCancel); !res.Accepted {
		t.Fatalf("cancel_ctrl fire: %+v", res)
	}
	if err := a.store.CancelAlarm("timers", "cancel_ctrl"); err != nil {
		t.Fatal(err)
	}

	a.releaseTurn()
	select {
	case txt := <-seen:
		if !strings.Contains(txt, "CTRL-3") {
			t.Fatalf("first wake was not coalesced latest CTRL-3: %s", txt)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("latest coalesced wake CTRL-3 did not run")
	}
	waitFor(t, "all wake.timer rows settled", func() bool {
		var live int
		_ = a.store.DB().QueryRow(`SELECT COUNT(*) FROM work_queue WHERE kind = ? AND state IN ('PENDING','CLAIMED')`, identity.TimerWakeWorkKind).Scan(&live)
		return live == 0
	})
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 wake turn (CTRL-3 only; CTRL-1/CTRL-2 coalesced and cancel_ctrl suppressed), got %d", got)
	}
}
