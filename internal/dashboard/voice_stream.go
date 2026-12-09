package dashboard

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/coder/websocket"
)

const (
	voiceStreamVersion     = 2
	voiceStreamHeaderBytes = 24

	voiceStreamBuffer = 1600
)

type VoiceSession interface {
	ID() string
	Finish(ctx context.Context, endSample int64) error
	Close(ctx context.Context, mode string) error

	Interrupt(ctx context.Context) error

	PlaybackReport(ctx context.Context, r PlaybackReport) error
	Label() string

	Malformed() uint64
	Done() <-chan struct{}
	Released() <-chan struct{}

	InputClosed() <-chan struct{}
	InputCompletionReason() string
}

type VoiceRequest struct {
	Action     string             `json:"action"`
	Mode       string             `json:"mode,omitempty"`
	Rate       int                `json:"rate,omitempty"`
	Channels   int                `json:"channels,omitempty"`
	Processing *CaptureProcessing `json:"processing,omitempty"`
	Playback   *PlaybackReport    `json:"playback,omitempty"`

	Gesture bool `json:"gesture,omitempty"`
}

type operatorGestureKey struct{}

func WithOperatorGesture(ctx context.Context) context.Context {
	return context.WithValue(ctx, operatorGestureKey{}, true)
}

func OperatorGesture(ctx context.Context) bool {
	v, _ := ctx.Value(operatorGestureKey{}).(bool)
	return v
}

type CaptureProcessing struct {
	ChannelRoles     []string `json:"channel_roles,omitempty"`
	EchoCancellation *bool    `json:"echo_cancellation"`
	NoiseSuppression *bool    `json:"noise_suppression"`
	AutoGainControl  *bool    `json:"auto_gain_control"`
	SampleRate       int      `json:"sample_rate"`
}

type PlaybackReport struct {
	SessionID string `json:"session_id"`
	Stream    uint32 `json:"stream"`
	Rendered  int64  `json:"rendered"`
	Rate      int    `json:"rate"`
	Channels  int    `json:"channels"`
	Terminal  bool   `json:"terminal"`
	Outcome   string `json:"outcome"`
}

type VoiceSessionState struct {
	SessionID string `json:"session_id,omitempty"`
	State     string `json:"state"`
	Label     string `json:"label,omitempty"`
	Reason    string `json:"reason,omitempty"`

	Malformed uint64 `json:"malformed,omitempty"`
}

type VoiceEvent struct {
	SessionID string `json:"session_id,omitempty"`
	Sequence  int64  `json:"sequence,omitempty"`
	Type      string `json:"type"`
	Text      string `json:"text,omitempty"`
	Speaker   string `json:"speaker,omitempty"`

	RecognizedText string `json:"recognized_text,omitempty"`
	Corrections    int64  `json:"corrections,omitempty"`

	SpeakerID        string `json:"speaker_id,omitempty"`
	SpeakerUUID      string `json:"speaker_uuid,omitempty"`
	RegistryRevision string `json:"registry_revision,omitempty"`
	Continuity       string `json:"continuity,omitempty"`
	DisplayLabel     string `json:"display_label,omitempty"`
	TrackID          string `json:"track_id,omitempty"`
	StartSample      *int64 `json:"start_sample,omitempty"`
	EndSample        *int64 `json:"end_sample,omitempty"`
	Final            bool   `json:"final,omitempty"`
	Reason           string `json:"reason,omitempty"`

	Superseded bool `json:"superseded,omitempty"`

	Revision uint64 `json:"revision,omitempty"`

	Operator bool `json:"operator,omitempty"`

	Stream uint32 `json:"stream,omitempty"`

	RefersTo    int64    `json:"refers_to,omitempty"`
	Decision    string   `json:"decision,omitempty"`
	Score       *float64 `json:"score,omitempty"`
	Late        bool     `json:"late,omitempty"`
	Attribution string   `json:"attribution,omitempty"`
}

const voiceOutputMode = "output"

type connVoice struct {
	session VoiceSession

	controls *voiceControls
	mic      *browserSource
	micID    string
	spkID    string
	format   audio.Format

	retiring atomic.Bool

	reportMu sync.Mutex
	reportWG sync.WaitGroup
}

func voiceSessionOver(sess VoiceSession) bool {
	if sess == nil {
		return false
	}
	select {
	case <-sess.Done():
		return true
	default:
		return false
	}
}

func (cv *connVoice) retire() {
	cv.reportMu.Lock()
	cv.retiring.Store(true)
	cv.reportMu.Unlock()
	cv.reportWG.Wait()
}

func (cv *connVoice) refusalRelevant() bool {
	if cv.retiring.Load() {
		return false
	}
	select {
	case <-cv.session.Done():
		return false
	default:
		return !cv.retiring.Load()
	}
}

type voiceControl string

const (
	voiceFinish    voiceControl = "finish"
	voiceInterrupt voiceControl = "interrupt"
	voiceClose     voiceControl = "close"

	voiceListen voiceControl = "open to listen"
	voiceSpeak  voiceControl = "open to speak"
)

var ErrVoiceEngineUnavailable = errors.New("the voice engine is not available")

var ErrVoiceEngineRefused = errors.New("the voice engine did not open the session")

func voiceControlSentence(c voiceControl, err error) string {
	if errors.Is(err, ErrVoiceEngineUnavailable) {
		return "Voice engine restarting."
	}
	switch c {
	case voiceFinish:
		return "Couldn't finish listening — your words up to now were kept."
	case voiceInterrupt:
		return "Couldn't stop speaking."
	case voiceClose:
		return "Couldn't end the voice session."
	case voiceListen:
		return "The speech engine couldn't start listening."
	case voiceSpeak:
		return "The speech engine couldn't start speaking."
	}
	return "That voice control didn't work."
}

func voiceControlFailed(who string, c voiceControl, err error) string {
	said := voiceControlSentence(c, err)
	logsink.Warn("voice.error", "%s: the engine refused the %s: %v (the page is told %q)", who, c, err, said)
	return said
}

func voiceOpenRefusal(page, mode string, err error) string {
	if !errors.Is(err, ErrVoiceEngineRefused) && !errors.Is(err, ErrVoiceEngineUnavailable) {
		return err.Error()
	}
	c := voiceListen
	if mode == voiceOutputMode {
		c = voiceSpeak
	}
	return voiceControlFailed("the page at "+page, c, err)
}

func (cv *connVoice) reportRefusal(c voiceControl, err error, send func(string)) {
	if err == nil {
		return
	}
	id := cv.session.ID()
	cv.reportMu.Lock()
	if !cv.refusalRelevant() {
		cv.reportMu.Unlock()
		logsink.Info("voice.session", "session %s: the engine refused the %s after the session retired or ended, so the page is told nothing: %v", id, c, err)
		return
	}
	cv.reportWG.Add(1)
	cv.reportMu.Unlock()
	defer cv.reportWG.Done()
	send(voiceControlFailed("session "+id, c, err))
}

type browserSource struct {
	f       audio.Format
	frames  chan queuedFrame
	closed  chan struct{}
	once    sync.Once
	mu      sync.Mutex
	pending *audio.Frame
	dropped atomic.Uint64

	session string
	loss    droppedRun
}

type queuedFrame struct {
	fr  audio.Frame
	gap bool
}

type droppedRun struct {
	n          uint64
	from, upTo int64
}

func newBrowserSource(f audio.Format) *browserSource {
	return &browserSource{f: f, frames: make(chan queuedFrame, voiceStreamBuffer), closed: make(chan struct{})}
}

func (b *browserSource) Format() audio.Format { return b.f }

func (b *browserSource) named(session string) {
	b.mu.Lock()
	b.session = session
	b.mu.Unlock()
}

func (b *browserSource) push(fr audio.Frame) {
	b.mu.Lock()
	gap := b.loss.n > 0 && fr.Kind == audio.KindPCM
	select {
	case b.frames <- queuedFrame{fr: fr, gap: gap}:
		if !gap {
			b.mu.Unlock()
			return
		}
		session, loss := b.session, b.loss
		b.loss = droppedRun{}
		b.mu.Unlock()
		logsink.Warn("voice.error", "session %s: the microphone's queue (%d frames) was full, so %d frame(s) from the page were dropped (samples %d to %d); a discontinuity is declared on stream %d at sample %d, the first after the loss (%d dropped in this session)",
			session, voiceStreamBuffer, loss.n, loss.from, loss.upTo, fr.Stream, fr.Start, b.dropped.Load())
	default:
		if b.loss.n == 0 {
			b.loss.from = fr.Start
		}
		b.loss.n++
		b.loss.upTo = fr.End(b.f)
		b.mu.Unlock()
		b.dropped.Add(1)
	}
}

func (b *browserSource) end() { b.once.Do(func() { close(b.closed) }) }

func (b *browserSource) Read(ctx context.Context) (audio.Frame, error) {
	b.mu.Lock()
	if p := b.pending; p != nil {
		b.pending = nil
		b.mu.Unlock()
		return *p, nil
	}
	b.mu.Unlock()
	select {
	case q := <-b.frames:
		fr := q.fr
		if q.gap {

			cp := fr
			b.mu.Lock()
			b.pending = &cp
			b.mu.Unlock()
			return audio.Frame{Kind: audio.KindDiscontinuity, Stream: fr.Stream, Start: fr.Start}, nil
		}
		return fr, nil
	case <-b.closed:
		return audio.Frame{}, io.EOF
	case <-ctx.Done():
		return audio.Frame{}, ctx.Err()
	}
}

type browserSink struct {
	s    *Server
	conn carrier
	f    audio.Format
}

func (k *browserSink) Format() audio.Format { return k.f }
func (k *browserSink) Write(ctx context.Context, fr audio.Frame) error {
	return k.s.sendBinary(ctx, k.conn, encodeVoiceStream(k.f, fr))
}
func (k *browserSink) Close() error { return nil }

func encodeVoiceStream(f audio.Format, fr audio.Frame) []byte {
	out := make([]byte, voiceStreamHeaderBytes+len(fr.PCM))
	out[0] = voiceStreamVersion
	out[1] = byte(f.Channels)
	out[2] = byte(fr.Kind)
	binary.LittleEndian.PutUint32(out[4:8], uint32(f.Rate))
	binary.LittleEndian.PutUint32(out[8:12], fr.Seq)
	binary.LittleEndian.PutUint64(out[12:20], uint64(fr.Start))
	binary.LittleEndian.PutUint32(out[20:24], uint32(fr.Stream))
	copy(out[voiceStreamHeaderBytes:], fr.PCM)
	return out
}

func decodeVoiceStream(data []byte) (audio.Format, audio.Frame, error) {
	if len(data) < voiceStreamHeaderBytes {
		return audio.Format{}, audio.Frame{}, fmt.Errorf("voice stream frame is shorter than its header")
	}
	if data[3] != 0 {
		return audio.Format{}, audio.Frame{}, fmt.Errorf("voice stream frame sets a reserved header byte this identity does not understand")
	}
	f := audio.Format{Rate: int(binary.LittleEndian.Uint32(data[4:8])), Channels: int(data[1])}
	if !f.Valid() {
		return audio.Format{}, audio.Frame{}, fmt.Errorf("voice stream frame declares a format that is not audio")
	}
	fr := audio.Frame{Kind: audio.Kind(data[2]), Stream: uint32(binary.LittleEndian.Uint32(data[20:24])), Seq: binary.LittleEndian.Uint32(data[8:12]), Start: int64(binary.LittleEndian.Uint64(data[12:20]))}
	switch fr.Kind {
	case audio.KindPCM:
		if (len(data)-voiceStreamHeaderBytes)%f.BytesPerSample() != 0 {
			return audio.Format{}, audio.Frame{}, fmt.Errorf("voice stream frame is not a whole number of samples for the channel count it declares")
		}
		fr.PCM = append([]byte(nil), data[voiceStreamHeaderBytes:]...)
	case audio.KindDiscontinuity, audio.KindEnd:
		if len(data) != voiceStreamHeaderBytes {
			return audio.Format{}, audio.Frame{}, fmt.Errorf("a voice stream frame of kind %d carries no samples", fr.Kind)
		}
	default:
		return audio.Format{}, audio.Frame{}, fmt.Errorf("voice stream frame kind %d is not one this identity understands", fr.Kind)
	}
	return f, fr, nil
}

var voiceConnSeq atomic.Uint64

type voiceOpenAttempt struct {
	cancel  context.CancelFunc
	settled chan struct{}
}

func (cl *wsClient) finishVoiceOpen(attempt *voiceOpenAttempt) bool {
	cl.vmu.Lock()
	defer cl.vmu.Unlock()
	if cl.opening != attempt {
		return false
	}
	cl.opening = nil
	return true
}

func (s *Server) handleVoiceSession(ctx context.Context, conn carrier, req *VoiceRequest) {
	h := s.currentHandler()
	if req == nil {
		s.sendError(ctx, conn, "voice_session needs an action")
		return
	}
	cl := s.client(conn)
	if cl == nil {
		return
	}
	switch req.Action {
	case "open":
		if h.AudioPlane == nil || h.VoiceSessionOpen == nil || h.VoiceEngine == nil || !h.VoiceEngine() {
			s.sendVoiceState(ctx, conn, VoiceSessionState{State: "refused", Reason: "no speech engine is active"})
			return
		}
		f := audio.Format{Rate: req.Rate, Channels: req.Channels}
		if !f.Valid() {
			s.sendVoiceState(ctx, conn, VoiceSessionState{State: "refused", Reason: "the page must declare its capture rate and channels"})
			return
		}
		mode := req.Mode
		if mode == "" {
			mode = "meeting"
		}

		cl.vmu.Lock()
		if cl.opening != nil || (cl.voice != nil && !voiceSessionOver(cl.voice.session)) {
			cl.vmu.Unlock()
			s.sendVoiceState(ctx, conn, VoiceSessionState{State: "refused", Reason: "this page already holds a session"})
			return
		}
		openCtx, cancel := context.WithCancel(ctx)
		attempt := &voiceOpenAttempt{cancel: cancel, settled: make(chan struct{})}
		cl.opening = attempt
		cl.vmu.Unlock()
		stop := context.AfterFunc(s.serverTurnCtx(), cancel)
		if !s.runJob(func() {
			defer close(attempt.settled)
			defer stop()
			defer cancel()
			s.openPageVoice(ctx, openCtx, conn, cl, h, req, f, mode, attempt)
		}) {
			stop()
			cancel()
			close(attempt.settled)
			cl.finishVoiceOpen(attempt)
			s.sendVoiceState(ctx, conn, VoiceSessionState{State: "refused", Reason: "identity is stopping"})
		}
	case "interrupt":
		cl.vmu.Lock()
		cv := cl.voice
		cl.vmu.Unlock()
		if cv == nil {
			return
		}

		if !s.background(h, func() {
			jctx := s.serverTurnCtx()
			cv.reportRefusal(voiceInterrupt, cv.session.Interrupt(jctx), func(message string) {
				s.sendError(jctx, conn, message)
			})
		}) {
			s.sendError(ctx, conn, "identity is stopping")
		}
	case "playback":

		cl.vmu.Lock()
		cv := cl.voice
		cl.vmu.Unlock()
		r := req.Playback
		if cv == nil || r == nil {
			s.sendVoiceEvent(ctx, conn, VoiceEvent{Type: "receipt_refused", Reason: "no voice session is open on this page, or the report is empty"})
			return
		}
		if r.SessionID != cv.session.ID() {
			s.sendVoiceEvent(ctx, conn, VoiceEvent{SessionID: r.SessionID, Type: "receipt_refused", Stream: r.Stream, Reason: fmt.Sprintf("the report names session %q; this page holds %q", r.SessionID, cv.session.ID())})
			return
		}

		report := *r
		if !s.background(h, func() {
			jctx := s.serverTurnCtx()
			if err := cv.session.PlaybackReport(jctx, report); err != nil {

				logsink.Info("voice.session", "session %s: the engine refused the playback receipt for stream %d: %v", report.SessionID, report.Stream, err)
				s.sendVoiceEvent(jctx, conn, VoiceEvent{SessionID: report.SessionID, Type: "receipt_refused", Stream: report.Stream})
			}
		}) {
			s.sendError(ctx, conn, "identity is stopping")
		}
	case "close", "abort":
		cl.vmu.Lock()
		if pending := cl.opening; pending != nil {
			cl.opening = nil
			pending.cancel()
			cl.vmu.Unlock()
			s.sendVoiceState(ctx, conn, VoiceSessionState{State: "closed"})
			return
		}
		cv := cl.voice
		cl.vmu.Unlock()
		if cv == nil {
			s.sendError(ctx, conn, "no voice session is open")
			return
		}
		mode := "drain"
		if req.Action == "abort" {
			mode = "abort"
		}
		cv.retire()
		if err := cv.session.Close(ctx, mode); err != nil {

			s.sendError(ctx, conn, voiceControlFailed("session "+cv.session.ID(), voiceClose, err))
		}
	default:
		s.sendError(ctx, conn, "voice_session action must be open, close, abort, interrupt or playback")
	}
}

func (s *Server) openPageVoice(ctx, openCtx context.Context, conn carrier, cl *wsClient, h *WSHandler, req *VoiceRequest, f audio.Format, mode string, attempt *voiceOpenAttempt) {

	var openedID string
	refuse := func(reason string) {
		if cl.finishVoiceOpen(attempt) {

			if openedID != "" {
				s.beginVoiceRefusal(openedID)
			}
			told := s.sendMsg(ctx, conn, ServerMessage{Type: "voice_session", VoiceSession: &VoiceSessionState{State: "refused", Reason: reason}}) == nil
			if hook := refusalWritten.Load(); hook != nil && openedID != "" {
				(*hook)(openedID)
			}
			if openedID != "" {
				s.endVoiceRefusal(openedID, reason, told)
			}
		}
	}
	if openCtx.Err() != nil {
		refuse("voice open was cancelled")
		return
	}
	n := voiceConnSeq.Add(1)
	cv := &connVoice{spkID: fmt.Sprintf("browser:%d:spk", n), format: f, controls: newVoiceControls()}
	plane := h.AudioPlane()

	var mic *audio.Endpoint
	if mode != voiceOutputMode {
		cv.mic, cv.micID = newBrowserSource(f), fmt.Sprintf("browser:%d:mic", n)
		mic = &audio.Endpoint{ID: cv.micID, Label: "browser", Source: cv.mic}
		if err := plane.Register(mic); err != nil {
			refuse(err.Error())
			return
		}
	}
	spk := &audio.Endpoint{ID: cv.spkID, Label: "browser", Sink: &browserSink{s: s, conn: conn, f: f}}
	retire := func() {
		plane.Retire(mic)
		plane.Retire(spk)
	}
	if err := plane.Register(spk); err != nil {
		plane.Retire(mic)
		refuse(err.Error())
		return
	}

	if req.Gesture {
		openCtx = WithOperatorGesture(openCtx)
	}

	openCtx = WithVoiceOpening(openCtx, func(id string) {
		openedID = id
		s.noteVoiceHeld(id, conn)
	})
	sess, err := h.VoiceSessionOpen(openCtx, cv.micID, cv.spkID, mode, req.Processing)
	if err != nil {
		retire()
		reason := voiceOpenRefusal(cl.addr, mode, err)

		if errors.Is(err, ErrVoiceEngineRefused) {
			if other := s.voiceHolderOtherThan(conn); other != "" {
				reason += " " + voiceHeldElsewhere(cl.addr, other)
			}
		}
		refuse(reason)
		return
	}
	cv.session = sess
	if cv.mic != nil {
		cv.mic.named(sess.ID())
	}

	started := make(chan struct{})

	cl.vmu.Lock()
	owned := cl.opening == attempt
	watching := owned && openCtx.Err() == nil && s.runJob(func() {
		s.watchVoiceSession(ctx, conn, cl, cv, started, retire)
	})
	var forgotten []string
	if watching {
		cl.opening = nil
		cl.voice = cv
		forgotten = cl.noteOpenedLocked(sess.ID())
	}
	cl.vmu.Unlock()
	s.forgetVoiceSessions(forgotten)
	if !watching {

		s.forgetVoiceSessions([]string{sess.ID()})
		if cv.mic != nil {
			cv.mic.end()
		}
		retire()
		abortPageVoice(ctx, sess)
		refuse("identity is stopping")
		return
	}

	logsink.Info("voice.session", "session %s opened by the page at %s (%s; mode %s; endpoints %s, %s)", sess.ID(), cl.addr, clip(cl.agent, 60), mode, cv.micID, cv.spkID)
	s.sendVoiceState(ctx, conn, VoiceSessionState{SessionID: sess.ID(), State: "open", Label: sess.Label(), Malformed: sess.Malformed()})
	close(started)
}

func (s *Server) watchVoiceSession(ctx context.Context, conn carrier, cl *wsClient, cv *connVoice, started <-chan struct{}, retire func()) {
	defer retire()
	life := s.serverTurnCtx()

	select {
	case <-started:
	case <-life.Done():
		return
	}
	sess := cv.session

	inputClosed := sess.InputClosed()
	for ended := false; !ended; {
		select {
		case <-inputClosed:
			inputClosed = nil
			select {
			case <-sess.Done():
				continue
			default:
			}
			why := sess.InputCompletionReason()
			logsink.Info("voice.session", "session %s stopped accepting speech (%s)", sess.ID(), clip(why, 120))
			s.sendVoiceState(ctx, conn, VoiceSessionState{SessionID: sess.ID(), State: "input_complete", Label: sess.Label(), Reason: why, Malformed: sess.Malformed()})
		case <-cv.controls.ready:
			s.sendVoiceControls(conn, cl, cv)
		case <-sess.Done():
			ended = true
		case <-life.Done():
			return
		}
	}

	s.sendVoiceControls(conn, cl, cv)

	logsink.Info("voice.session", "session %s of the page at %s ended (%s)", sess.ID(), cl.addr, sess.Label())
	s.sendVoiceState(context.Background(), conn, VoiceSessionState{SessionID: sess.ID(), State: "closed", Label: sess.Label(), Malformed: sess.Malformed()})
	if cv.mic != nil {
		cv.mic.end()
	}
	select {
	case <-sess.Released():
	case <-life.Done():
		return
	}
	cl.vmu.Lock()
	if cl.voice == cv {
		cl.voice = nil
	}
	cl.vmu.Unlock()
}

func (s *Server) handleVoiceStream(ctx context.Context, conn carrier, data []byte) {
	cl := s.client(conn)
	if cl == nil {
		return
	}
	cl.vmu.Lock()
	cv := cl.voice
	cl.vmu.Unlock()
	if cv == nil {
		s.sendError(ctx, conn, "no voice session is open — open one before streaming")
		return
	}
	if cv.mic == nil {

		s.sendError(ctx, conn, "this page's voice session has no microphone — it was opened to speak replies only")
		return
	}
	f, fr, err := decodeVoiceStream(data)
	if err != nil {
		s.sendError(ctx, conn, err.Error())
		return
	}
	if f != cv.format {
		s.sendError(ctx, conn, fmt.Sprintf("voice stream frame is %s but the session was opened at %s", f, cv.format))
		return
	}
	if fr.Kind == audio.KindDiscontinuity {

		logsink.Warn("voice.error", "session %s: the page at %s declared a gap in its microphone: a discontinuity on stream %d at sample %d (%d frame(s) dropped here in this session)",
			cv.session.ID(), cl.addr, fr.Stream, fr.Start, cv.mic.dropped.Load())
	}
	cv.mic.push(fr)
	if fr.Kind == audio.KindEnd {

		h := s.currentHandler()
		if h == nil || !s.background(h, func() {
			jctx := s.serverTurnCtx()
			if err := cv.session.Finish(jctx, fr.Start); err != nil {
				cv.reportRefusal(voiceFinish, fmt.Errorf("the page's end at sample %d: %w", fr.Start, err), func(message string) {
					s.sendError(jctx, conn, message)
				})
			}
		}) {
			s.sendError(ctx, conn, "identity is stopping")
		}
	}
}

func (s *Server) dropVoiceSession(cl *wsClient) {
	if cl == nil {
		return
	}
	cl.vmu.Lock()
	pending := cl.opening
	if pending != nil {
		cl.opening = nil
		pending.cancel()
	}
	cv := cl.voice
	cl.vmu.Unlock()
	if pending != nil {

		select {
		case <-pending.settled:
		case <-s.serverTurnCtx().Done():
		}
	}
	if cv == nil {
		return
	}
	if cv.mic != nil {
		cv.mic.end()
	}
	abortPageVoice(s.serverTurnCtx(), cv.session)
}

const pageAbortBound = 5 * time.Second

func abortPageVoice(ctx context.Context, session VoiceSession) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageAbortBound)
	defer cancel()
	if err := session.Close(ctx, "abort"); err != nil {
		logsink.Warn("voice.error", "session %s refused page cleanup abort: %v", session.ID(), err)
	}
}

func (s *Server) client(conn carrier) *wsClient {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	return s.wsConns[conn]
}

func voiceHeldElsewhere(asking, holding string) string {
	machine := func(addr string) string {
		if host, _, err := net.SplitHostPort(addr); err == nil {
			return host
		}
		return addr
	}
	if h := machine(holding); h != machine(asking) {
		return "Another page holds the voice session (the page at " + h + ")."
	}
	return "Another page on this machine holds the voice session."
}

func (s *Server) voiceHolderOtherThan(conn carrier) string {
	s.wsMu.Lock()
	others := make([]*wsClient, 0, len(s.wsConns))
	for c, cl := range s.wsConns {
		if c != conn {
			others = append(others, cl)
		}
	}
	s.wsMu.Unlock()
	for _, cl := range others {
		cl.vmu.Lock()
		held := cl.voice != nil
		cl.vmu.Unlock()
		if held {
			return cl.addr
		}
	}
	return ""
}

func (s *Server) sendVoiceState(ctx context.Context, conn carrier, st VoiceSessionState) {
	s.sendMsg(ctx, conn, ServerMessage{Type: "voice_session", VoiceSession: &st})
}

func (s *Server) sendVoiceEvent(ctx context.Context, conn carrier, ev VoiceEvent) {
	s.sendMsg(ctx, conn, ServerMessage{Type: "voice_event", VoiceEvent: &ev})
}

func (s *Server) BroadcastVoiceEvent(ev VoiceEvent) {
	if key, kept := s.keptNotice(ev); kept {
		s.sayKeptNotice(key, ev)
		return
	}
	s.broadcast(ServerMessage{Type: "voice_event", VoiceEvent: &ev})
}

type VoiceReplyRef struct {
	SessionID   string `json:"session_id"`
	SynthesisID string `json:"synthesis_id,omitempty"`
	Route       string `json:"route"`
	TextOnly    bool   `json:"text_only,omitempty"`

	Fallback bool `json:"fallback,omitempty"`
}

type VoiceHush struct {
	SessionID   string `json:"session_id"`
	SynthesisID string `json:"synthesis_id,omitempty"`
	Route       string `json:"route"`
	Reason      string `json:"reason,omitempty"`
}

func (s *Server) BroadcastVoiceHush(h VoiceHush) {
	s.broadcast(ServerMessage{Type: "voice_hush", VoiceHush: &h})
}

func (s *Server) BroadcastVoiceReply(ref VoiceReplyRef, text string) {
	s.broadcast(ServerMessage{Type: "response", Message: text, Role: "identity", Done: true, VoiceReply: &ref})
}

func (s *Server) sendBinary(ctx context.Context, conn carrier, data []byte) error {
	cl := s.client(conn)
	if cl == nil {
		return fmt.Errorf("connection already dropped")
	}
	wctx, cancel := context.WithTimeout(ctx, writeWait)
	defer cancel()
	cl.mu.Lock()
	err := conn.Write(wctx, websocket.MessageBinary, data)
	cl.mu.Unlock()
	if err != nil {
		s.dropConn(conn)
	}
	return err
}

func clip(v string, n int) string {
	if len(v) <= n {
		return v
	}
	return v[:n] + "…"
}
