package dashboard

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
)

const voiceReconnectDriver = `
import { send, wsReady } from '/ws.js';
const result = b => fetch('/__result', { method: 'POST', body: b });
const sleep = ms => new Promise(r => setTimeout(r, ms));
(async () => {
  try {
    const want = WANT_LINE;
    let end = Date.now() + 60000;
    while (!wsReady()) {
      if (Date.now() > end) return result('FAIL: the page never connected');
      await sleep(50);
    }
    send({ type: 'voice_session', voice: { action: 'open', mode: 'output', rate: 48000, channels: 1 } });
    end = Date.now() + 90000;
    for (;;) {
      const el = document.getElementById('voice-transcript');
      const drawn = el && !el.hidden && el.getClientRects().length > 0;
      if (drawn && el.classList.contains('failed') && el.textContent === want) return result('OK\n' + el.textContent);
      if (Date.now() > end) {
        return result('FAIL: the voice line, after the page connected again, read ' + JSON.stringify(el && el.textContent) +
          ' (drawn ' + drawn + ', hidden ' + (el && el.hidden) + ', class ' + (el && el.className) + ', connected ' + wsReady() + ')');
      }
      await sleep(50);
    }
  } catch (e) {
    result('FAIL: ' + e);
  }
})();
`

func reconnectRig(t *testing.T, s *Server, results chan<- string, gate <-chan struct{}, stubs map[string]string) (string, *atomic.Int32, *atomic.Bool) {
	t.Helper()
	var admitted atomic.Int32
	var again atomic.Bool
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/__result":
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			select {
			case results <- string(body):
			default:
			}
			rw.WriteHeader(http.StatusNoContent)
			return
		case "/ws":
			if admitted.Add(1) > 1 {
				select {
				case <-gate:
					again.Store(true)
				case <-r.Context().Done():
					return
				}
			}
		}
		if stub, ok := stubs[r.URL.Path]; ok {
			rw.Header().Set("Content-Type", "text/javascript")
			io.WriteString(rw, stub)
			return
		}
		s.server.Handler.ServeHTTP(rw, r)
	}))
	t.Cleanup(srv.Close)
	s.AllowHost(srv.Listener.Addr().String())
	srv.Start()
	st, err := s.issueAccessCode(s.auth.Load(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	return srv.URL + accessCodeLink("", st.Code), &admitted, &again
}

func TestAFailureThePageMissedIsDrawnWhenItConnectsAgain(t *testing.T) {
	engines := resolveEngines(t)
	if len(engines) == 0 {
		skipWithoutEngines(t)
	}
	const reason = "the reason the page missed while it was away"
	for _, kind := range []struct{ typ, line string }{
		{"failure", "The speech engine failed: " + reason + "."},
		{"host_fault", "The host stopped listening to this voice session: " + reason + "."},
	} {
		for _, found := range engines {
			t.Run(kind.typ+"/"+found.engine.name, func(t *testing.T) {
				plane := audio.NewPlane()
				const id = "vs-browser-reconnect"
				opened := make(chan *outputStub, 1)
				var wasOpened atomic.Bool
				h := &WSHandler{
					GetStats:    func() (*StatsResponse, error) { return &StatsResponse{Born: true, Name: "ReconnectFixture"}, nil },
					AudioPlane:  func() *audio.Plane { return plane },
					VoiceEngine: func() bool { return true },
					VoiceSessionOpen: func(ctx context.Context, _, out, _ string, _ *CaptureProcessing) (VoiceSession, error) {
						VoiceOpening(ctx, id)
						b, err := plane.BindOutput(id, out, true)
						if err != nil {
							return nil, err
						}
						ss := &outputStub{stubSession: stubSession{id: id, b: b, done: make(chan struct{})}, closes: make(chan string, 4)}
						wasOpened.Store(true)
						select {
						case opened <- ss:
						default:
						}
						return ss, nil
					},
				}
				s := New("127.0.0.1", 0, h)
				s.SetAccessToken(true, pageKeyTestToken)
				ctx, cancel := context.WithCancel(context.Background())
				gate := make(chan struct{})
				var gateOnce sync.Once
				openGate := func() { gateOnce.Do(func() { close(gate) }) }
				var ended sync.Once
				var session *outputStub
				var sessionMu sync.Mutex
				var said sync.WaitGroup
				var failureSaid atomic.Bool
				var holderMu sync.Mutex
				var heldBy carrier

				replacement := func() bool {
					holderMu.Lock()
					old := heldBy
					holderMu.Unlock()
					s.wsMu.Lock()
					defer s.wsMu.Unlock()
					for c := range s.wsConns {
						if c != old {
							return true
						}
					}
					return false
				}
				reported := make(chan string, 4)
				results := make(chan string, 4)
				driver := strings.Replace(voiceReconnectDriver, "WANT_LINE", strconv.Quote(kind.line), 1)
				start, admitted, again := reconnectRig(t, s, reported, gate, map[string]string{"/custom.js": driver})

				t.Cleanup(func() {
					cancel()
					openGate()
					sessionMu.Lock()
					ss := session
					sessionMu.Unlock()
					if ss != nil {
						ended.Do(func() {
							close(ss.done)
							ss.b.Release()
						})
					}
					said.Wait()
					sctx, scancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer scancel()
					if err := s.Shutdown(sctx); err != nil {
						t.Errorf("the dashboard did not shut down within its bound: %v", err)
					}
				})
				said.Add(2)

				go func() {
					defer said.Done()
					select {
					case r := <-reported:
						state := fmt.Sprintf("[%s] opened=%v failure-said=%v second-connection-after-the-failure=%v replacement-connected=%v connections=%d",
							kind.typ, wasOpened.Load(), failureSaid.Load(), again.Load(), replacement(), admitted.Load())
						if drawn, ok := strings.CutPrefix(r, "OK\n"); ok {
							if admitted.Load() == 2 && again.Load() && failureSaid.Load() {
								r = "OK\n" + state + ": drawn: " + drawn
							} else {
								r = "FAIL: " + state + ": the page drew the line, but not by one second connection after the failure"
							}
						} else {
							r = "FAIL: " + state + ": " + strings.TrimPrefix(r, "FAIL: ")
						}
						results <- r
					case <-ctx.Done():
					}
				}()
				go func() {
					defer said.Done()
					var ss *outputStub
					select {
					case ss = <-opened:
					case <-ctx.Done():
						return
					}
					sessionMu.Lock()
					session = ss
					sessionMu.Unlock()

					var holder carrier
					for holder == nil && ctx.Err() == nil {
						s.wsMu.Lock()
						conns := make(map[carrier]*wsClient, len(s.wsConns))
						for c, cl := range s.wsConns {
							conns[c] = cl
						}
						s.wsMu.Unlock()
						for c, cl := range conns {
							cl.vmu.Lock()
							if cl.voice != nil && cl.voice.session != nil && cl.voice.session.ID() == id {
								holder = c
							}
							cl.vmu.Unlock()
						}
						time.Sleep(20 * time.Millisecond)
					}
					if holder == nil {
						return
					}
					holderMu.Lock()
					heldBy = holder
					holderMu.Unlock()
					s.dropConn(holder)
					for s.client(holder) != nil && ctx.Err() == nil {
						time.Sleep(10 * time.Millisecond)
					}
					s.BroadcastVoiceEvent(VoiceEvent{SessionID: id, Type: kind.typ, Reason: reason})
					failureSaid.Store(true)
					openGate()
				}()
				runServerInOneEngine(t, found.engine, found.path, start, results, 0, 0, 0)
			})
		}
	}
}
