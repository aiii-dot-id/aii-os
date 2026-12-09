package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/bbb"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost/pluginhosttest"
)

func TestAHostFaultOnALiveSessionAsksTheEngineToAbortItAndHoldsItUntilItsEnd(t *testing.T) {

	const faultBound, heldBound = 5 * time.Second, 5 * time.Second

	t.Run("positive control: the application's own abort of the session reaches this engine", func(t *testing.T) {
		r := newFaultRig(t, "id.engine.control")
		id := r.open(t)
		r.a.abortVoiceSessionsUnderSafe("positive control")
		r.awaitAbort(t, id, safeAbortBound, func() string {
			return "the rig's engine never saw SAFE's abort of the session: the rig cannot see an abort at all"
		})
	})

	t.Run("a host fault on a live session asks the engine to abort it and holds it until its end", func(t *testing.T) {
		r := newFaultRig(t, "id.engine.faulted")
		id := r.open(t)
		h := r.a.voiceHandle(id)
		if h == nil || !r.ap.Pinned() {
			t.Fatalf("rig: the session opened is held (%v) and pins its engine (%v)", h != nil, r.ap.Pinned())
		}

		r.event(`{"type":"synthesis_start","synthesis_id":"syn-unowned","output_stream":7,"sequence":1}`)
		select {
		case <-h.Done():
		case <-time.After(faultBound):
			t.Fatalf("rig: the fault never reached the session's Done within %s (faulted %v: %q)", faultBound, r.v.Faulted(), r.v.FaultReason())
		}
		if !r.v.Faulted() || !strings.Contains(r.v.FaultReason(), "without a session_id") {
			t.Fatalf("rig: the session's fault is the host's own: faulted %v, %q", r.v.Faulted(), r.v.FaultReason())
		}
		if !r.v.IsOpen() || !r.ap.Pinned() {
			t.Fatalf("rig: a host fault is not the engine's word; the session is still open (%v) and pinned (%v)", r.v.IsOpen(), r.ap.Pinned())
		}
		r.awaitAbort(t, id, safeAbortBound, func() string {
			return fmt.Sprintf("NO ABORT OWNER: the host faulted live session %s (%s) and no abort of it reached the engine within %s. At the engine the session is still open (%v) and pinned (%v); the application still holds it: %v",
				id, r.v.FaultReason(), safeAbortBound, r.v.IsOpen(), r.ap.Pinned(), r.a.voiceHandle(id) != nil)
		})
		if r.a.voiceHandle(id) == nil {
			t.Fatalf("the application let session %s go at the host's fault, before the engine's terminal word (the session is still open: %v, pinned: %v)", id, r.v.IsOpen(), r.ap.Pinned())
		}

		r.event(fmt.Sprintf(`{"type":"session_end","session_id":%q,"sequence":2}`, id))
		select {
		case <-r.ap.PinReleased():
		case <-time.After(heldBound):
			t.Fatalf("rig: the engine's session_end did not release the pin within %s", heldBound)
		}
		deadline := time.Now().Add(heldBound)
		for r.a.voiceHandle(id) != nil {
			if time.Now().After(deadline) {
				t.Fatalf("the application still holds session %s %s after the engine's terminal word", id, heldBound)
			}
			time.Sleep(5 * time.Millisecond)
		}
	})
}

type faultRig struct {
	a      *App
	ap     *pluginhost.ActivePlugin
	v      *pluginhost.VoiceSession
	ctx    context.Context
	frames chan []byte
	closes chan engineClose

	lifecycle atomic.Value

	openAsked chan string
	openHold  chan struct{}

	bindings sync.Map

	stopLane context.CancelFunc

	closeRefusal atomic.Value
}

func (r *faultRig) holdUntilItsEnd(v *pluginhost.VoiceSession, id string, b *audio.Binding) {
	r.bindings.Store(id, b)
	ended := v.PinReleased()
	go func() {
		<-ended
		b.Release()
	}()
}

func (r *faultRig) statusLifecycle() string {
	if lc, ok := r.lifecycle.Load().(string); ok && lc != "" {
		return lc
	}
	return "open"
}

type engineClose struct{ session, mode, reason string }

func newFaultRig(t *testing.T, engineID string) *faultRig {
	t.Helper()
	a := speechRouteApp(t, "", engineID)
	ctx, cancel := context.WithCancel(context.Background())
	pr, pw := io.Pipe()
	frames := make(chan []byte, 16)
	c := pluginhosttest.SessionClientFrames(frames, pw, 32)
	v := pluginhost.NewVoiceSession(c)
	r := &faultRig{a: a, v: v, ctx: ctx, frames: frames, closes: make(chan engineClose, 8), stopLane: cancel}
	clientDone, engineDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(clientDone); _ = c.Run(ctx) }()
	go func() {
		defer close(engineDone)
		for {
			raw, err := bbb.ReadFrame(pr, bbb.MaxControlFrameBytes)
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage `json:"id"`
				Params struct {
					Operation string `json:"operation"`
					Arguments struct {
						SessionID string `json:"session_id"`
						Mode      string `json:"mode"`
						Reason    string `json:"reason"`
					} `json:"arguments"`
				} `json:"params"`
			}
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			result := `{"accepted":true}`
			switch req.Params.Operation {
			case "speech.session.open":
				if r.openHold != nil {
					select {
					case r.openAsked <- req.Params.Arguments.SessionID:
					default:
					}
					select {
					case <-r.openHold:
					case <-ctx.Done():
						return
					}
				}
			case "speech.session.close":
				select {
				case r.closes <- engineClose{req.Params.Arguments.SessionID, req.Params.Arguments.Mode, req.Params.Arguments.Reason}:
				case <-ctx.Done():
					return
				}
			case "speech.session.status":
				result = fmt.Sprintf(`{"session_id":%q,"state_sequence":1,"lifecycle":%q}`, req.Params.Arguments.SessionID, r.statusLifecycle())
			}
			frame := fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result)
			if refusal, _ := r.closeRefusal.Load().(string); refusal != "" && req.Params.Operation == "speech.session.close" && req.Params.Arguments.Mode == "drain" {
				frame = fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":%s}`, req.ID, refusal)
			}
			select {
			case frames <- []byte(frame):
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		_ = pr.Close()
		_ = pw.Close()
		<-clientDone
		<-engineDone
	})
	r.ap = pluginWithTestVoice(&pluginhost.ActivePlugin{ID: engineID, Title: engineID}, v)
	a.pluginMu.Lock()
	a.plugins = append(a.plugins, r.ap)
	a.pluginMu.Unlock()
	prev := voiceEngineOpen
	t.Cleanup(func() { voiceEngineOpen = prev })
	voiceEngineOpen = func(v *pluginhost.VoiceSession, ctx context.Context, id string, b *audio.Binding, args map[string]any) error {

		err := v.Open(ctx, id, args)
		if b == nil {
			return err
		}
		var refusedFormat *pluginhost.FormatRefusedError
		if err != nil && !pluginhost.IsAdmissionUnknown(err) && !errors.As(err, &refusedFormat) {
			b.Release()
			return err
		}
		r.holdUntilItsEnd(v, id, b)
		return err
	}
	return r
}

func (r *faultRig) open(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
	defer cancel()
	sess, err := r.a.OpenVoiceSession(ctx, "", "spk", voiceOutputMode, nil)
	if err != nil {
		t.Fatalf("rig: the open: %v", err)
	}
	return sess.ID()
}

func (r *faultRig) event(params string) {
	r.frames <- []byte(`{"jsonrpc":"2.0","method":"session.event","params":` + params + `}`)
}

func (r *faultRig) awaitAbort(t *testing.T, id string, bound time.Duration, missing func() string) {
	t.Helper()
	timer := time.NewTimer(bound)
	defer timer.Stop()
	var seen []engineClose
	for {
		select {
		case c := <-r.closes:
			if c.session == id && c.mode == "abort" {
				return
			}
			seen = append(seen, c)
		case <-timer.C:
			t.Fatalf("%s (closes the engine did see: %+v)", missing(), seen)
		}
	}
}
