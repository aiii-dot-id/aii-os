package ledger

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/aiii-dot-id/aii-os/internal/atomicfile"
	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/hold"
)

func readTailEvents(f *os.File, k int) ([]*Event, error) {
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if size == 0 {
		return nil, nil
	}
	var buf []byte
	for win := int64(512 * 1024); ; win *= 2 {
		if win > size {
			win = size
		}
		buf = make([]byte, win)
		if _, err := f.ReadAt(buf, size-win); err != nil {
			return nil, fmt.Errorf("tail read: %w", err)
		}
		if win == size || bytes.Count(buf, []byte{'\n'}) >= k+2 {
			if win < size {

				if i := bytes.IndexByte(buf, '\n'); i >= 0 {
					buf = buf[i+1:]
				}
			}
			break
		}
	}

	var lines [][]byte
	for _, ln := range bytes.Split(buf, []byte{'\n'}) {
		if ln = bytes.TrimSpace(ln); len(ln) != 0 {
			lines = append(lines, ln)
		}
	}
	if len(lines) > k+1 {
		lines = lines[len(lines)-k-1:]
	}
	events := make([]*Event, 0, len(lines))
	for _, ln := range lines {
		e, err := decodeEvent(ln)
		if err != nil {
			return nil, fmt.Errorf("tail parse: %w", err)
		}
		events = append(events, &e)
	}
	return events, nil
}

type Event struct {
	Seq       uint64
	Prev      string
	Timestamp string
	Type      EventType
	Ring      int
	Content   string
	Payload   json.RawMessage
	Sig       string

	sealed bool

	closing bool

	container string
}

func (e *Event) EntryBytes() []byte {
	var b bytes.Buffer
	b.WriteString(`{"content":`)
	b.Write(jsonString(e.Content))
	b.WriteString(`,"prev":`)
	b.Write(jsonString(e.Prev))
	b.WriteString(`,"ring":`)
	b.WriteString(strconv.Itoa(e.Ring))
	b.WriteString(`,"seq":`)
	b.WriteString(strconv.FormatUint(e.Seq, 10))
	b.WriteString(`,"ts":`)
	b.Write(jsonString(e.Timestamp))
	b.WriteString(`,"type":`)
	b.Write(jsonString(string(e.Type)))
	b.WriteByte('}')
	return b.Bytes()
}

func (e *Event) EntryHash() string {
	sum := e.entrySum()
	return hex.EncodeToString(sum[:])
}

func (e *Event) entrySum() [32]byte { return sha256.Sum256(e.EntryBytes()) }

func jsonString(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		panic("encoding a Go string as JSON cannot fail: " + err.Error())
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
}

type wireRecord struct {
	Entry   json.RawMessage `json:"entry"`
	Payload json.RawMessage `json:"payload"`
	Sig     string          `json:"sig"`
}

type wireEntry struct {
	Content string    `json:"content"`
	Prev    string    `json:"prev"`
	Ring    int       `json:"ring"`
	Seq     uint64    `json:"seq"`
	Ts      string    `json:"ts"`
	Type    EventType `json:"type"`
}

func (e Event) MarshalJSON() ([]byte, error) {
	if len(e.Payload) == 0 {
		return nil, errors.New("event has no payload")
	}
	var b bytes.Buffer
	b.WriteString(`{"entry":`)
	b.Write(e.EntryBytes())
	b.WriteString(`,"payload":`)
	b.Write(e.Payload)
	if e.Sig != "" {
		b.WriteString(`,"sig":`)
		b.Write(jsonString(e.Sig))
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (e *Event) UnmarshalJSON(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var w wireRecord
	if err := dec.Decode(&w); err != nil {
		return err
	}
	if len(w.Entry) == 0 || len(w.Payload) == 0 {
		return fmt.Errorf("%w: a record carries an entry and a payload", ErrNotCanonical)
	}
	edec := json.NewDecoder(bytes.NewReader(w.Entry))
	edec.DisallowUnknownFields()
	var en wireEntry
	if err := edec.Decode(&en); err != nil {
		return fmt.Errorf("entry: %w", err)
	}
	ev := Event{
		Seq: en.Seq, Prev: en.Prev, Timestamp: en.Ts, Type: en.Type, Ring: en.Ring,
		Content: en.Content, Payload: bytes.Clone(w.Payload), Sig: w.Sig,
	}
	if !bytes.Equal(ev.EntryBytes(), w.Entry) {
		return fmt.Errorf("%w: entry bytes are not the canonical form", ErrNotCanonical)
	}
	if len(w.Payload) == 0 || w.Payload[0] != '{' {
		return fmt.Errorf("%w: payload must be a JSON object", ErrNotCanonical)
	}
	canonical, err := canonicaljson.CanonicalizeV1(w.Payload)
	if err != nil {
		return fmt.Errorf("payload: %w", err)
	}
	if !bytes.Equal(canonical, w.Payload) {
		return fmt.Errorf("%w: payload bytes are not the canonical form", ErrNotCanonical)
	}
	*e = ev
	return nil
}

type EventType string

const (
	EventRing0Genesis EventType = "ring0.genesis"

	EventRelationshipUpsert EventType = "relationship.upsert"

	EventBeliefPromote EventType = "belief.promote"

	EventExperienceCreate    EventType = "experience.create"
	EventBeliefUpsert        EventType = "belief.upsert"
	EventEdgeCreate          EventType = "edge.create"
	EventSelfModelSynthesize EventType = "self_model.synthesize"

	EventIntentionCreate       EventType = "intention.create"
	EventIntentionStateChange  EventType = "intention.state_change"
	EventCommitmentPromised    EventType = "commitment.promised"
	EventCommitmentStateChange EventType = "commitment.state_change"

	EventBeliefArchive   EventType = "belief.archive"
	EventBeliefSupersede EventType = "belief.supersede"
	EventEdgeArchive     EventType = "edge.archive"

	EventWorkingStyleUpsert EventType = "working_style.upsert"

	EventConsolidationRun EventType = "consolidation.run"
	EventDreamRun         EventType = "dream.run"

	EventSystemWitnessed EventType = "system.witnessed"

	EventTrustEpochAccepted EventType = "trust.epoch_accepted"

	EventNetworkNameClaimed EventType = "network.name_claimed"
)

func CanonicalRings(t EventType) []int {
	switch t {
	case EventRing0Genesis:
		return []int{0}
	case EventRelationshipUpsert:
		return []int{1}
	case EventBeliefPromote:
		return []int{2}
	case EventExperienceCreate, EventBeliefUpsert, EventEdgeCreate,
		EventSelfModelSynthesize, EventIntentionCreate, EventIntentionStateChange,
		EventCommitmentPromised, EventCommitmentStateChange,
		EventWorkingStyleUpsert, EventBeliefArchive, EventBeliefSupersede,
		EventEdgeArchive,

		EventConsolidationRun, EventDreamRun:
		return []int{3}
	case EventSystemWitnessed:
		return []int{0}
	case EventTrustEpochAccepted:
		return []int{0}
	case EventNetworkNameClaimed:
		return []int{0}
	default:
		return nil
	}
}

func AllEventTypes() []EventType {
	return []EventType{
		EventRing0Genesis,
		EventRelationshipUpsert,
		EventBeliefPromote,
		EventExperienceCreate,
		EventBeliefUpsert,
		EventEdgeCreate,
		EventSelfModelSynthesize,
		EventIntentionCreate,
		EventIntentionStateChange,
		EventCommitmentPromised,
		EventCommitmentStateChange,
		EventWorkingStyleUpsert,
		EventConsolidationRun,
		EventDreamRun,
		EventBeliefArchive,
		EventBeliefSupersede,
		EventEdgeArchive,
		EventSystemWitnessed,
		EventTrustEpochAccepted,
		EventNetworkNameClaimed,
	}
}

type Ledger struct {
	path string
	dir  string

	dirLock  *os.File
	mu       sync.Mutex
	file     *os.File
	writer   *bufio.Writer
	lastSeq  uint64
	lastHash string

	modelID atomic.Pointer[string]

	sealedSeq  uint64
	sealedHash string
	segments   []segment

	sealErr error

	hold atomic.Pointer[hold.Hold]

	beforeSync func()
}

func (l *Ledger) frozenHold() (hold.Hold, bool) {
	h := l.hold.Load()
	if h == nil {
		return hold.Hold{}, false
	}
	return *h, true
}

func (l *Ledger) frozenErr(op string) error {
	h, frozen := l.frozenHold()
	if !frozen {
		return nil
	}
	return fmt.Errorf("%s refused — %w (%s): %s", op, ErrFrozen, h.Name(), h.Reason)
}

func (l *Ledger) FrozenError() error {
	return l.frozenErr("append")
}

func (l *Ledger) currentModelID() string {
	if p := l.modelID.Load(); p != nil {
		return *p
	}
	return ""
}

func (l *Ledger) SetFrozen(reason string) { l.SetHold(hold.Safe(reason)) }

func (l *Ledger) SetHold(h hold.Hold) {
	if h.Reason == "" {
		return
	}
	cp := h
	l.hold.CompareAndSwap(nil, &cp)
}

func New(path string) (*Ledger, error) {
	return openLedger(path, nil)
}

func NewForBirth(path string) (*Ledger, error) {
	return openLedger(path, func() error {
		artifact, err := RecordArtifact(path)
		if err != nil {
			return fmt.Errorf("inspect birth record: %w", err)
		}
		if artifact != "" {
			return fmt.Errorf("%w: %s", ErrRecordExists, artifact)
		}
		return nil
	})
}

var ErrRecordExists = errors.New("birth requires an empty record")

var syncLedgerDir = atomicfile.SyncDir

func openLedger(path string, beforeCleanup func() error) (*Ledger, error) {
	dir := filepath.Dir(path)
	l := &Ledger{
		path:     path,
		dir:      dir,
		lastHash: "",
		lastSeq:  0,
	}

	dirLock, err := lockLedgerDir(dir)
	if err != nil {
		return nil, err
	}
	l.dirLock = dirLock
	opened := false
	defer func() {
		if !opened {
			_ = dirLock.Close()
		}
	}()
	if beforeCleanup != nil {
		if err := beforeCleanup(); err != nil {
			return nil, err
		}
	}
	if err := sweepDebris(dir); err != nil {
		return nil, fmt.Errorf("ledger directory: %w", err)
	}
	segs, err := listSegments(dir)
	if err != nil {
		return nil, fmt.Errorf("sealed segments: %w", err)
	}
	if len(segs) > 0 {
		newest := segs[len(segs)-1]
		seq, hash, err := segmentEnd(&newest)
		if err != nil {
			return nil, fmt.Errorf("sealed segment: %w", err)
		}
		l.sealedSeq, l.sealedHash, l.segments = seq, hash, segs
		l.lastSeq, l.lastHash = seq, hash
		if err := reconcileTail(path, &newest); err != nil {
			return nil, fmt.Errorf("finishing an interrupted seal: %w", err)
		}
	}

	_, statErr := os.Lstat(path)
	created := errors.Is(statErr, os.ErrNotExist)
	f, err := atomicfile.OpenAppendRemovable(path, 0600)
	if err != nil {
		return nil, fmt.Errorf("cannot open ledger file: %w", err)
	}

	unmake := func() string {
		if !created {
			return ""
		}
		if rmErr := os.Remove(path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return fmt.Sprintf(" (the empty file it created could not be removed: %v)", rmErr)
		}
		return ""
	}
	if err := lockLedgerFile(f); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			return nil, fmt.Errorf("cannot lock ledger file %q: %w (close after refusal: %v)%s", path, err, closeErr, unmake())
		}
		return nil, fmt.Errorf("cannot lock ledger file %q: %w%s", path, err, unmake())
	}

	info, err := f.Stat()
	if err != nil {
		if closeErr := f.Close(); closeErr != nil {
			return nil, fmt.Errorf("cannot inspect ledger file %q: %w (close after refusal: %v)%s", path, err, closeErr, unmake())
		}
		return nil, fmt.Errorf("cannot inspect ledger file %q: %w%s", path, err, unmake())
	}
	if info.Size() == 0 {
		if err := syncLedgerDir(dir); err != nil {

			left := ""
			if closeErr := f.Close(); closeErr != nil {
				left = fmt.Sprintf(" (close after refusal: %v)", closeErr)
			}
			left += unmake()
			return nil, fmt.Errorf("cannot make the new ledger file %q durable in its directory: %w%s", path, err, left)
		}
	}
	if err := l.readChainState(f); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			return nil, fmt.Errorf("cannot read existing ledger: %w (close after refusal: %v)", err, closeErr)
		}
		return nil, fmt.Errorf("cannot read existing ledger: %w", err)
	}

	l.file = f
	l.writer = bufio.NewWriter(f)

	opened = true
	return l, nil
}

func (l *Ledger) readChainState(file *os.File) error {
	r := bufio.NewReaderSize(file, 64*1024)
	first := true
	for {
		piece, err := r.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return err
		}
		terminated := bytes.HasSuffix(piece, []byte("\n"))
		line := bytes.TrimSpace(piece)
		if len(line) == 0 {
			if err == io.EOF {
				return nil
			}
			continue
		}
		if !terminated {
			return fmt.Errorf("%w: %s ends in a line without its newline (%d bytes); New does not recover it: boot's OpenVerified does, after the record proves, preserving those bytes before it truncates", ErrRecordUnreadable, l.path, len(piece))
		}
		evt, err := decodeEvent(line)
		if err != nil {
			return fmt.Errorf("%w: malformed ledger line: %w", ErrRecordUnreadable, err)
		}
		if first && l.sealedSeq > 0 && (evt.Seq != l.sealedSeq+1 || evt.Prev != l.sealedHash) {
			return fmt.Errorf("%w: %w: tail begins at record %d and does not continue the sealed run ending at %d", ErrRecordUnreadable, ErrTailConflict, evt.Seq, l.sealedSeq)
		}
		first = false
		l.lastSeq = evt.Seq
		l.lastHash = evt.EntryHash()
		if err == io.EOF {
			return nil
		}
	}
}

func (l *Ledger) SetModelID(modelID string) {
	cp := modelID
	l.modelID.Store(&cp)
}

const tailCheckDepth = 8

func (l *Ledger) verifyTailBeforeAppend(kp *crypto.KeyPair) error {

	events, err := readTailEvents(l.file, tailCheckDepth)
	if err != nil {
		return err
	}
	n := len(events)
	if n == 0 {
		if l.lastSeq != l.sealedSeq || l.lastHash != l.sealedHash {
			return fmt.Errorf("tail read found no events but lastSeq=%d (sealed through %d) — ledger file truncated", l.lastSeq, l.sealedSeq)
		}
		return nil
	}
	pubKey := kp.PublicKeyBytes()
	for i, evt := range events {
		if i == 0 && l.sealedSeq > 0 && evt.Seq == l.sealedSeq+1 && evt.Prev != l.sealedHash {
			return fmt.Errorf("tail event seq %d: prev does not link to the sealed run", evt.Seq)
		}
		if i > 0 {
			if evt.Seq != events[i-1].Seq+1 {
				return fmt.Errorf("tail event seq %d: not consecutive after %d", evt.Seq, events[i-1].Seq)
			}
			if evt.Prev != events[i-1].EntryHash() {
				return fmt.Errorf("tail event seq %d: prev linkage broken", evt.Seq)
			}
		}
		if crypto.ContentHash(evt.Payload) != evt.Content {
			return fmt.Errorf("tail event seq %d: content mismatch", evt.Seq)
		}
		if err := verifyEventSignature(evt, pubKey); err != nil {
			return fmt.Errorf("tail event seq %d: %w", evt.Seq, err)
		}
	}
	if events[n-1].Seq != l.lastSeq {
		return fmt.Errorf("tail ends at seq %d but lastSeq=%d — ledger file diverged from chain state", events[n-1].Seq, l.lastSeq)
	}
	if l.lastHash != events[n-1].EntryHash() {
		return fmt.Errorf("in-memory chain state diverged from file tail")
	}
	return nil
}

const (
	goldSignatureTag     = "AII-LEDGER-LINE-SIGNATURE-GOLD"
	goldArtifactKind     = "aii.ledger.line"
	goldCanonicalization = "aii-canonical-json"
	goldSuiteID          = "aii-pq-mldsa87"
	goldRoleIdentity     = "identity"
)

func SignatureInputGold(alg, keyID, entryHash string) []byte {
	return []byte(goldSignatureTag + "\n" +
		"artifact_kind:" + goldArtifactKind + "\n" +
		"canonicalization:" + goldCanonicalization + "\n" +
		"suite_id:" + goldSuiteID + "\n" +
		"role:" + goldRoleIdentity + "\n" +
		"alg:" + alg + "\n" +
		"key_id:" + keyID + "\n" +
		"entry_sha256:" + entryHash + "\n")
}

func verifyEventSignature(evt *Event, pubKey []byte) error {
	if evt.Sig == "" {
		return fmt.Errorf("%w: record carries no proof", ErrUnsignedRecord)
	}
	sig, err := base64.StdEncoding.DecodeString(evt.Sig)
	if err != nil {
		return fmt.Errorf("invalid signature encoding: %w", err)
	}
	input := SignatureInputGold(crypto.SigAlg, crypto.PublicKeyFingerprint(pubKey), evt.EntryHash())
	if err := crypto.Verify(pubKey, input, sig); err != nil {
		return fmt.Errorf("signature verification failed: %w", err)
	}
	return nil
}

type PreparedPayload struct {
	raw json.RawMessage
}

func (p PreparedPayload) Bytes() []byte {
	return bytes.Clone(p.raw)
}

func (l *Ledger) PreparePayload(payload any) (PreparedPayload, error) {
	return preparePayload(payload, l.currentModelID())
}

func (l *Ledger) PreparePayloadWithModel(payload any, modelID string) (PreparedPayload, error) {
	return preparePayload(payload, modelID)
}

type ScreenFunc func(eventType EventType, canonical []byte) ([]byte, error)

func (l *Ledger) PreparePayloadScreened(eventType EventType, payload any, modelID string, screen ScreenFunc) (PreparedPayload, error) {
	if screen == nil {
		return PreparedPayload{}, errors.New("no secret screen was given; nothing is signed without it")
	}
	if modelID == "" {
		modelID = l.currentModelID()
	}
	prepared, err := preparePayload(payload, modelID)
	if err != nil {
		return PreparedPayload{}, err
	}
	screened, err := screen(eventType, prepared.raw)
	if err != nil {
		return PreparedPayload{}, err
	}
	if bytes.Equal(screened, prepared.raw) {
		return prepared, nil
	}
	canonical, err := canonicaljson.CanonicalizeV1(screened)
	if err != nil {
		return PreparedPayload{}, fmt.Errorf("the screened payload is not canonicalizable: %w", err)
	}
	return PreparedPayload{raw: canonical}, nil
}

func preparePayload(payload any, modelID string) (PreparedPayload, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return PreparedPayload{}, fmt.Errorf("payload marshal failed: %w", err)
	}

	if _, err := canonicaljson.CanonicalizeV1(raw); err != nil {
		return PreparedPayload{}, fmt.Errorf("payload is not canonicalizable: %w", err)
	}
	raw, err = stampModelID(raw, modelID)
	if err != nil {
		return PreparedPayload{}, err
	}

	canonical, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		return PreparedPayload{}, fmt.Errorf("payload is not canonicalizable: %w", err)
	}
	return PreparedPayload{raw: canonical}, nil
}

func (l *Ledger) Append(eventType EventType, ring int, payload any, kp *crypto.KeyPair) (*Event, error) {
	if err := l.frozenErr("append"); err != nil {
		return nil, err
	}
	prepared, err := l.PreparePayload(payload)
	if err != nil {
		return nil, err
	}
	return l.AppendPrepared(eventType, ring, prepared, kp)
}

func (l *Ledger) AppendPrepared(eventType EventType, ring int, payload PreparedPayload, kp *crypto.KeyPair) (*Event, error) {

	if err := l.frozenErr("append"); err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	raw := payload.raw

	if err := l.frozenErr("append"); err != nil {
		return nil, err
	}
	if l.dirLock == nil {
		return nil, os.ErrClosed
	}
	if l.sealErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrSealRecoveryRequired, l.sealErr)
	}

	if err := l.verifyTailBeforeAppend(kp); err != nil {
		err = fmt.Errorf("%w: %w", ErrTailIntegrity, err)
		l.SetFrozen(err.Error())
		return nil, err
	}

	if _, _, err := payloadModelID(raw); err != nil {
		return nil, err
	}

	seq := l.lastSeq + 1

	prev := ""
	if seq > 1 {
		prev = l.lastHash
	}

	evt := Event{
		Seq:       seq,
		Prev:      prev,
		Timestamp: nowUTC(),
		Type:      eventType,
		Ring:      ring,
		Content:   crypto.ContentHash(raw),
		Payload:   raw,
	}

	sigB64, err := crypto.SignB64(kp, SignatureInputGold(crypto.SigAlg, kp.Fingerprint(), evt.EntryHash()))
	if err != nil {
		return nil, fmt.Errorf("signing failed: %w", err)
	}
	evt.Sig = sigB64

	line, err := evt.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("event marshal failed: %w", err)
	}

	if len(line) > MaxEventLineBytes {
		return nil, fmt.Errorf("%w: %s would serialize to %d bytes, over the %d-byte limit the reader can consume",
			ErrEventTooLarge, eventType, len(line), MaxEventLineBytes)
	}

	if err := l.frozenErr("append"); err != nil {
		return nil, err
	}

	if _, err := l.writer.Write(line); err != nil {
		return nil, l.uncertainAppend(fmt.Errorf("write failed: %w", err))
	}
	if err := l.writer.WriteByte('\n'); err != nil {
		return nil, l.uncertainAppend(fmt.Errorf("write newline failed: %w", err))
	}
	if err := l.writer.Flush(); err != nil {
		return nil, l.uncertainAppend(fmt.Errorf("flush failed: %w", err))
	}
	if l.beforeSync != nil {
		l.beforeSync()
	}

	if err := l.file.Sync(); err != nil {
		return nil, l.uncertainAppend(fmt.Errorf("fsync failed: %w", err))
	}

	l.lastSeq = seq
	l.lastHash = evt.EntryHash()

	return &evt, nil
}

func (l *Ledger) uncertainAppend(cause error) error {
	err := fmt.Errorf("%w: %w", ErrAppendUncertain, cause)
	l.SetFrozen(err.Error())
	return err
}

func (l *Ledger) LastSeq() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastSeq
}

func (l *Ledger) Path() string {
	return l.path
}

func (l *Ledger) LastHash() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lastHash
}

func (l *Ledger) Last() Boundary {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Boundary{Seq: l.lastSeq, Hash: l.lastHash}
}

func (l *Ledger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var retErr error
	if l.writer != nil {
		if err := l.writer.Flush(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("final flush: %w", err))
		}
	}
	if l.file != nil {
		if err := l.file.Sync(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("final fsync: %w", err))
		}
		if err := l.file.Close(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close ledger: %w", err))
		}
	}

	if l.dirLock != nil {
		if err := l.dirLock.Close(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("release the ledger directory lock: %w", err))
		}
		l.dirLock = nil
	}
	return retErr
}

const MaxEventLineBytes = 32 << 20

var ErrStop = errors.New("stop streaming")

func Stream(path string, fn func(*Event) error) error {
	return stream(path, nil, fn)
}

func stream(path string, tail io.Reader, fn func(*Event) error) error {
	return streamLines(path, tail, func(evt *Event, _ []byte, _ int) error { return fn(evt) })
}

func streamLines(path string, tail io.Reader, fn func(evt *Event, line []byte, at int) error) error {
	segs, err := listSegments(filepath.Dir(path))
	if err != nil {
		return err
	}
	stopped := false
	deliver := func(evt *Event, line []byte, at int) error {
		err := fn(evt, line, at)
		if errors.Is(err, ErrStop) {
			stopped = true
		}
		return err
	}
	for i := range segs {
		if err := streamSegment(&segs[i], deliver); err != nil {
			if stopped {
				return nil
			}
			return err
		}
	}
	if tail == nil {
		f, err := atomicfile.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		tail = f
	}
	var newest *segment
	if len(segs) > 0 {
		newest = &segs[len(segs)-1]
	}
	if err := streamTail(tail, path, newest, deliver); err != nil {
		if stopped {
			return nil
		}
		return err
	}
	return nil
}

func ReadAll(path string) ([]Event, error) {
	var events []Event
	if err := Stream(path, func(evt *Event) error {
		events = append(events, *evt)
		return nil
	}); err != nil {
		return nil, err
	}
	return events, nil
}

func decodeEvent(raw []byte) (Event, error) {

	var e Event
	if err := e.UnmarshalJSON(raw); err != nil {
		return Event{}, err
	}

	line, err := e.MarshalJSON()
	if err != nil {
		return Event{}, err
	}
	if !bytes.Equal(line, raw) {
		return Event{}, fmt.Errorf("%w: the line is not the canonical form of the record it holds (its members, their order, or the bytes between them)", ErrNotCanonical)
	}
	return e, nil
}

func VerifyChain(path string, pubKey []byte, heads HeadVerifier) (int, error) {
	return VerifyChainVisiting(path, pubKey, heads, nil)
}

type visitStopped struct{ err error }

func (v *visitStopped) Error() string { return v.err.Error() }
func (v *visitStopped) Unwrap() error { return v.err }

func VerifyChainVisiting(path string, pubKey []byte, heads HeadVerifier, visit func(*Event) error) (int, error) {
	return verifyChain(func(fn func(*Event) error) error { return Stream(path, fn) }, pubKey, heads, visit)
}

func verifyChain(source func(func(*Event) error) error, pubKey []byte, heads HeadVerifier, visit func(*Event) error) (int, error) {
	var expectedPrev string
	var expectedSeq uint64
	var proved, traversed Boundary

	var since recordsSince
	n := 0
	refuse := func(evt *Event, requirement, expected, observed string, err error) error {
		return &VerifyFailure{
			Requirement: requirement, Seq: evt.Seq, Container: evt.container,
			Expected: expected, Observed: observed,
			Proved: proved, Traversed: traversed, Err: err,
		}
	}
	err := source(func(evt *Event) error {
		expectedSeq++
		if evt.Seq != expectedSeq {

			err := fmt.Errorf("seq mismatch (got %d, want %d)", evt.Seq, expectedSeq)
			at := *evt
			at.Seq = expectedSeq
			return refuse(&at, "seq mismatch", fmt.Sprintf("record %d", expectedSeq), fmt.Sprintf("a record numbered %d", evt.Seq), err)
		}
		if evt.Prev != expectedPrev {
			err := fmt.Errorf("prev mismatch (got %q, want %q)", evt.Prev, expectedPrev)
			return refuse(evt, "prev mismatch — this record does not link to the record before it", expectedPrev, evt.Prev, err)
		}
		if observed := crypto.ContentHash(evt.Payload); observed != evt.Content {
			err := fmt.Errorf("content mismatch")
			return refuse(evt, "content mismatch — the payload is not the payload the entry names", evt.Content, observed, err)
		}

		sum := evt.entrySum()
		entryHash := hex.EncodeToString(sum[:])
		traversed = Boundary{Seq: evt.Seq, Hash: entryHash}
		if evt.sealed && heads == nil {
			return refuse(evt, ErrSealedWithoutWitness.Error(), "", "", ErrSealedWithoutWitness)
		}
		if evt.Sig != "" {
			if err := verifyEventSignature(evt, pubKey); err != nil {
				return refuse(evt, err.Error(), "", "", err)
			}
			proved = traversed
		} else if !evt.sealed {
			return refuse(evt, ErrUnsignedRecord.Error(), "", "", ErrUnsignedRecord)
		}
		if evt.Type == EventSystemWitnessed && heads != nil {
			attested, err := heads.VerifyHead(evt, since.hashAt)
			if err != nil {
				if !evt.sealed && errors.Is(err, ErrWitnessKeyUnknown) {

				} else {

					said := strings.TrimPrefix(err.Error(), fmt.Sprintf("record %d: ", evt.Seq))
					return refuse(evt, "witness head: "+said, "", "", err)
				}
			}
			since.forget(attested)
		}
		if visit != nil {
			if err := visit(evt); err != nil {
				return &visitStopped{err}
			}
		}
		if heads != nil {
			since.keep(evt.Seq, sum)
		}
		expectedPrev = entryHash
		n++
		return nil
	})
	if err != nil {
		var stopped *visitStopped
		if errors.As(err, &stopped) {
			return 0, stopped.err
		}
		var failure *VerifyFailure
		if errors.As(err, &failure) {
			return 0, failure
		}

		return 0, &VerifyFailure{
			Requirement: err.Error(), NextSeq: expectedSeq + 1,
			Proved: proved, Traversed: traversed, Err: err,
		}
	}
	return n, nil
}

type recordsSince struct {
	first uint64
	sums  [][32]byte
}

func (w *recordsSince) hashAt(seq uint64) (string, bool) {
	if seq < w.first || seq-w.first >= uint64(len(w.sums)) {
		return "", false
	}
	return hex.EncodeToString(w.sums[seq-w.first][:]), true
}

func (w *recordsSince) keep(seq uint64, sum [32]byte) {
	if len(w.sums) == 0 {
		w.first = seq
	}
	w.sums = append(w.sums, sum)
}

func (w *recordsSince) forget(through uint64) {
	if len(w.sums) == 0 || through < w.first {
		return
	}
	if k := through - w.first + 1; k < uint64(len(w.sums)) {
		w.sums = append(w.sums[:0], w.sums[k:]...)
		w.first = through + 1
		return
	}
	w.sums = w.sums[:0]
}

var (
	ErrModelIDOwned         = errors.New("model_id is substrate-owned")
	ErrLedgerInUse          = errors.New("ledger is already open by another process")
	ErrTailIntegrity        = errors.New("ledger tail integrity failure")
	ErrAppendUncertain      = errors.New("ledger append outcome uncertain")
	ErrEventTooLarge        = errors.New("ledger event exceeds the readable line limit")
	ErrNotCanonical         = errors.New("ledger record is not in its stored form")
	ErrUnsignedRecord       = errors.New("ledger record carries no proof")
	ErrFrozen               = errors.New("ledger frozen")
	ErrSealRecoveryRequired = errors.New("ledger seal recovery required before appending")
)

func payloadObject(payload []byte) (map[string]json.RawMessage, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(payload, &object); err != nil || object == nil {
		return nil, fmt.Errorf("payload must be a JSON object")
	}
	return object, nil
}

func payloadModelID(payload []byte) (string, bool, error) {
	object, err := payloadObject(payload)
	if err != nil {
		return "", false, err
	}
	raw, ok := object["model_id"]
	if !ok {
		return "", false, nil
	}
	var modelID string
	if err := json.Unmarshal(raw, &modelID); err != nil {
		return "", true, fmt.Errorf("payload model_id is not a string: %w", err)
	}
	return modelID, true, nil
}

func stampModelID(payload []byte, modelID string) ([]byte, error) {
	object, err := payloadObject(payload)
	if err != nil {
		return nil, err
	}
	if _, supplied := object["model_id"]; supplied {
		return nil, fmt.Errorf("%w; the runtime stamps it", ErrModelIDOwned)
	}
	if modelID == "" {
		return payload, nil
	}
	stamp, err := json.Marshal(modelID)
	if err != nil {
		return nil, fmt.Errorf("encode model_id: %w", err)
	}
	object["model_id"] = stamp

	return json.Marshal(object)
}
