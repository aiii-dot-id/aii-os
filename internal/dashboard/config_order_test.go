package dashboard

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type orderPage struct {
	mu     sync.Mutex
	frames []ServerMessage
	wrote  chan struct{}
}

func (p *orderPage) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	<-ctx.Done()
	return 0, nil, ctx.Err()
}
func (p *orderPage) Write(_ context.Context, _ websocket.MessageType, b []byte) error {
	var m ServerMessage
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	p.mu.Lock()
	p.frames = append(p.frames, m)
	p.mu.Unlock()
	select {
	case p.wrote <- struct{}{}:
	default:
	}
	return nil
}
func (p *orderPage) Close(websocket.StatusCode, string) error { return nil }
func (p *orderPage) CloseNow() error                          { return nil }

func (p *orderPage) configs() []ServerMessage {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []ServerMessage
	for _, m := range p.frames {
		if m.Type == "config" && m.Config != nil {
			out = append(out, m)
		}
	}
	return out
}

func (p *orderPage) answered(reqID string) bool {
	for _, m := range p.configs() {
		if m.RequestID == reqID {
			return true
		}
	}
	return false
}

type orderRig struct {
	s       *Server
	h       *WSHandler
	page    *orderPage
	cl      *wsClient
	version atomic.Int64
}

func newOrderRig() *orderRig {
	r := &orderRig{}
	r.h = &WSHandler{GetConfig: r.reading}
	r.s = New("127.0.0.1", 0, r.h)
	r.page = &orderPage{wrote: make(chan struct{}, 1)}
	r.cl = &wsClient{}
	r.s.wsMu.Lock()
	r.s.wsConns[r.page] = r.cl
	r.s.wsMu.Unlock()
	return r
}

func (r *orderRig) reading() *ConfigState {
	return &ConfigState{LLM: LLMConfigState{ResolvedModel: "v" + strconv.FormatInt(r.version.Load(), 10)}}
}

func (r *orderRig) save(reqID string) {
	r.s.wsConfigSet(context.Background(), r.page, r.cl, ClientMessage{Type: "config_set", RequestID: reqID, Config: map[string]any{"prompt.recent_turns": float64(3)}})
}

func (r *orderRig) check(t *testing.T, reqID, want, held string) {
	t.Helper()
	order := r.orderOf()
	newest, ack := int64(-1), -1
	for i, m := range r.page.configs() {
		v, _ := strconv.ParseInt(strings.TrimPrefix(m.Config.LLM.ResolvedModel, "v"), 10, 64)
		if v < newest {
			t.Fatalf("%s: an older reading reached the page after a newer one: %v", held, order)
		}
		newest = v
		if m.RequestID == reqID {
			ack = i
		}
	}
	if ack < 0 {
		t.Fatalf("%s: the save was not answered: %v", held, order)
	}
	a := r.page.configs()[ack].Config
	if a.LLM.ResolvedModel != want || len(a.RestartRequired) != 1 || a.RestartRequired[0] != "dashboard.port" || !a.LLM.Answered {
		t.Fatalf("%s: the save's answer is not the reading %s with what only it carries: %+v (%v)", held, want, a, order)
	}
}

func (r *orderRig) orderOf() []string {
	var order []string
	for _, m := range r.page.configs() {
		order = append(order, m.RequestID+":"+m.Config.LLM.ResolvedModel)
	}
	return order
}

func (r *orderRig) saveCommits(took chan<- struct{}, release <-chan struct{}) {
	r.h.SetConfig = func(map[string]any) (*ConfigState, error) {
		r.version.Add(1)
		st := r.reading()
		st.RestartRequired = []string{"dashboard.port"}
		st.LLM.Answered = true
		if took != nil {
			close(took)
			<-release
		}
		return st, nil
	}
}

func TestAConfigReadingNeverReachesAPageAfterANewerOne(t *testing.T) {
	for _, held := range []string{"a broadcast", "a query"} {
		t.Run(held, func(t *testing.T) {
			r := newOrderRig()
			r.saveCommits(nil, nil)
			tookOld, release := make(chan struct{}), make(chan struct{})
			var hold atomic.Bool
			hold.Store(true)
			r.h.GetConfig = func() *ConfigState {
				st := r.reading()
				if hold.CompareAndSwap(true, false) {
					close(tookOld)
					<-release
				}
				return st
			}
			atLock := make(chan struct{})
			r.s.configSendHook = func(reqID string) {
				if reqID == "save-1" {
					close(atLock)
				}
			}
			heldDone := make(chan struct{})
			go func() {
				defer close(heldDone)
				if held == "a broadcast" {
					r.s.BroadcastConfig()
				} else {
					r.s.queryConfig(context.Background(), r.page, r.h, "q-1")
				}
			}()
			<-tookOld
			saved := make(chan struct{})
			go func() { defer close(saved); r.save("save-1") }()
			deadline := time.NewTimer(time.Minute)
			defer deadline.Stop()
		wait:
			for !r.page.answered("save-1") {
				select {
				case <-atLock:
					break wait
				case <-r.page.wrote:
				case <-deadline.C:
					close(release)
					t.Fatal("the save's answer neither reached the page nor came to the lock within a minute")
				}
			}
			close(release)
			<-heldDone
			<-saved
			r.check(t, "save-1", "v1", held)
		})
	}
	t.Run("a newer change before the save answers", func(t *testing.T) {
		r := newOrderRig()
		took, release := make(chan struct{}), make(chan struct{})
		r.saveCommits(took, release)
		saved := make(chan struct{})
		go func() { defer close(saved); r.save("save-1") }()
		<-took
		r.version.Add(1)
		r.s.queryConfig(context.Background(), r.page, r.h, "q-1")
		close(release)
		<-saved
		r.check(t, "save-1", "v2", "a newer change")
	})
}
