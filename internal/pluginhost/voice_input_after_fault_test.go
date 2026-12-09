package pluginhost

import (
	"bytes"
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
)

var afterFaultMicFrame = []byte{0xA5, 0x5A}

const afterFaultMarkerStream = 0xFFFFFFFF

type heldMic struct {
	entered chan struct{}
	release chan struct{}
	bound   time.Duration
	reads   int
}

func (m *heldMic) Format() audio.Format { return mono16k }
func (m *heldMic) Close() error         { return nil }
func (m *heldMic) Read(ctx context.Context) (audio.Frame, error) {
	m.reads++
	switch m.reads {
	case 1:
		return audio.Frame{Kind: audio.KindPCM, Start: 0, PCM: []byte{1, 0}}, nil
	case 2:
		close(m.entered)
		select {
		case <-m.release:
			return audio.Frame{Kind: audio.KindPCM, Start: 1, PCM: append([]byte(nil), afterFaultMicFrame...)}, nil
		case <-time.After(m.bound):
			return audio.Frame{}, errors.New("the test never let the held read return")
		}
	default:
		select {
		case <-ctx.Done():
			return audio.Frame{}, ctx.Err()
		case <-time.After(m.bound):
			return audio.Frame{}, errors.New("the pump's context never ended")
		}
	}
}

type engineInput struct {
	pair *audioPair
	w    *io.PipeWriter
	mu   sync.Mutex
	got  []audio.Frame
	done chan struct{}

	armed   atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (e *engineInput) Write(b []byte) (int, error) {
	if e.armed.CompareAndSwap(true, false) {
		close(e.entered)
		<-e.release
	}
	return e.w.Write(b)
}

func (e *engineInput) hold() { e.armed.Store(true) }

func (e *engineInput) letGo() {
	select {
	case <-e.release:
	default:
		close(e.release)
	}
}

func newEngineInput(t *testing.T, p *audioPair) *engineInput {
	t.Helper()
	r, w := io.Pipe()
	e := &engineInput{pair: p, w: w, done: make(chan struct{}), entered: make(chan struct{}), release: make(chan struct{})}
	p.wmu.Lock()
	p.in = e
	p.wmu.Unlock()
	go func() {
		defer close(e.done)
		for {
			fr, err := audio.ReadFrame(r)
			if err != nil {
				return
			}
			e.mu.Lock()
			e.got = append(e.got, fr)
			e.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		e.letGo()
		_ = w.Close()
		_ = r.Close()
		auditAudioJoin(t, "the engine's input recorder", e.done)
	})
	return e
}

func (e *engineInput) caughtUp(t *testing.T, bound time.Duration) {
	t.Helper()
	wrote := make(chan error, 1)
	go func() {
		e.pair.wmu.Lock()
		defer e.pair.wmu.Unlock()
		wrote <- audio.WriteFrame(e.w, audio.Frame{Kind: audio.KindDiscontinuity, Stream: afterFaultMarkerStream})
	}()
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatalf("rig: the marker to the engine's recorder: %v", err)
		}
	case <-time.After(bound):
		t.Fatalf("rig: the engine's recorder did not read the marker within %s", bound)
	}
}

func (e *engineInput) frames() []audio.Frame {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []audio.Frame
	for _, fr := range e.got {
		if fr.Stream != afterFaultMarkerStream {
			out = append(out, fr)
		}
	}
	return out
}

func TestAMicrophoneFrameReadAfterAHostFaultNeverReachesTheEngine(t *testing.T) {

	const bound = 5 * time.Second
	x := openListening(t, "s-mic", bound)
	h, engine, mic, pump := x.h, x.engine, x.mic, x.pump

	x.fault(t)

	close(mic.release)
	select {
	case <-pump.Done():
	case <-time.After(bound):
		t.Fatalf("the session's pump did not end within %s of its microphone returning a frame after the fault", bound)
	}
	engine.caughtUp(t, bound)
	for _, fr := range engine.frames()[1:] {
		if fr.Kind == audio.KindPCM && bytes.Equal(fr.PCM, afterFaultMicFrame) {
			t.Fatalf("A MICROPHONE FRAME READ AFTER A HOST FAULT REACHED THE ENGINE: frame %+v, returned by the microphone after the session's Untrusted fired (%s), was written into the engine",
				fr, h.v.FaultReason())
		}
		if fr.Kind == audio.KindEnd {
			t.Fatalf("the microphone's input was ended into the engine after the host's fault, though nothing finished it: %+v", fr)
		}
		t.Fatalf("the engine was written a frame after the host's fault: %+v", fr)
	}
	if _, inErr, _ := pump.Errors(); inErr != nil {
		t.Fatalf("the input pump ended at the fault with a break counted: %v", inErr)
	}

	x.heldUntilTheEnd(t)
}

type listening struct {
	h         *auditAudioHarness
	id        string
	engine    *engineInput
	mic       *heldMic
	pump      *audio.Pump
	binding   *audio.Binding
	owner     *audioTaker
	untrusted <-chan struct{}
	bound     time.Duration
}

func openListening(t *testing.T, id string, bound time.Duration) *listening {
	t.Helper()
	h := auditNewAudioHarness(t)
	engine := newEngineInput(t, h.v.pair)
	mic := &heldMic{entered: make(chan struct{}), release: make(chan struct{}), bound: bound}
	t.Cleanup(func() {
		select {
		case <-mic.release:
		default:
			close(mic.release)
		}
	})
	plane := audio.NewPlane()
	if err := plane.Register(&audio.Endpoint{ID: "mic", Source: mic}); err != nil {
		t.Fatal(err)
	}
	if err := plane.Register(&audio.Endpoint{ID: "speaker", Sink: audio.NewCaptureSink(mono16k)}); err != nil {
		t.Fatal(err)
	}
	b, err := plane.Bind(id, "mic", "speaker", true)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.v.OpenWithAudio(h.ctx, id, b, nil); err != nil {
		t.Fatal(err)
	}
	_, pump := h.v.Audio()
	h.v.mu.Lock()
	owner := h.v.owner
	h.v.mu.Unlock()
	if pump == nil || owner == nil {
		t.Fatalf("rig: the admitted session has a pump (%v) and a claim on the pair (%v)", pump != nil, owner != nil)
	}
	x := &listening{h: h, id: id, engine: engine, mic: mic, pump: pump, binding: b, owner: owner, untrusted: h.v.Untrusted(), bound: bound}
	select {
	case <-mic.entered:
	case <-time.After(bound):
		t.Fatalf("rig: the pump never began its second read within %s", bound)
	}
	engine.caughtUp(t, bound)
	if got := engine.frames(); len(got) != 1 || got[0].Kind != audio.KindPCM || !bytes.Equal(got[0].PCM, []byte{1, 0}) {
		t.Fatalf("positive control: the microphone's first frame did not reach the engine alone: %+v", got)
	}
	return x
}

func (x *listening) fault(t *testing.T) {
	t.Helper()
	x.h.frames <- []byte(`{"jsonrpc":"2.0","method":"session.event","params":{"type":"synthesis_start","synthesis_id":"syn-unowned","output_stream":99}}`)
	select {
	case <-x.untrusted:
	case <-time.After(x.bound):
		t.Fatalf("rig: the fault never reached the session's Untrusted within %s", x.bound)
	}
	if !x.h.v.IsOpen() {
		t.Fatal("rig: a host fault is not the engine's word; the session is still open")
	}
}

func (x *listening) heldUntilTheEnd(t *testing.T) {
	t.Helper()
	select {
	case <-x.binding.Released():
		t.Fatal("the endpoints were given back at the fault, before the engine's terminal word")
	default:
	}
	x.h.terminal(t, x.id)
	select {
	case <-x.binding.Released():
	case <-time.After(x.bound):
		t.Fatalf("the engine's terminal word did not give the endpoints back within %s", x.bound)
	}
}

var afterFaultAdmittedFrame = []byte{0x0A, 0x0A}

func TestAMicrophoneFrameWaitingOnTheEnginesWriterAtAHostFaultNeverReachesIt(t *testing.T) {
	const bound = 5 * time.Second

	waitingOnTheWriter := func() bool {
		buf := make([]byte, 1<<20)
		for {
			n := runtime.Stack(buf, true)
			if n < len(buf) {
				buf = buf[:n]
				break
			}
			buf = make([]byte, 2*len(buf))
		}
		for _, g := range strings.Split(string(buf), "\n\n") {
			var frames []string
			for _, line := range strings.Split(g, "\n")[1:] {
				if line == "" || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "created by ") {
					continue
				}
				if i := strings.LastIndex(line, "("); i > 0 {
					line = line[:i]
				}
				frames = append(frames, line)
			}
			for i, f := range frames {
				if f != "github.com/aiii-dot-id/aii-os/internal/pluginhost.(*sessionChannel).WriteInput" || i < 2 || i+1 >= len(frames) {
					continue
				}
				if frames[i-1] != "sync.(*Mutex).Lock" || frames[i+1] != "github.com/aiii-dot-id/aii-os/internal/audio.(*Pump).writeInput" {
					continue
				}
				slow := false
				for _, inner := range frames[:i-1] {
					if !strings.HasPrefix(inner, "sync.") && !strings.HasPrefix(inner, "internal/sync.") && !strings.HasPrefix(inner, "runtime.") {
						slow = false
						break
					}
					if strings.HasSuffix(inner, ".(*Mutex).lockSlow") {
						slow = true
					}
				}
				if slow {
					return true
				}
			}
		}
		return false
	}

	hold := func(t *testing.T, x *listening) <-chan error {
		t.Helper()
		x.engine.hold()
		admitted := make(chan error, 1)
		ch := x.h.v.pair.channel(x.owner, x.h.ctx)
		go func() {
			admitted <- ch.WriteInput(audio.Frame{Kind: audio.KindPCM, Stream: 0x0A, Start: 0, PCM: append([]byte(nil), afterFaultAdmittedFrame...)})
		}()
		select {
		case <-x.engine.entered:
		case <-time.After(bound):
			t.Fatalf("rig: the admitted write never entered the engine's transport within %s", bound)
		}
		close(x.mic.release)
		end := audio.Frame{Kind: audio.KindPCM, Start: 1, PCM: append([]byte(nil), afterFaultMicFrame...)}.End(mono16k)
		auditAudioWait(t, "the microphone's frame is read and on its way to the writer", func() bool { return x.pump.Delivered() >= end })
		auditAudioWait(t, "the pump is blocked on the writer's lock inside WriteInput", waitingOnTheWriter)
		return admitted
	}
	reached := func(x *listening, pcm []byte) int {
		n := 0
		for _, fr := range x.engine.frames() {
			if fr.Kind == audio.KindPCM && bytes.Equal(fr.PCM, pcm) {
				n++
			}
		}
		return n
	}

	t.Run("positive control: with no fault the waiting frame is written", func(t *testing.T) {
		x := openListening(t, "s-writer-healthy", bound)
		admitted := hold(t, x)
		x.engine.letGo()
		select {
		case err := <-admitted:
			if err != nil {
				t.Fatalf("rig: the admitted write: %v", err)
			}
		case <-time.After(bound):
			t.Fatalf("rig: the admitted write did not finish within %s of being let go", bound)
		}
		auditAudioWait(t, "positive control: the waiting frame reaches the engine", func() bool { return reached(x, afterFaultMicFrame) == 1 })
	})

	t.Run("a host fault while it waits", func(t *testing.T) {
		x := openListening(t, "s-writer-fault", bound)
		admitted := hold(t, x)
		x.fault(t)
		select {
		case err := <-admitted:
			t.Fatalf("rig: the admitted write returned (%v) before the transport let it go; the writer was not held across the fault", err)
		default:
		}
		x.engine.letGo()
		select {
		case err := <-admitted:
			if err != nil {
				t.Fatalf("the write admitted before the retirement did not finish: %v", err)
			}
		case <-time.After(bound):
			t.Fatalf("the write admitted before the retirement did not finish within %s of being let go", bound)
		}
		select {
		case <-x.pump.Done():
		case <-time.After(bound):
			t.Fatalf("the session's pump did not end within %s of its writer being let go after the fault", bound)
		}
		x.engine.caughtUp(t, bound)
		if n := reached(x, afterFaultAdmittedFrame); n != 1 {
			t.Fatalf("the write admitted before the retirement reached the engine %d times, want once", n)
		}
		if n := reached(x, afterFaultMicFrame); n != 0 {
			t.Fatalf("A MICROPHONE FRAME WAITING ON THE ENGINE'S WRITER AT A HOST FAULT REACHED THE ENGINE: it was read and queued on the writer's lock while the session lived, the session was faulted (%s), and it was written %d time(s) once the writer was let go",
				x.h.v.FaultReason(), n)
		}
		for _, fr := range x.engine.frames() {
			if fr.Kind == audio.KindEnd {
				t.Fatalf("the microphone's input was ended into the engine after the host's fault, though nothing finished it: %+v", fr)
			}
		}
		if _, inErr, _ := x.pump.Errors(); inErr != nil {
			t.Fatalf("the input pump ended at the fault with a break counted: %v", inErr)
		}
		x.heldUntilTheEnd(t)
	})
}
