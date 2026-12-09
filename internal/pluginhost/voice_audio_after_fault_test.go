package pluginhost

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
)

const afterFaultStream = 5

const afterFaultSentinelStream = 77

type afterFaultSink struct {
	parkSeq  uint32
	entered  chan struct{}
	release  chan struct{}
	recorded chan struct{}
	bound    time.Duration

	mu     sync.Mutex
	frames []audio.Frame
}

func newAfterFaultSink(parkSeq uint32, bound time.Duration) *afterFaultSink {
	return &afterFaultSink{parkSeq: parkSeq, entered: make(chan struct{}), release: make(chan struct{}), recorded: make(chan struct{}), bound: bound}
}

func (s *afterFaultSink) Format() audio.Format { return mono16k }
func (s *afterFaultSink) Write(_ context.Context, fr audio.Frame) error {
	held := fr.Kind == audio.KindPCM && s.parkSeq != 0 && fr.Seq == s.parkSeq
	if held {
		close(s.entered)
		select {
		case <-s.release:
		case <-time.After(s.bound):
			return errors.New("the test never let the held write go")
		}
	}
	s.mu.Lock()
	s.frames = append(s.frames, fr)
	s.mu.Unlock()
	if held {
		close(s.recorded)
	}
	return nil
}
func (*afterFaultSink) Close() error { return nil }

func (s *afterFaultSink) count(seq uint32) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, fr := range s.frames {
		if fr.Kind == audio.KindPCM && fr.Stream == afterFaultStream && fr.Seq == seq {
			n++
		}
	}
	return n
}

type afterFault struct {
	h         *auditAudioHarness
	id        string
	sink      *afterFaultSink
	pump      *audio.Pump
	binding   *audio.Binding
	owner     *audioTaker
	untrusted <-chan struct{}
	bound     time.Duration
}

func openAfterFault(t *testing.T, id string, sink *afterFaultSink, bound time.Duration) *afterFault {
	t.Helper()
	h := auditNewAudioHarness(t)
	p := h.open(t, id, sink)
	b, _ := h.v.Audio()
	h.v.mu.Lock()
	owner := h.v.owner
	h.v.mu.Unlock()
	if b == nil || owner == nil {
		t.Fatalf("rig: the admitted session holds a binding (%v) and a claim on the pair (%v)", b != nil, owner != nil)
	}
	x := &afterFault{h: h, id: id, sink: sink, pump: p, binding: b, owner: owner, untrusted: h.v.Untrusted(), bound: bound}
	h.name(id, afterFaultStream)
	return x
}

func (x *afterFault) send(t *testing.T, seq uint32) {
	t.Helper()
	x.write(t, seq, afterFaultStream)
}

func (x *afterFault) write(t *testing.T, seq, stream uint32) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- x.h.frame(seq, stream) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("rig: frame %d on stream %d: %v", seq, stream, err)
		}
	case <-time.After(x.bound):
		t.Fatalf("rig: frame %d on stream %d was not read within %s", seq, stream, x.bound)
	}
}

func (x *afterFault) reached(t *testing.T, seq uint32) {
	t.Helper()
	auditAudioWait(t, "positive control: a frame sent before the fault reaches the sink", func() bool { return x.sink.count(seq) == 1 })
}

func (x *afterFault) fault(t *testing.T) {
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
	select {
	case <-x.binding.Released():
		t.Fatal("rig: a host fault gave the endpoints back before the engine's word")
	default:
	}
}

func (x *afterFault) routed(t *testing.T, sentinelSeq uint32) {
	t.Helper()
	x.write(t, sentinelSeq, afterFaultSentinelStream)
}

func (x *afterFault) settled(t *testing.T, seq uint32) {
	t.Helper()
	auditAudioWait(t, "the session's frame sent after the fault is delivered, or its pump has ended", func() bool {
		if x.sink.count(seq) != 0 {
			return true
		}
		select {
		case <-x.pump.Done():
			return true
		default:
			return false
		}
	})
}

func (x *afterFault) heldUntilTheEnd(t *testing.T) {
	t.Helper()
	select {
	case <-x.binding.Released():
		t.Fatal("the endpoints were given back before the engine's terminal word")
	default:
	}
	if !x.h.v.IsOpen() {
		t.Fatal("the session closed before the engine's terminal word")
	}
	x.h.terminal(t, x.id)
	select {
	case <-x.binding.Released():
	case <-time.After(x.bound):
		t.Fatalf("the engine's terminal word did not give the endpoints back within %s", x.bound)
	}
}

func TestASoundFrameSentAfterAHostFaultNeverReachesTheSessionsSink(t *testing.T) {

	const bound = 5 * time.Second
	x := openAfterFault(t, "s-fault", newAfterFaultSink(0, bound), bound)
	x.send(t, 1)
	x.reached(t, 1)
	x.fault(t)
	x.send(t, 2)
	x.routed(t, 900)
	x.settled(t, 2)
	if n := x.sink.count(2); n != 0 {
		t.Fatalf("A SOUND FRAME OF A SESSION THE HOST FAULTED REACHED ITS SINK: frame 2 on stream %d, sent after the fault (%s), was written %d time(s) — on a page this is sound from a session it was told is closed",
			afterFaultStream, x.h.v.FaultReason(), n)
	}
	x.heldUntilTheEnd(t)
}

func TestAWriteUnderWayAtAHostFaultEndsAndNothingAfterItIsWritten(t *testing.T) {
	const bound = 5 * time.Second
	sink := newAfterFaultSink(2, bound)
	x := openAfterFault(t, "s-under-way", sink, bound)
	t.Cleanup(func() {
		select {
		case <-sink.release:
		default:
			close(sink.release)
		}
	})
	x.send(t, 1)
	x.reached(t, 1)
	x.send(t, 2)
	select {
	case <-sink.entered:
	case <-time.After(bound):
		t.Fatalf("rig: frame 2's write never began within %s", bound)
	}
	x.fault(t)
	x.send(t, 3)
	x.routed(t, 901)
	close(sink.release)
	select {
	case <-sink.recorded:
	case <-time.After(bound):
		t.Fatalf("rig: the write under way at the fault was not recorded within %s of being let go", bound)
	}
	x.settled(t, 3)
	if n := sink.count(2); n != 1 {
		t.Fatalf("rig: the write under way at the fault was recorded %d times, want once", n)
	}
	if n := sink.count(3); n != 0 {
		t.Fatalf("A SOUND FRAME OF A SESSION THE HOST FAULTED REACHED ITS SINK BEHIND A WRITE UNDER WAY: frame 3 on stream %d, routed after the fault (%s) while frame 2 was being written, was written %d time(s) after that write ended",
			afterFaultStream, x.h.v.FaultReason(), n)
	}
	x.heldUntilTheEnd(t)
}
