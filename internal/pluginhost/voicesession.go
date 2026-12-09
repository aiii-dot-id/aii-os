package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/supervisor"
)

type Snapshot struct {
	SessionID     string `json:"session_id"`
	StateSequence int64  `json:"state_sequence"`
	Lifecycle     string `json:"lifecycle"`
	Input         struct {
		State              string `json:"state"`
		AdmittedEndSample  int64  `json:"admitted_end_sample"`
		ProcessedEndSample int64  `json:"processed_end_sample"`
	} `json:"input"`
	Recognition struct {
		State               string `json:"state"`
		UtteranceOpen       bool   `json:"utterance_open"`
		FinalizationPending bool   `json:"finalization_pending"`
	} `json:"recognition"`
	Synthesis struct {
		SynthesisID string `json:"synthesis_id"`
		State       string `json:"state"`
	} `json:"synthesis"`
	Playback struct {
		SynthesisID   string `json:"synthesis_id"`
		State         string `json:"state"`
		QueuedSamples int64  `json:"queued_samples"`
	} `json:"playback"`

	InputCompletion *InputCompletion `json:"input_completion"`

	Attributions []json.RawMessage `json:"attributions,omitempty"`
}

type InputCompletion struct {
	StreamID           string `json:"stream_id"`
	EndSample          int64  `json:"end_sample"`
	ProcessedEndSample int64  `json:"processed_end_sample"`
	Sequence           int64  `json:"sequence"`

	Reason string `json:"reason,omitempty"`

	hasEnd bool
}

func (c *InputCompletion) UnmarshalJSON(b []byte) error {
	type plain InputCompletion
	var aux struct {
		plain
		EndSample *int64 `json:"end_sample"`
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*c = InputCompletion(aux.plain)
	if aux.EndSample != nil {
		c.EndSample, c.hasEnd = *aux.EndSample, true
	}
	return nil
}

type Event struct {
	Type      string
	SessionID string
	Sequence  int64
	Raw       json.RawMessage
}

func terminal(typ, synthesisID string) bool {
	switch typ {
	case EventSessionEnd, EventFailure:
		return true
	case EventCancellation:
		return synthesisID == ""
	}
	return false
}

var inputEventTypes = map[string]bool{EventTranscriptPartial: true, EventTranscriptFinal: true, EventSpeakerObservation: true, EventInputFinished: true}

var telemetryTypes = map[string]bool{EventVADProbability: true, EventTranscriptPartial: true}

var ErrSessionDead = errors.New("voicesession: the transport has ended; this session is dead — rebind for a new one")

var ErrStaleReply = errors.New("voicesession: the reply belongs to an earlier session instance and was discarded")

func IsAdmissionUnknown(err error) bool { return errors.Is(err, supervisor.ErrAdmissionUnknown) }

func IsSessionRefused(err error) bool {
	var refused *supervisor.SessionRefusedError
	return errors.As(err, &refused)
}

const (
	observerBuffer  = 1024
	telemetryBuffer = 64
)

const SessionInterfaceID = "speech.session"

const SessionLaneFamily = "voice_interface"

func servesSessionLane(m *packagefmt.Manifest) bool { return m.PluginFamily == SessionLaneFamily }

type VoiceSession struct {
	c      *supervisor.SessionClient
	exited <-chan struct{}

	controlBound time.Duration

	mu         sync.Mutex
	inst       uint64
	sessionID  string
	openResult json.RawMessage
	engineIn   audio.Format
	engineOut  audio.Format
	admission  string
	finishedIn bool

	finishCutoff  int64
	finishStream  string
	inputFinished bool

	streams    map[uint32]string
	reported   map[uint32]int64
	reportMu   sync.Mutex
	inputEnd   int64
	closing    bool
	closed     bool
	closeWhy   string
	failed     bool
	failReason string
	untrusted  bool
	untrustWhy string

	untrustKind HostFaultKind

	check       bool
	checkEvents chan Event

	lastSnapshot Snapshot
	lastSeq      int64
	gaps         uint64
	foreign      uint64
	malformed    uint64

	terminalCh chan struct{}

	inputClosedCh chan struct{}
	inputReason   string
	completion    *InputCompletion

	reconciled                           chan [][]byte
	wireCompletion, reconciledCompletion bool
	terminated                           bool
	faultCh                              chan struct{}
	outcome                              *InstanceOutcome
	faulted                              bool
	endedCh                              chan struct{}
	endOnce                              sync.Once

	observer   chan Event
	telemetry  chan Event
	telDropped atomic.Uint64

	pair        *audioPair
	binding     *audio.Binding
	pump        *audio.Pump
	pumpCancel  context.CancelFunc
	owner       *audioTaker
	audioCtx    context.Context
	audioCancel context.CancelFunc

	inputStreams uint32
	inStream     uint32

	streamTold  string
	foreignTold uint64
}

func NewVoiceSession(c *supervisor.SessionClient) *VoiceSession {
	v := &VoiceSession{c: c, finishCutoff: -1, streams: map[uint32]string{}, reported: map[uint32]int64{},
		terminalCh: make(chan struct{}), inputClosedCh: make(chan struct{}),
		faultCh: make(chan struct{}), endedCh: make(chan struct{}),
		observer: make(chan Event, observerBuffer), telemetry: make(chan Event, telemetryBuffer),
		reconciled: make(chan [][]byte, 4)}
	go v.consume()
	return v
}

func (v *VoiceSession) ControlBound() time.Duration {
	return orDefault(v.controlBound, DefaultSessionControlBound)
}

func (v *VoiceSession) markTerminalLocked() {
	if !v.terminated {
		v.terminated = true
		v.releaseAudioLocked()
		close(v.terminalCh)
	}
}

func (v *VoiceSession) releaseAudioLocked() {
	v.stopAudioLocked()
	if v.binding != nil {
		v.binding.Release()
	}
}

func (v *VoiceSession) stopAudioLocked() {
	if v.pumpCancel != nil {
		v.pumpCancel()
		v.pumpCancel = nil
	}
	if v.audioCancel != nil {
		v.audioCancel()
		v.audioCancel = nil
	}
}

func (v *VoiceSession) markFaultLocked(kind HostFaultKind, why string) {
	if !v.untrusted {
		v.untrusted, v.untrustWhy, v.untrustKind = true, why, kind
		v.outcome.setHostFault(kind, why)
	}
	v.stopAudioLocked()
	if !v.faulted {
		v.faulted = true
		close(v.faultCh)
	}
}

func (v *VoiceSession) terminal() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.terminalCh
}

type HostFaultKind string

const (
	FaultUnattributable HostFaultKind = "unattributable"

	FaultInconsistent HostFaultKind = "inconsistent"

	FaultRecord HostFaultKind = "record"

	FaultFormat HostFaultKind = "format"

	FaultAudio HostFaultKind = "audio"

	FaultTransport HostFaultKind = "transport"
)

type InstanceOutcome struct {
	mu                   sync.Mutex
	failReason, faultWhy string
	failed, faulted      bool
	faultKind            HostFaultKind
}

func (o *InstanceOutcome) Failure() (string, bool) {
	if o == nil {
		return "", false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.failReason, o.failed
}

func (o *InstanceOutcome) HostFault() (string, bool) {
	if o == nil {
		return "", false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.faultWhy, o.faulted
}

func (o *InstanceOutcome) HostFaultKind() (HostFaultKind, bool) {
	if o == nil {
		return "", false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.faultKind, o.faulted
}

func (o *InstanceOutcome) setFailure(why string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.failed, o.failReason = true, why
}

func (o *InstanceOutcome) setHostFault(kind HostFaultKind, why string) {
	if o == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.faulted {
		o.faulted, o.faultWhy, o.faultKind = true, why, kind
	}
}

func (v *VoiceSession) OutcomeFor(sessionID string) *InstanceOutcome {
	v.mu.Lock()
	defer v.mu.Unlock()
	if sessionID == "" || v.sessionID != sessionID {
		return nil
	}
	return v.outcome
}

func (v *VoiceSession) Untrusted() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.faultCh
}

func (v *VoiceSession) consume() {
	wire := v.c.Events()
	var pending [][]byte
	for {

		var raw []byte
		var ok, reconciled bool
		select {
		case raw, ok = <-wire:
		default:
			if len(pending) == 0 {
				select {
				case raw, ok = <-wire:
				case pending = <-v.reconciled:
				}
			}
			if len(pending) != 0 && raw == nil {
				raw, pending = pending[0], pending[1:]
				ok, reconciled = true, true
			}
		}
		if !ok {
			break
		}

		ev, err := DecodeVoiceFrame(raw)
		if err != nil {
			v.withhold(err)
			continue
		}
		if len(ev.Unread) != 0 {
			v.noteUnread(ev)
		}
		isTerminal := terminal(ev.Type, ev.SynthesisID)

		named, namedSynthesis, names := uint32(0), "", false
		if ev.Type == EventSynthesisStart && ev.SynthesisID != "" && ev.OutputStream != nil && *ev.OutputStream >= 0 && *ev.OutputStream <= math.MaxUint32 {
			named, namedSynthesis, names = uint32(*ev.OutputStream), ev.SynthesisID, true
		}
		v.mu.Lock()
		if ev.SessionID != "" && v.sessionID != "" && ev.SessionID != v.sessionID {
			v.foreign++
			if names && v.pair != nil {

				if err := v.pair.disown(named); err != nil {
					v.markFaultLocked(FaultUnattributable, err.Error())
				}
			}
			v.mu.Unlock()
			continue
		}

		if !reconciled && ev.Sequence != 0 {
			if ev.Sequence <= v.lastSeq {
				v.mu.Unlock()
				continue
			}
			if v.lastSeq != 0 && ev.Sequence != v.lastSeq+1 {
				v.gaps++
			}
			v.lastSeq = ev.Sequence
		}
		if inputEventTypes[ev.Type] && v.binding != nil && !v.binding.HasInput() {

			v.markFaultLocked(FaultUnattributable, fmt.Sprintf("the engine reported %s on a session that was opened output-only — there is no input to hear or finish", ev.Type))
			v.mu.Unlock()
			continue
		}
		if ev.Type == EventInputFinished {
			v.applyInputFinishedLocked(ev)
		}
		if names && ev.SessionID == "" {

			v.markFaultLocked(FaultUnattributable, fmt.Sprintf("the engine named output stream %d without a session_id — the host will not guess whose audio it is", named))
			names = false
		}
		if names {

			var refused error
			if v.pair != nil {
				refused = v.pair.bind(named, v.owner, namedSynthesis)
			}
			if refused != nil {
				v.markFaultLocked(FaultUnattributable, refused.Error())
			} else {
				v.streams[named] = namedSynthesis
			}
		}
		if isTerminal {
			if ev.Type == EventFailure {
				v.failed, v.failReason = true, "engine reported failure"

				if ev.Reason != "" {
					v.failReason = ev.Reason
				}
				v.outcome.setFailure(v.failReason)
			} else {
				v.closed, v.closeWhy = true, "engine reported "+ev.Type
			}
			v.markTerminalLocked()
		}
		if ev.Type == EventInputFinished {

			if (reconciled && v.wireCompletion) || (!reconciled && v.reconciledCompletion) {
				v.mu.Unlock()
				continue
			}
			if reconciled {
				v.reconciledCompletion = true
			} else {
				v.wireCompletion = true
			}
		}
		e := Event{Type: ev.Type, SessionID: ev.SessionID, Sequence: ev.Sequence, Raw: raw}
		if isTerminal && ev.Type == EventFailure && e.SessionID == "" {

			e.SessionID = v.sessionID
		}
		if v.check {

			if !telemetryTypes[ev.Type] {
				v.deliverCheckLocked(e)
			}
			v.mu.Unlock()
			continue
		}
		if telemetryTypes[ev.Type] {
			v.mu.Unlock()
			select {
			case v.telemetry <- e:
			default:
				v.telDropped.Add(1)
			}
			continue
		}
		select {
		case v.observer <- e:
		default:

			v.markFaultLocked(FaultRecord, "observer overflow: the application did not consume critical events")
		}
		v.mu.Unlock()
	}
	v.transportEnded()

	close(v.telemetry)
	close(v.observer)
	v.mu.Lock()
	v.endCheckLocked()
	v.mu.Unlock()
}

func (v *VoiceSession) deliverCheckLocked(e Event) {
	select {
	case v.checkEvents <- e:
	default:
		v.markFaultLocked(FaultRecord, "check overflow: the check did not consume its session's critical events")
	}
}

func (v *VoiceSession) endCheckLocked() {
	if v.checkEvents != nil {
		close(v.checkEvents)
		v.checkEvents = nil
	}
}

func (v *VoiceSession) withhold(err error) {
	var m *MalformedFrame
	if !errors.As(err, &m) {
		m = &MalformedFrame{Reason: err.Error()}
	}
	v.mu.Lock()
	session := m.SessionID
	if session == "" {
		session = v.sessionID
	}
	reconcile, inst := false, v.inst
	if m.SessionID != "" && v.sessionID != "" && m.SessionID != v.sessionID {
		v.foreign++
	} else {
		v.malformed++

		reconcile = m.Type == EventInputFinished
		if m.Type == EventTranscriptFinal && (v.binding == nil || v.binding.HasInput()) {
			notice := Event{Type: m.Type, SessionID: session}
			if m.Sequenced {
				notice.Sequence = m.Sequence
			}
			if v.check {
				v.deliverCheckLocked(notice)
			} else {
				select {
				case v.observer <- notice:
				default:
					v.markFaultLocked(FaultRecord, "observer overflow: the application did not consume critical events")
				}
			}
		}
	}
	v.mu.Unlock()
	var named []string
	if m.Type != "" {
		named = append(named, fmt.Sprintf("type %q", m.Type))
	}
	if m.Sequenced {
		named = append(named, fmt.Sprintf("sequence %d", m.Sequence))
	}
	what := ""
	if len(named) != 0 {
		what = " (" + strings.Join(named, ", ") + ")"
	}
	logsink.Warn("voice.refusal", "session %s: an engine frame%s does not decode and is withheld (%s): no words and no speaker reach the observer, the page, a record or a turn; the session stays trusted", session, what, m.Reason)
	if reconcile {
		go v.reconcileWithheldCompletion(inst)
	}
}

func (v *VoiceSession) reconcileWithheldCompletion(inst uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), statusReconcileBound)
	defer cancel()
	_, _ = v.Status(ctx)
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inst != inst || v.inputFinished || v.closed || v.failed {
		return
	}
	v.markFaultLocked(FaultInconsistent, "input_finished without an exact cutoff")
}

func (v *VoiceSession) noteUnread(ev VoiceFrame) {
	session := ev.SessionID
	if session == "" {
		v.mu.Lock()
		session = v.sessionID
		v.mu.Unlock()
	}
	logsink.Warn("voice.refusal", "session %s: the engine's %s (sequence %d) applies with fields that do not decode read as empty (%s): it carries no words and no speaker evidence", session, ev.Type, ev.Sequence, strings.Join(ev.Unread, "; "))
}

func (v *VoiceSession) MalformedFor(sessionID string) uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	if sessionID == "" || sessionID != v.sessionID {
		return 0
	}
	return v.malformed
}

func (v *VoiceSession) transportEnded() {
	v.mu.Lock()
	if !v.closed && !v.failed {
		why := "transport ended before the engine reported closure"
		if r := v.c.FaultReason(); r != "" {
			why = r
		}
		v.markFaultLocked(FaultTransport, why)
	}
	v.mu.Unlock()
	v.endOnce.Do(func() { close(v.endedCh) })
}

func (v *VoiceSession) Observe() <-chan Event { return v.observer }

func (v *VoiceSession) Telemetry() <-chan Event { return v.telemetry }

func (v *VoiceSession) TelemetryDropped() uint64 { return v.telDropped.Load() }

func (v *VoiceSession) control(ctx context.Context, op string, args map[string]any) (json.RawMessage, error) {
	return v.c.Control(ctx, op, args)
}

func (v *VoiceSession) instance() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.inst
}

func (v *VoiceSession) apply(inst uint64, fn func()) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inst != inst {
		return false
	}
	fn()
	return true
}

func (v *VoiceSession) Open(ctx context.Context, sessionID string, args map[string]any) error {
	return v.open(ctx, sessionID, args, nil, 0, false)
}

func (v *VoiceSession) open(ctx context.Context, sessionID string, args map[string]any, b *audio.Binding, stream uint32, check bool) error {
	if !v.Alive() {
		if b != nil {
			b.Release()
		}
		return ErrSessionDead
	}
	v.mu.Lock()
	if v.sessionID != "" && !v.closed && !v.failed {
		prev := v.sessionID
		v.mu.Unlock()
		if b != nil {
			b.Release()
		}
		return fmt.Errorf("voicesession: session %s is still open — close it before opening %s", prev, sessionID)
	}
	v.releaseAudioLocked()
	v.endCheckLocked()
	v.check = check
	if check {
		v.checkEvents = make(chan Event, observerBuffer)
	}
	v.inst++
	inst := v.inst
	v.binding, v.pump, v.inStream = b, nil, stream

	v.owner, v.audioCtx = nil, nil
	if v.pair != nil && b != nil {
		actx, acancel := context.WithCancel(context.Background())
		v.audioCtx, v.audioCancel = actx, acancel
		v.owner = v.pair.attach(actx)
	}
	v.sessionID, v.admission = sessionID, "pending"
	v.lastSeq, v.gaps, v.foreign, v.malformed = 0, 0, 0, 0
	v.streamTold, v.foreignTold = "", 0
	v.finishedIn, v.closing, v.closed, v.closeWhy = false, false, false, ""
	v.finishCutoff, v.finishStream, v.inputFinished, v.inputEnd = -1, "", false, 0
	v.streams, v.reported = map[uint32]string{}, map[uint32]int64{}
	v.failed, v.failReason, v.untrusted, v.untrustWhy = false, "", false, ""
	v.untrustKind = ""
	v.lastSnapshot = Snapshot{}
	v.terminalCh, v.terminated = make(chan struct{}), false
	v.inputClosedCh, v.inputReason, v.completion = make(chan struct{}), "", nil
	v.wireCompletion, v.reconciledCompletion = false, false
	v.faultCh, v.faulted = make(chan struct{}), false
	v.outcome = &InstanceOutcome{}
	v.mu.Unlock()

	if args == nil {
		args = map[string]any{}
	}
	args["session_id"] = sessionID
	result, err := v.control(ctx, "speech.session.open", args)

	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inst != inst {
		return fmt.Errorf("voicesession: the open of %s was superseded", sessionID)
	}
	v.openResult = result
	switch {
	case err == nil:
		v.admission = "admitted"
	case IsAdmissionUnknown(err):
		v.admission = "unknown"
	case IsSessionRefused(err):
		v.admission = "refused"
		v.closed, v.closeWhy = true, "the engine refused the open"
		v.markTerminalLocked()
	default:
		v.admission = "not_admitted"
		v.closed, v.closeWhy = true, "the open never reached the engine"
		v.markTerminalLocked()
	}
	return err
}

var ErrStaleSession = errors.New("voicesession: the session this handle names is not the driver's current session")

func (v *VoiceSession) sessionFor(sessionID string) (uint64, error) {
	inst, _, _, err := v.sessionResources(sessionID)
	return inst, err
}

func (v *VoiceSession) sessionResources(sessionID string) (inst uint64, p *audio.Pump, finished bool, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if sessionID == "" || v.sessionID != sessionID {
		return 0, nil, false, fmt.Errorf("%w: %q, the driver holds %q", ErrStaleSession, sessionID, v.sessionID)
	}
	return v.inst, v.pump, v.finishedIn || v.inputFinished, nil
}

func (v *VoiceSession) applyInputFinishedLocked(f VoiceFrame) {
	c := InputCompletion{StreamID: f.StreamID, ProcessedEndSample: f.ProcessedEndSample, Sequence: f.Sequence, Reason: f.Reason}
	if f.EndSample != nil {
		c.EndSample, c.hasEnd = *f.EndSample, true
	}
	v.admitInputCompletionLocked(c, EventInputFinished)
}

func (v *VoiceSession) admitInputCompletionLocked(c InputCompletion, source string) bool {
	if !c.hasEnd {
		v.markFaultLocked(FaultInconsistent, source+" without an exact cutoff")
		return false
	}
	if v.finishCutoff >= 0 && v.finishStream != "" && c.StreamID != v.finishStream {
		v.markFaultLocked(FaultInconsistent, fmt.Sprintf("%s names input handle %q; the registered Finish named %q", source, c.StreamID, v.finishStream))
		return false
	}
	if v.inputFinished {
		if c.EndSample != v.inputEnd {
			v.markFaultLocked(FaultInconsistent, fmt.Sprintf("a second %s names cutoff %d; the first completion named %d", source, c.EndSample, v.inputEnd))
		}
		return false
	}

	if v.finishCutoff >= 0 && c.EndSample != v.finishCutoff {
		if c.EndSample > v.finishCutoff || v.finishedIn {
			v.markFaultLocked(FaultInconsistent, fmt.Sprintf("%s names cutoff %d; the host registered %d", source, c.EndSample, v.finishCutoff))
			return false
		}
	}
	v.noteInputCompletionLocked(c)
	return true
}

func (v *VoiceSession) queueReconciledCompletionLocked(c InputCompletion) {
	raw, err := json.Marshal(struct {
		Type      string `json:"type"`
		SessionID string `json:"session_id"`
		InputCompletion
	}{EventInputFinished, v.sessionID, c})
	if err != nil {
		v.markFaultLocked(FaultRecord, "the reconciled input completion could not be encoded: "+err.Error())
		return
	}
	select {
	case v.reconciled <- [][]byte{raw}:
	default:
		v.markFaultLocked(FaultRecord, "the reconciled input completion could not be queued for the observer")
	}
}

func (v *VoiceSession) noteInputCompletionLocked(c InputCompletion) {

	engineEnded := v.finishCutoff < 0 || c.EndSample != v.finishCutoff
	v.inputFinished, v.inputEnd = true, c.EndSample
	done := c
	v.completion = &done
	if !engineEnded {
		return
	}
	v.finishCutoff, v.inputReason = c.EndSample, c.Reason
	select {
	case <-v.inputClosedCh:
	default:
		close(v.inputClosedCh)
	}
}

func (v *VoiceSession) InputCompletionInfo() *InputCompletion {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.completion == nil {
		return nil
	}
	out := *v.completion
	return &out
}

func (v *VoiceSession) InputClosed() <-chan struct{} {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.inputClosedCh
}

func (v *VoiceSession) InputCompletionReason() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.inputReason
}

func (v *VoiceSession) InputFinished() (bool, int64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.inputFinished, v.inputEnd
}

const statusReconcileBound = 2 * time.Second

func (v *VoiceSession) reconcileFinish(inst uint64, engineEnd int64) bool {
	ctx, cancel := context.WithTimeout(context.Background(), statusReconcileBound)
	defer cancel()
	snap, err := v.Status(ctx)
	if err != nil || v.instance() != inst {
		return false
	}
	if snap.InputCompletion != nil {
		return snap.InputCompletion.EndSample == engineEnd
	}
	return snap.Input.State != "accepting" && snap.Input.AdmittedEndSample == engineEnd
}

func (v *VoiceSession) Synthesize(ctx context.Context, synthesisID, text string) error {
	return v.SynthesizeFor(ctx, v.id(), synthesisID, text)
}

func (v *VoiceSession) SynthesizeFor(ctx context.Context, sessionID, synthesisID, text string) error {
	await, err := v.SynthesizeForEnqueue(ctx, sessionID, synthesisID, text)
	if err != nil {
		return err
	}
	return await(ctx)
}

func (v *VoiceSession) SynthesizeForEnqueue(ctx context.Context, sessionID, synthesisID, text string) (func(context.Context) error, error) {
	if _, err := v.sessionFor(sessionID); err != nil {
		return nil, err
	}
	await, err := v.c.ControlEnqueue(ctx, "speech.session.synthesize", map[string]any{
		"session_id": sessionID, "synthesis_id": synthesisID, "text": text})
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) error {
		_, err := await(ctx)
		return err
	}, nil
}

func (v *VoiceSession) Interrupt(ctx context.Context, synthesisID, cause string) error {
	return v.InterruptFor(ctx, v.id(), synthesisID, cause)
}

func (v *VoiceSession) InterruptFor(ctx context.Context, sessionID, synthesisID, cause string) error {
	if _, err := v.sessionFor(sessionID); err != nil {
		return err
	}
	var wg sync.WaitGroup
	var stopErr, cancelErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, stopErr = v.control(ctx, "speech.session.stop_playback", map[string]any{
			"session_id": sessionID, "synthesis_id": synthesisID, "reason": cause})
	}()
	go func() {
		defer wg.Done()
		_, cancelErr = v.control(ctx, "speech.session.cancel_synthesis", map[string]any{
			"session_id": sessionID, "synthesis_id": synthesisID, "reason": cause})
	}()
	wg.Wait()
	if stopErr != nil {
		return fmt.Errorf("stop_playback: %w", stopErr)
	}
	if cancelErr != nil {
		return fmt.Errorf("cancel_synthesis: %w", cancelErr)
	}
	return nil
}

func (v *VoiceSession) SynthesisFor(stream uint32) string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.streams[stream]
}

type PlaybackReport struct {
	Stream   uint32
	Rendered int64
	Rate     int
	Channels int
	Terminal bool
	Outcome  string
}

func (v *VoiceSession) PlaybackReportFor(ctx context.Context, sessionID string, r PlaybackReport) error {
	inst, p, _, err := v.sessionResources(sessionID)
	if err != nil {
		return err
	}
	if p == nil {
		return errors.New("voicesession: no audio pump: a playback report needs a session opened with audio")
	}
	v.reportMu.Lock()
	defer v.reportMu.Unlock()
	v.mu.Lock()
	b, synthID, last, cur := v.binding, v.streams[r.Stream], v.reported[r.Stream], v.inst
	v.mu.Unlock()
	if b == nil || cur != inst {
		return ErrStaleSession
	}
	if r.Rate != b.OutFormat.Rate || r.Channels != b.OutFormat.Channels {
		return fmt.Errorf("voicesession: the report renders %d Hz/%d ch; the session's speaker is %s", r.Rate, r.Channels, b.OutFormat)
	}
	st, ok := p.OutputStream(r.Stream)
	if !ok {

		return fmt.Errorf("voicesession: output stream %d is not open on session %s: it was never delivered, or its playback was already reported terminal", r.Stream, sessionID)
	}
	if synthID == "" {
		return fmt.Errorf("voicesession: no synthesis owns output stream %d on session %s", r.Stream, sessionID)
	}
	if r.Rendered < last {
		return fmt.Errorf("voicesession: rendered %d on stream %d moves backward from %d", r.Rendered, r.Stream, last)
	}
	if r.Rendered > st.Written {
		return fmt.Errorf("voicesession: rendered %d on stream %d exceeds the %d written to the speaker", r.Rendered, r.Stream, st.Written)
	}
	switch r.Outcome {
	case "drained":
		if !r.Terminal || !st.Ended || r.Rendered != st.Written {
			return fmt.Errorf("voicesession: a drained report needs the stream's END written and every sample rendered (stream %d: %d of %d rendered, ended=%v)", r.Stream, r.Rendered, st.Written, st.Ended)
		}

		if st.Refused > 0 {
			return fmt.Errorf("voicesession: the speaker refused %d frame(s) of stream %d: the reply was never delivered whole, so no report can drain it", st.Refused, r.Stream)
		}
	case "stopped":
		if !r.Terminal {
			return errors.New("voicesession: a stopped report is terminal")
		}
	case "progress", "":
		if r.Terminal {
			return errors.New("voicesession: a terminal report names its outcome, drained or stopped")
		}
	default:
		return fmt.Errorf("voicesession: playback outcome %q is not drained, stopped or progress", r.Outcome)
	}
	engineRendered, err := p.EngineRendered(r.Stream, r.Rendered)
	if err != nil {
		return err
	}
	if _, err := v.control(ctx, "speech.session.playback_report", map[string]any{
		"session_id": sessionID, "synthesis_id": synthID, "output_stream": r.Stream,
		"rendered_samples": engineRendered, "terminal": r.Terminal}); err != nil {
		return err
	}
	if r.Terminal {

		p.RetireOutputStream(r.Stream)
		if v.pair != nil {

			v.pair.retire(r.Stream)
		}
		v.apply(inst, func() {
			delete(v.streams, r.Stream)
			delete(v.reported, r.Stream)
		})
		return nil
	}
	v.apply(inst, func() { v.reported[r.Stream] = r.Rendered })
	return nil
}

func (v *VoiceSession) FinishInput(ctx context.Context, streamID string, endSample int64) error {
	return v.FinishInputFor(ctx, v.id(), streamID, endSample)
}

func (v *VoiceSession) FinishInputFor(ctx context.Context, sessionID, streamID string, endSample int64) error {

	inst, p, _, err := v.sessionResources(sessionID)
	if err != nil {
		return err
	}

	v.mu.Lock()
	absent := v.inst == inst && v.binding != nil && !v.binding.HasInput()
	v.mu.Unlock()
	if absent {
		return ErrNoInput
	}
	engineEnd := endSample
	if p != nil {

		endSample = p.Cutoff(endSample)
		engineEnd = p.EngineCutoff(endSample)
	}

	v.mu.Lock()
	if v.inst != inst {
		v.mu.Unlock()
		return ErrStaleSession
	}
	if v.inputFinished && v.inputEnd == engineEnd {
		v.mu.Unlock()
		return nil
	}
	if v.finishCutoff < 0 {
		v.finishCutoff, v.finishStream = engineEnd, streamID
	}
	registered := v.finishCutoff
	v.mu.Unlock()
	_, err = v.control(ctx, "speech.session.finish_input", map[string]any{
		"session_id": sessionID, "stream_id": streamID, "end_sample": engineEnd})
	switch {
	case err == nil:
	case IsAdmissionUnknown(err):

		if !v.reconcileFinish(inst, engineEnd) {
			return err
		}
	default:

		v.apply(inst, func() {
			if v.finishCutoff == registered && registered == engineEnd && !v.finishedIn && !v.inputFinished {
				v.finishCutoff, v.finishStream = -1, ""
			}
		})
		return err
	}
	if !v.apply(inst, func() { v.finishedIn = true }) {
		return ErrStaleReply
	}
	return nil
}

func (v *VoiceSession) Close(ctx context.Context, mode, reason string) error {
	return v.CloseFor(ctx, v.id(), mode, reason)
}

func (v *VoiceSession) CloseFor(ctx context.Context, sessionID, mode, reason string) error {

	inst, _, ok, err := v.sessionResources(sessionID)
	if err != nil {
		return err
	}
	if mode == "drain" && !ok {

		v.mu.Lock()
		absent := v.inst == inst && v.binding != nil && !v.binding.HasInput()
		v.mu.Unlock()
		if !absent {
			return fmt.Errorf("voicesession: a drain close needs a prior finish_input cutoff — refusing to invent one")
		}
	}
	if _, err := v.control(ctx, "speech.session.close", map[string]any{
		"session_id": sessionID, "mode": mode, "reason": reason}); err != nil {
		return err
	}
	if !v.apply(inst, func() { v.closing = true }) {
		return ErrStaleReply
	}
	return nil
}

func (v *VoiceSession) Status(ctx context.Context) (Snapshot, error) {
	inst := v.instance()
	raw, err := v.control(ctx, "speech.session.status", map[string]any{"session_id": v.id()})
	if err != nil {
		if IsSessionRefused(err) {

			v.apply(inst, func() {
				if v.admission == "unknown" && !v.closed && !v.failed {
					v.closed, v.closeWhy = true, "the engine does not know the session (status refused)"
					v.markTerminalLocked()
				}
			})
		}
		return Snapshot{}, err
	}
	var snap Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return Snapshot{}, fmt.Errorf("voicesession: status snapshot malformed: %w", err)
	}

	var echo struct {
		Input struct {
			Stream        json.RawMessage `json:"stream"`
			ForeignFrames json.RawMessage `json:"foreign_frames"`
		} `json:"input"`
	}
	_ = json.Unmarshal(raw, &echo)
	var notes []func()
	defer func() {
		for _, note := range notes {
			note()
		}
	}()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.inst != inst {
		return Snapshot{}, ErrStaleReply
	}
	if snap.SessionID != v.sessionID {
		return Snapshot{}, fmt.Errorf("voicesession: status names a different session")
	}
	if snap.StateSequence >= v.lastSnapshot.StateSequence {
		if err := v.queueReconciledAttributionsLocked(snap); err != nil {
			return Snapshot{}, err
		}
		v.lastSnapshot = snap
		v.lastSnapshot.Attributions = copyAttributions(snap.Attributions)
		notes = v.inputEchoLocked(echo.Input.Stream, echo.Input.ForeignFrames)

		if c := snap.InputCompletion; c != nil {
			if v.binding != nil && !v.binding.HasInput() {

				v.markFaultLocked(FaultUnattributable, "the engine's status carries an input_completion on a session that was opened output-only — there is no input to finish")
			} else if v.admitInputCompletionLocked(*c, "status") {
				v.queueReconciledCompletionLocked(*c)
			}
		}
		switch snap.Lifecycle {
		case "closed":
			v.closed, v.closeWhy = true, "engine snapshot reports closed"
			v.markTerminalLocked()
		case "failed":
			v.failed, v.failReason = true, "engine snapshot reports failed"
			v.outcome.setFailure(v.failReason)
			v.markTerminalLocked()
		case "opening", "open", "draining":
			if v.admission == "unknown" {
				v.admission = "admitted"
			}
		}
	} else {
		snap = v.lastSnapshot
	}
	snap.Attributions = copyAttributions(snap.Attributions)
	return snap, nil
}

func (v *VoiceSession) inputEchoLocked(stream, foreign json.RawMessage) []func() {
	var notes []func()
	session := v.sessionID
	if reported := strings.TrimSpace(string(stream)); reported != "" && reported != "null" {
		var n uint64
		if json.Unmarshal(stream, &n) == nil && n == uint64(v.inStream) {
			v.streamTold = ""
		} else if reported != v.streamTold {
			v.streamTold = reported
			declared := fmt.Sprintf("stream %d", v.inStream)
			if v.inStream == 0 {
				declared = "no input stream"
			}
			notes = append(notes, func() {
				logsink.Warn("voice.error", "session %s: the engine reports reading its input from stream %s, but the open declared %s — the frames the host writes are not the frames the engine hears", session, reported, declared)
			})
		}
	}

	var dropped uint64
	if json.Unmarshal(foreign, &dropped) == nil && dropped > v.foreignTold {
		since := dropped - v.foreignTold
		v.foreignTold = dropped

		where := fmt.Sprintf("on a stream other than the declared %d", v.inStream)
		if v.inStream == 0 {
			where = "on an input stream, where this session declared none"
		}
		notes = append(notes, func() {
			logsink.Info("voice.session", "session %s: the engine has dropped %d input frames that came %s (%d since last told) — audio left unread by an earlier session, never heard as this one's", session, dropped, where, since)
		})
	}
	return notes
}

func (v *VoiceSession) Label() string {
	v.mu.Lock()
	s := v.lastSnapshot
	failed, closed, closing := v.failed || v.untrusted, v.closed, v.closing
	opening := v.admission == "pending" || v.admission == "unknown"
	v.mu.Unlock()
	unresolved := s.Recognition.FinalizationPending || s.Synthesis.State == "generating" || s.Playback.State == "playing" || s.Playback.QueuedSamples > 0
	switch {
	case failed || s.Lifecycle == "failed":
		return "Failed"
	case closed || s.Lifecycle == "closed":
		return "Closed"
	case closing || s.Lifecycle == "draining":
		if unresolved {
			return "Draining"
		}
		return "Drained"
	case s.Playback.State == "playing":
		return "Speaking"
	case s.Input.State == "accepting" && s.Recognition.UtteranceOpen:
		return "Listening"
	case opening && s.Lifecycle == "":
		return "Opening"
	case unresolved:
		return "Draining"
	default:
		return "Idle"
	}
}

func (v *VoiceSession) IsOpen() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.sessionID != "" && !v.closed && !v.failed
}

func (v *VoiceSession) Pins() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.sessionID != "" && !v.closed && !v.failed && !v.check
}

func (v *VoiceSession) Alive() bool {
	select {
	case <-v.c.Done():
		return false
	case <-v.exited:
		return false
	default:
	}
	return !v.c.Faulted()
}

func (v *VoiceSession) Faulted() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.failed || v.untrusted || v.c.Faulted()
}

func (v *VoiceSession) EngineFailure() (string, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.failReason, v.failed
}

func (v *VoiceSession) HostFaultKind() HostFaultKind {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.untrusted:
		return v.untrustKind
	case v.c.Faulted():
		return FaultTransport
	}
	return ""
}

func (v *VoiceSession) FaultReason() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.failReason != "":
		return v.failReason
	case v.untrustWhy != "":
		return v.untrustWhy
	}
	return v.c.FaultReason()
}

func (v *VoiceSession) Dropped() uint64 { return v.c.Dropped() }
func (v *VoiceSession) Gaps() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.gaps
}

func (v *VoiceSession) Done() <-chan struct{} {
	out := make(chan struct{})
	term, fault := v.terminal(), v.Untrusted()
	go func() {
		select {
		case <-term:
		case <-fault:
		case <-v.endedCh:
		}
		close(out)
	}()
	return out
}

func (v *VoiceSession) PinReleased() <-chan struct{} {
	out := make(chan struct{})
	var exited <-chan struct{}
	if v.exited != nil {
		exited = v.exited
	} else {
		exited = v.endedCh
	}
	term := v.terminal()
	go func() {
		select {
		case <-term:
		case <-exited:

			v.mu.Lock()
			v.releaseAudioLocked()
			v.mu.Unlock()
		}
		close(out)
	}()
	return out
}

func (v *VoiceSession) id() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.sessionID
}

func (ap *ActivePlugin) Pinned() bool {
	v := ap.Voice.Load()
	return v != nil && v.Pins()
}

func (ap *ActivePlugin) PinReleased() <-chan struct{} {
	v := ap.Voice.Load()
	if v == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	return v.PinReleased()
}

func (ap *ActivePlugin) bindVoiceSession(sup *supervisor.Supervisor) error {
	conn, ok := sup.SessionConnection()
	if !ok {
		return fmt.Errorf("pluginhost: %s: no running child to bind a session to", ap.ID)
	}
	sctx, cancel := context.WithCancel(context.Background())
	ap.sessionCancel = cancel
	ap.sessionDone = make(chan struct{})
	v := ap.voiceForConnection(conn, sup)
	ap.Voice.Store(v)
	if ap.voicePublished != nil {
		ap.voicePublished(v)
	}
	go func() {
		defer close(ap.sessionDone)
		for {
			childCtx, cancelChild := context.WithCancel(sctx)
			err := v.c.Run(childCtx)
			cancelChild()
			if err != nil {
				v.mu.Lock()
				if v.untrustWhy == "" {
					v.untrustWhy = "transport: " + err.Error()
				}
				v.mu.Unlock()
			}
			<-v.endedCh
			conn, err = sup.NextSession(sctx, conn.Exited)
			if err != nil {
				return
			}
			v = ap.voiceForConnection(conn, sup)
			ap.Voice.Store(v)
			if ap.voicePublished != nil {
				ap.voicePublished(v)
			}
		}
	}()
	return nil
}

func (ap *ActivePlugin) voiceForConnection(conn supervisor.SessionConnection, sup *supervisor.Supervisor) *VoiceSession {
	client := supervisor.NewSessionClientFrames(conn.Frames, conn.Stdin, sup.Dispatcher(), 256)
	v := NewVoiceSession(client)
	v.exited = conn.Exited
	v.controlBound = ap.bounds.SessionControlBound()
	if conn.AudioIn != nil {
		v.pair = newAudioPair(conn.AudioIn, conn.AudioOut)
	}
	return v
}
