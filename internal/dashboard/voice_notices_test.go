package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aiii-dot-id/aii-os/internal/audio"
)

const noticeBound = 10 * time.Second

type noticeRig struct {
	t     *testing.T
	s     *Server
	addr  string
	plane *audio.Plane

	mu         sync.Mutex
	plans      map[carrier]*writePlan
	openErr    error
	inOpen     func(ctx context.Context, id string)
	beforeSaid func(ctx context.Context, id string)
	opened     map[string]*outputStub
}

type writePlan struct {
	typ     string
	reached chan struct{}
	release chan bool
	fail    bool
}

func newNoticeRig(t *testing.T) *noticeRig {
	t.Helper()
	r := &noticeRig{t: t, plane: audio.NewPlane(), plans: map[carrier]*writePlan{}, opened: map[string]*outputStub{}}
	seq := 0
	h := &WSHandler{
		AudioPlane:  func() *audio.Plane { return r.plane },
		VoiceEngine: func() bool { return true },
		GetStats:    func() (*StatsResponse, error) { return &StatsResponse{}, nil },
		VoiceSessionOpen: func(ctx context.Context, _, out, _ string, _ *CaptureProcessing) (VoiceSession, error) {
			r.mu.Lock()
			seq++
			id := fmt.Sprintf("vs-notice-%d", seq)
			inOpen, openErr, beforeSaid := r.inOpen, r.openErr, r.beforeSaid
			r.mu.Unlock()
			if beforeSaid != nil {
				beforeSaid(ctx, id)
			}
			VoiceOpening(ctx, id)
			if inOpen != nil {
				inOpen(ctx, id)
			}
			if openErr != nil {
				return nil, openErr
			}
			b, err := r.plane.BindOutput(id, out, true)
			if err != nil {
				return nil, err
			}
			ss := &outputStub{stubSession: stubSession{id: id, b: b, done: make(chan struct{})}, closes: make(chan string, 4)}
			r.mu.Lock()
			r.opened[id] = ss
			r.mu.Unlock()
			return ss, nil
		},
	}
	r.s = New("127.0.0.1", 0, h)
	server := httptest.NewTLSServer(http.HandlerFunc(r.s.handleWS))
	t.Cleanup(server.Close)
	r.s.AllowHost(server.Listener.Addr().String())
	r.addr = strings.TrimPrefix(server.URL, "https://")
	setNoticeHook(t, r.onWrite)
	return r
}

func setNoticeHook(t *testing.T, hook func(carrier, VoiceEvent)) {
	saved := keptNoticeWrite.Load()
	keptNoticeWrite.Store(&hook)
	t.Cleanup(func() { keptNoticeWrite.Store(saved) })
}

func (r *noticeRig) dial() (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), noticeBound)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "wss://"+r.addr+"/ws?interaction_version=1", &websocket.DialOptions{
		HTTPClient: testClient,
		HTTPHeader: http.Header{"Origin": []string{"https://" + r.addr}},
	})
	return conn, err
}

func (r *noticeRig) onWrite(conn carrier, ev VoiceEvent) {
	r.mu.Lock()
	p := r.plans[conn]
	if p != nil && (p.typ == "" || p.typ == ev.Type) {
		delete(r.plans, conn)
	} else {
		p = nil
	}
	r.mu.Unlock()
	if p == nil {
		return
	}
	if p.reached != nil {
		close(p.reached)
	}
	land := !p.fail
	if p.release != nil {
		select {
		case land = <-p.release:
		case <-time.After(noticeBound):
			land = false
		}
	}
	if !land {
		conn.CloseNow()
	}
}

func (r *noticeRig) plan(p *noticePage, typ string, w *writePlan) {
	w.typ = typ
	r.mu.Lock()
	r.plans[p.srv] = w
	r.mu.Unlock()
}

type noticePage struct {
	r    *noticeRig
	conn *websocket.Conn
	srv  carrier
	seen []ServerMessage
}

func (r *noticeRig) page() *noticePage {
	r.t.Helper()
	before := map[carrier]bool{}
	r.s.wsMu.Lock()
	for c := range r.s.wsConns {
		before[c] = true
	}
	r.s.wsMu.Unlock()
	p := &noticePage{r: r, conn: dialWS(r.t, r.addr)}
	for deadline := time.Now().Add(noticeBound); p.srv == nil; time.Sleep(2 * time.Millisecond) {
		r.s.wsMu.Lock()
		for c := range r.s.wsConns {
			if !before[c] {
				p.srv = c
			}
		}
		r.s.wsMu.Unlock()
		if time.Now().After(deadline) {
			r.t.Fatal("rig: the page's connection never reached the server")
		}
	}
	p.until(func(m ServerMessage) bool { return m.Type == "status" })
	return p
}

func (p *noticePage) until(stop func(ServerMessage) bool) {
	p.r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), noticeBound)
	defer cancel()
	for {
		_, data, err := p.conn.Read(ctx)
		if err != nil {
			p.r.t.Fatalf("rig: a page's read ended before what it waited for: %v (read so far %v)", err, p.kinds())
		}
		var m ServerMessage
		if err := json.Unmarshal(data, &m); err != nil {
			p.r.t.Fatalf("rig: %s: %v", data, err)
		}
		if m.Type == "voice_event" || m.Type == "voice_session" {
			p.seen = append(p.seen, m)
		}
		if stop(m) {
			return
		}
	}
}

func (p *noticePage) barrier(mark string) {
	p.r.t.Helper()
	p.r.s.broadcast(ServerMessage{Type: "voice_event", VoiceEvent: &VoiceEvent{Type: "barrier", Reason: mark}})
	p.until(func(m ServerMessage) bool {
		return m.Type == "voice_event" && m.VoiceEvent != nil && m.VoiceEvent.Type == "barrier" && m.VoiceEvent.Reason == mark
	})
}

func (p *noticePage) told(id, typ string) (n int, reason string) {
	for _, m := range p.seen {
		if m.Type == "voice_event" && m.VoiceEvent != nil && m.VoiceEvent.SessionID == id && m.VoiceEvent.Type == typ {
			n++
			reason = m.VoiceEvent.Reason
		}
	}
	return n, reason
}

func (p *noticePage) kinds() []string {
	var out []string
	for _, m := range p.seen {
		if m.VoiceEvent != nil {
			out = append(out, m.VoiceEvent.Type+":"+m.VoiceEvent.SessionID)
		} else {
			out = append(out, m.Type)
		}
	}
	return out
}

func (p *noticePage) open() string {
	p.r.t.Helper()
	sendMsg(p.r.t, p.conn, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: voiceOutputMode, Rate: 48000, Channels: 1}})
	p.until(func(m ServerMessage) bool { return m.Type == "voice_session" })
	last := p.seen[len(p.seen)-1]
	if last.VoiceSession == nil || last.VoiceSession.State != "open" {
		p.r.t.Fatalf("rig: the page's open was not answered open: %+v", last.VoiceSession)
	}
	return last.VoiceSession.SessionID
}

func (p *noticePage) leave() {
	p.r.t.Helper()
	p.conn.Close(websocket.StatusNormalClosure, "")
	for deadline := time.Now().Add(noticeBound); ; time.Sleep(2 * time.Millisecond) {
		if p.r.s.client(p.srv) == nil {
			return
		}
		if time.Now().After(deadline) {
			p.r.t.Fatal("rig: the server never let the page's connection go")
		}
	}
}

func failureOf(id, typ string) VoiceEvent {
	return VoiceEvent{SessionID: id, Type: typ, Reason: "the reason of " + typ + " for " + id}
}

func wantTold(t *testing.T, p *noticePage, who, id, typ string, want int) {
	t.Helper()
	n, reason := p.told(id, typ)
	if n != want {
		t.Fatalf("%s was told %s of %q %d times, want %d (read %v)", who, typ, id, n, want, p.kinds())
	}
	if want > 0 && reason != failureOf(id, typ).Reason {
		t.Fatalf("%s was told %s of %q with reason %q, want %q", who, typ, id, reason, failureOf(id, typ).Reason)
	}
}

func TestALaneFailureSaidWithNoPageIsToldBeforeTheNextPagesOpenIsAnswered(t *testing.T) {
	for _, typ := range []string{"failed", "host_fault"} {
		t.Run(typ, func(t *testing.T) {
			r := newNoticeRig(t)
			r.s.BroadcastVoiceEvent(failureOf("", typ))
			p := r.page()
			sendMsg(t, p.conn, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: voiceOutputMode, Rate: 48000, Channels: 1}})
			p.until(func(m ServerMessage) bool { return m.Type == "voice_session" })
			wantTold(t, p, "the page that connected after the lane failed", "", typ, 1)
			if p.seen[0].Type != "voice_event" {
				t.Fatalf("the lane's failure was not told before the open's answer: %v", p.kinds())
			}
			q := r.page()
			wantTold(t, q, "a page connecting after one was told", "", typ, 0)
		})
	}
}

func TestASessionFailureWhoseWriteToItsHolderFailedIsToldOnceToThePageThatConnectsNext(t *testing.T) {
	for _, typ := range []string{"failure", "host_fault"} {
		t.Run(typ, func(t *testing.T) {
			r := newNoticeRig(t)
			a := r.page()
			id := a.open()
			r.plan(a, typ, &writePlan{fail: true})
			r.s.BroadcastVoiceEvent(failureOf(id, typ))
			b := r.page()
			wantTold(t, b, "the page that connected next", id, typ, 1)
			c := r.page()
			wantTold(t, c, "a page connecting after it", id, typ, 0)
			b.barrier("after c")
			wantTold(t, b, "the page that connected next, again", id, typ, 1)
		})
	}
}

func TestAFailureAfterItsHolderLeftIsOwedPastThePagesThatHadTheLiveBroadcast(t *testing.T) {
	r := newNoticeRig(t)
	a := r.page()
	id := a.open()
	a.leave()
	d := r.page()
	r.s.BroadcastVoiceEvent(failureOf(id, "failure"))
	d.barrier("after the failure")
	wantTold(t, d, "the page connected at the failure", id, "failure", 1)
	b := r.page()
	wantTold(t, b, "the page that connected next", id, "failure", 1)
	d.barrier("after b")
	wantTold(t, d, "the page connected at the failure, again", id, "failure", 1)
}

func TestASessionsTwoNoticesAreEachToldOnceWhicheverComesFirst(t *testing.T) {
	for _, order := range [][2]string{{"host_fault", "failure"}, {"failure", "host_fault"}} {
		t.Run(order[0]+"_then_"+order[1], func(t *testing.T) {
			r := newNoticeRig(t)
			a := r.page()
			id := a.open()
			a.leave()
			r.s.BroadcastVoiceEvent(failureOf(id, order[0]))

			reached, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			setNoticeHook(t, func(conn carrier, ev VoiceEvent) {
				if ev.Type == order[0] {
					once.Do(func() {
						close(reached)
						select {
						case <-release:
						case <-time.After(noticeBound):
						}
					})
				}
			})
			conn, dialed := make(chan *websocket.Conn, 1), make(chan error, 1)
			go func() {
				c, err := r.dial()
				dialed <- err
				conn <- c
			}()
			select {
			case <-reached:
			case <-time.After(noticeBound):
				t.Fatal("the owed notice was never replayed to the page that connected")
			}
			r.s.BroadcastVoiceEvent(failureOf(id, order[1]))
			close(release)
			if err := <-dialed; err != nil {
				t.Fatalf("rig: dial: %v", err)
			}
			b := &noticePage{r: r, conn: <-conn}
			t.Cleanup(func() { b.conn.CloseNow() })
			b.until(func(m ServerMessage) bool { return m.Type == "status" })
			b.barrier("after both")
			wantTold(t, b, "the page that connected", id, order[0], 1)
			wantTold(t, b, "the page that connected", id, order[1], 1)
			c := r.page()
			wantTold(t, c, "the next page", id, order[0], 0)
			wantTold(t, c, "the next page", id, order[1], 1)
		})
	}
}

func TestAnOwedNoticeReachesExactlyOneOfTwoPagesConnectingTogether(t *testing.T) {
	r := newNoticeRig(t)
	a := r.page()
	id := a.open()
	a.leave()
	r.s.BroadcastVoiceEvent(failureOf(id, "failure"))
	w := &writePlan{reached: make(chan struct{}), release: make(chan bool, 1)}
	var first sync.Once
	setNoticeHook(t, func(conn carrier, ev VoiceEvent) {
		hold := false
		first.Do(func() { hold = true })
		if !hold {
			return
		}
		close(w.reached)
		select {
		case land := <-w.release:
			if !land {
				conn.CloseNow()
			}
		case <-time.After(noticeBound):
			conn.CloseNow()
		}
	})
	dialed := make(chan error, 1)
	go func() {
		c, err := r.dial()
		if err == nil {
			t.Cleanup(func() { c.CloseNow() })
		}
		dialed <- err
	}()
	select {
	case <-w.reached:
	case <-time.After(noticeBound):
		t.Fatal("the owed notice was never written to the first page")
	}
	if err := <-dialed; err != nil {
		t.Fatalf("rig: dial: %v", err)
	}
	c := r.page()
	w.release <- false
	c.awaitTold(id, "failure")
	c.barrier("after the first page's write failed")
	wantTold(t, c, "the second page", id, "failure", 1)
	d := r.page()
	wantTold(t, d, "a third page", id, "failure", 0)
}

func TestAPageConnectedWhileTheHoldersWriteIsPendingIsToldIfThatWriteFails(t *testing.T) {
	for _, lands := range []bool{false, true} {
		t.Run(fmt.Sprintf("holder_write_lands_%v", lands), func(t *testing.T) {
			r := newNoticeRig(t)
			a := r.page()
			id := a.open()
			w := &writePlan{reached: make(chan struct{}), release: make(chan bool, 1)}
			r.plan(a, "failure", w)
			said := make(chan struct{})
			go func() { r.s.BroadcastVoiceEvent(failureOf(id, "failure")); close(said) }()
			select {
			case <-w.reached:
			case <-time.After(noticeBound):
				t.Fatal("the failure was never written to its holder")
			}
			b := r.page()
			wantTold(t, b, "the page that connected while the holder's write was pending", id, "failure", 0)
			w.release <- lands
			<-said
			b.barrier("after the holder's write")
			want := 1
			if lands {
				want = 0
			}
			wantTold(t, b, "the page connected while the holder's write was pending", id, "failure", want)
		})
	}
}

func TestOnlyASessionAPageHeldHasItsFailureKept(t *testing.T) {
	r := newNoticeRig(t)
	r.s.BroadcastVoiceEvent(failureOf("vs-outside", "failure"))
	b := r.page()
	wantTold(t, b, "a page connecting after an outside session's failure", "vs-outside", "failure", 0)
	b.leave()
	a := r.page()
	id := a.open()
	a.leave()
	r.s.BroadcastVoiceEvent(failureOf(id, "failure"))
	c := r.page()
	wantTold(t, c, "a page connecting after a held session's failure", id, "failure", 1)
}

func TestAFailureBeforeTheSessionIsInstalledIsTheAskingPagesOwn(t *testing.T) {
	for _, lands := range []bool{true, false} {
		t.Run(fmt.Sprintf("write_to_the_asking_page_lands_%v", lands), func(t *testing.T) {
			r := newNoticeRig(t)
			a := r.page()
			opened := make(chan string, 1)
			r.mu.Lock()
			r.inOpen = func(_ context.Context, sid string) {
				if !lands {
					r.plan(a, "failure", &writePlan{fail: true})
				}
				r.s.BroadcastVoiceEvent(failureOf(sid, "failure"))
				opened <- sid
			}
			r.mu.Unlock()
			sendMsg(t, a.conn, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: voiceOutputMode, Rate: 48000, Channels: 1}})
			var id string
			select {
			case id = <-opened:
			case <-time.After(noticeBound):
				t.Fatal("rig: the open never said its id")
			}
			if lands {
				a.until(func(m ServerMessage) bool { return m.Type == "voice_session" })
			}
			b := r.page()
			want := 0
			if !lands {
				want = 1
			}
			wantTold(t, b, "the page that connected after the early failure", id, "failure", want)
		})
	}
}

func TestAFaultOfAnOpenThatNeverInstalledIsOwedIfItsAskingPageMissedIt(t *testing.T) {
	for _, missed := range []bool{true, false} {
		t.Run(fmt.Sprintf("asking_page_missed_it_%v", missed), func(t *testing.T) {
			r := newNoticeRig(t)
			a := r.page()
			opened := make(chan string, 1)
			proceed := make(chan struct{})

			var once sync.Once
			release := func() { once.Do(func() { close(proceed) }) }
			t.Cleanup(release)
			r.mu.Lock()
			r.openErr = ErrVoiceEngineUnavailable
			r.inOpen = func(_ context.Context, sid string) {
				opened <- sid
				if missed {
					<-proceed
				}
				r.s.BroadcastVoiceEvent(failureOf(sid, "host_fault"))
			}
			r.mu.Unlock()
			sendMsg(t, a.conn, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: voiceOutputMode, Rate: 48000, Channels: 1}})
			var id string
			select {
			case id = <-opened:
			case <-time.After(noticeBound):
				t.Fatal("rig: the open never said its id")
			}
			if missed {

				a.conn.CloseNow()

				if !r.awaitLeaveBegun(a) {
					t.Fatal("rig: the server never began to let the asking page go")
				}
				release()
				for deadline := time.Now().Add(noticeBound); r.s.client(a.srv) != nil; time.Sleep(2 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("rig: the server never let the asking page go")
					}
				}
			} else {
				a.until(func(m ServerMessage) bool { return m.Type == "voice_session" })
				wantTold(t, a, "the asking page", id, "host_fault", 1)
			}
			r.s.VoiceSessionRetired(id)
			b := r.page()
			want := 0
			if missed {
				want = 1
			}
			wantTold(t, b, "the page that connected after", id, "host_fault", want)
		})
	}
}

func (r *noticeRig) awaitLeaveBegun(p *noticePage) bool {
	for deadline := time.Now().Add(noticeBound); ; time.Sleep(2 * time.Millisecond) {
		cl := r.s.client(p.srv)
		if cl == nil {
			return true
		}
		cl.vmu.Lock()
		begun := cl.opening == nil
		cl.vmu.Unlock()
		if begun {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
	}
}

func TestAFaultOfAnOpenWhosePageLeftBeforeItSaidItsIdIsOwed(t *testing.T) {
	r := newNoticeRig(t)
	a := r.page()
	var id string
	r.mu.Lock()
	r.openErr = ErrVoiceEngineUnavailable
	r.beforeSaid = func(context.Context, string) {
		a.conn.CloseNow()
		if !r.awaitLeaveBegun(a) {
			t.Error("rig: the server never began to let the asking page go")
		}
	}
	r.inOpen = func(_ context.Context, sid string) {
		r.mu.Lock()
		id = sid
		r.mu.Unlock()
		r.s.BroadcastVoiceEvent(failureOf(sid, "host_fault"))
	}
	r.mu.Unlock()
	sendMsg(t, a.conn, ClientMessage{Type: "voice_session", Voice: &VoiceRequest{Action: "open", Mode: voiceOutputMode, Rate: 48000, Channels: 1}})
	for deadline := time.Now().Add(noticeBound); r.s.client(a.srv) != nil; time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("rig: the server never let the asking page go")
		}
	}
	r.mu.Lock()
	got := id
	r.mu.Unlock()
	if got == "" {
		t.Fatal("rig: the open never said its id")
	}
	r.s.VoiceSessionRetired(got)
	b := r.page()
	wantTold(t, b, "the page that connected after", got, "host_fault", 1)
}

func TestAHeldSessionsRecordGoesAtItsRetirementOnceNothingIsOwed(t *testing.T) {
	r := newNoticeRig(t)
	a := r.page()
	id := a.open()
	held := func() bool {
		r.s.voiceNotices.mu.Lock()
		defer r.s.voiceNotices.mu.Unlock()
		return r.s.voiceNotices.held[id] != nil
	}
	if !held() {
		t.Fatal("the session a page opened is not recorded as held")
	}
	a.leave()
	r.s.BroadcastVoiceEvent(failureOf(id, "failure"))
	r.s.VoiceSessionRetired(id)
	if !held() {
		t.Fatal("a retired session's record went while its failure was still owed")
	}
	b := r.page()
	wantTold(t, b, "the page that connected", id, "failure", 1)
	if held() {
		t.Fatal("a retired session's record stayed after its last notice was settled")
	}
	r.s.BroadcastVoiceEvent(failureOf(id, "host_fault"))
	c := r.page()
	wantTold(t, c, "a page connecting after the record went", id, "host_fault", 0)
}

func TestNoOtherVoiceEventIsKeptForTheNextPage(t *testing.T) {
	r := newNoticeRig(t)
	a := r.page()
	id := a.open()
	a.leave()
	for _, typ := range []string{"transcript_final", "reply_refused", "closed", "drain_refused"} {
		r.s.BroadcastVoiceEvent(failureOf(id, typ))
	}
	r.s.BroadcastVoiceEvent(VoiceEvent{Type: "closed", Reason: "the lane closed cleanly"})
	b := r.page()
	if len(b.seen) != 0 {
		t.Fatalf("a page connecting after events that are not failures was told %v", b.kinds())
	}
}
