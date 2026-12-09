package witness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"path/filepath"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

type ReceiptReader interface {
	LastWitnessReceipt() (int64, []byte, error)
}

type EventMinter interface {
	MintWitnessed(receipt WitnessReceipt, witnessKeyID string) (*ledger.Event, error)
}

type LedgerSource interface {
	LastSeq() uint64
	Last() ledger.Boundary
	Path() string
}

type Anchorer struct {
	client             *Client
	ledger             LedgerSource
	key                IdentityKey
	envelopes          EnvelopeStore
	receipts           ReceiptReader
	minter             EventMinter
	platformPubkeyPath string
	sealer             Sealer
	pause              AppendPause
	intervalEvents     int
	floorLogged        bool

	mu              sync.Mutex
	lastAnchoredSeq uint64
	lastReceipt     *WitnessReceipt

	conflict *ConflictError

	onConflict func(*ConflictError)

	onUnrecognised   func(*ConflictError)
	toldUnrecognised map[ReplyKind]bool

	files FileGuard

	onKeyKept   func(error)
	toldKeyKept bool

	onParked   func(error)
	toldParked bool

	gate ProducerGate

	ProduceStep    func(step string)
	allowance      func() (int64, error)
	onProducerHeld func(string)
	producerHeld   string

	askOnly bool

	standing *ConflictError

	onStanding func(ce *ConflictError, why string)
	onAdopted  func(registeredID string)

	restore    *RestoredAsk
	restoreAsk bool
}

type RestoredAsk struct {
	Seq  uint64
	Hash string

	Answered func()

	Asked bool
}

func (a *Anchorer) AskAboutRestore(r RestoredAsk) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.restore, a.restoreAsk = &r, !r.Asked
}

func (a *Anchorer) RestoreAskUnanswered() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.restoreAsk
}

func (a *Anchorer) restoreConfirmed(ordinal int64) {
	a.mu.Lock()
	r := a.restore
	if r == nil || ordinal < int64(r.Seq) {
		a.mu.Unlock()
		return
	}
	a.restore, a.restoreAsk = nil, false
	a.mu.Unlock()
	logsink.Info("witness.decision", "the witness answered for the restored record through %d: the restore is confirmed", r.Seq)
	if r.Answered != nil {
		r.Answered()
	}
}

type Sealer interface {
	Seal(head uint64) error
}

type AppendPause interface {
	PauseAppends() (release func())
}

func (a *Anchorer) SetAppendPause(p AppendPause) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pause = p
}

func (a *Anchorer) SetFileGuard(g FileGuard) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.files = g
}

func (a *Anchorer) guard() FileGuard {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.files
}

func (a *Anchorer) SetOnWitnessKeyKept(fn func(error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onKeyKept = fn
}

func (a *Anchorer) SetOnWitnessParked(fn func(error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onParked = fn
}

func (a *Anchorer) parked(dir string) error {
	err := WitnessBarrier(dir)
	if err == nil {
		return nil
	}
	a.mu.Lock()
	again := a.toldParked
	a.toldParked = true
	fn := a.onParked
	a.mu.Unlock()
	logsink.Warn("witness.refusal", "witness work is parked — no bookmark, no mint, nothing retired or rewritten beside the ledger — until a version that can carry out the operation beside the ledger does; the identity runs: %v", err)
	if !again && fn != nil {
		fn(err)
	}
	return err
}

func (a *Anchorer) SetOnStandingRefusal(fn func(ce *ConflictError, why string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onStanding = fn
}

func (a *Anchorer) SetOnEnrolmentAdopted(fn func(registeredID string)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onAdopted = fn
}

func (a *Anchorer) StandingRefusal() *ConflictError {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.standing
}

func (a *Anchorer) stand(ce *ConflictError, why string) {
	a.mu.Lock()
	already := a.standing != nil
	if !already {
		a.standing = ce
	}
	fn := a.onStanding
	a.mu.Unlock()
	if already {
		return
	}
	logsink.Error("witness.refusal", "the witness's refusal stands — no pass of this run asks the witness again, nothing is latched, and the identity runs: %s: %v", why, ce)
	if fn != nil {
		fn(ce, why)
	}
}

func (a *Anchorer) SetSealer(s Sealer) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sealer = s
}

func NewAnchorer(client *Client, lg LedgerSource, key IdentityKey, envelopes EnvelopeStore, receipts ReceiptReader, minter EventMinter, intervalEvents int, platformPubkeyPath string) *Anchorer {
	if intervalEvents == 0 {

		intervalEvents = 100
	}
	a := &Anchorer{
		client:             client,
		ledger:             lg,
		key:                key,
		envelopes:          envelopes,
		receipts:           receipts,
		minter:             minter,
		intervalEvents:     intervalEvents,
		platformPubkeyPath: platformPubkeyPath,
		files:              Unguarded{},
	}
	if receipts != nil {
		if seq, js, err := receipts.LastWitnessReceipt(); err == nil && seq > 0 {
			a.lastAnchoredSeq = uint64(seq)
			var r WitnessReceipt
			if json.Unmarshal(js, &r) == nil {
				a.lastReceipt = &r
			}
		}
	}
	return a
}

func (a *Anchorer) UnanchoredCount() uint64 {
	current := a.ledger.LastSeq()
	a.mu.Lock()
	anchored := a.lastAnchoredSeq
	a.mu.Unlock()
	if current < anchored {
		return 0
	}
	return current - anchored
}

func (a *Anchorer) LastAnchoredSeq() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastAnchoredSeq
}

func (a *Anchorer) SetOnIntegrityConflict(fn func(*ConflictError)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onConflict = fn
}

func (a *Anchorer) SetOnUnrecognisedConflict(fn func(*ConflictError)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.onUnrecognised = fn
}

func (a *Anchorer) refuseUnrecognised(ce *ConflictError) {
	kind := ce.Kind()
	a.mu.Lock()
	again := a.toldUnrecognised[kind]
	if a.toldUnrecognised == nil {
		a.toldUnrecognised = map[ReplyKind]bool{}
	}
	a.toldUnrecognised[kind] = true
	fn := a.onUnrecognised
	a.mu.Unlock()
	if again {
		return
	}
	logsink.Warn("witness.refusal", "the witness's address answered this bookmark with a 409 this program does not recognise — NOT taken as evidence against the record (nothing in it is signed); this pass is skipped, nothing is latched, and the next pass asks again; another reply of this kind (%s) is not told again until the witness answers: %v", ce.Kind(), ce)
	if fn != nil {
		fn(ce)
	}
}

func (a *Anchorer) tellKeyKept(err error) {
	a.mu.Lock()
	again := a.toldKeyKept
	a.toldKeyKept = true
	fn := a.onKeyKept
	a.mu.Unlock()
	if !again && fn != nil {
		fn(err)
	}
}

func (a *Anchorer) IntegrityConflict() *ConflictError {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.conflict
}

func (a *Anchorer) recordIntegrityConflict(ce *ConflictError) {
	a.mu.Lock()
	already := a.conflict != nil
	if !already {
		a.conflict = ce
	}
	fn := a.onConflict
	a.mu.Unlock()
	if already {
		return
	}
	if ce.WitnessSide {
		logsink.Error("witness.refusal", "THE WITNESS'S ROW DOES NOT CONTINUE THIS RECORD — no head is minted and anchoring is off until the witness's side is put right; the record is intact and the identity runs: %v", ce)
	} else {
		logsink.Error("witness.refusal", "INTEGRITY CONFLICT (ROLLBACK/FORK) — anchoring latched off until operator review: %v", ce)

		dir := filepath.Dir(a.ledger.Path())
		kept := keptConflictOf(a.client.baseURL, ce, a.ledger.LastSeq(), time.Now())
		if err := a.guard().WitnessFiles(func() error { return keepConflict(dir, kept) }); err != nil {
			logsink.Error("witness.error", "the witness's answer could NOT be kept beside the ledger — a restart will not find it, and runs until the next anchor pass meets it again: %v", err)
		}
	}
	if fn != nil {
		fn(ce)
	}
}

func (a *Anchorer) witnessSideOnly(dir string, last *WitnessReceipt, r WitnessReceipt) bool {
	p, hp := r.PreviousWitnessedLedgerOrdinal, r.PreviousWitnessedLedgerHash
	switch {
	case p == -1 && hp == ZeroLedgerHash:

	case p < 0:
		return false
	case last != nil && p == last.LedgerOrdinal && hp != last.LedgerHash:
		return false
	default:
		hash, err := entryHashAt(a.ledger.Path(), uint64(p))
		if err != nil || hash != hp {
			return false
		}
	}
	heads, err := a.headRule(dir, nil)
	if err != nil {
		return false
	}
	heads.prevOrdinal, heads.prevHash = p, hp
	if last != nil {
		heads.identityID = last.IdentityID
	}
	return a.standsUnder(heads, r, nil) == nil
}

func (a *Anchorer) CheckAndAnchor() error {
	return a.AnchorPass(context.Background(), nil)
}

type anchorGateState struct {
	askOnly    bool
	restore    *RestoredAsk
	restoreAsk bool
	ledgerDir  string
}

type anchorCadenceState struct {
	st     *WitnessStatus
	resend *pendingRequest
	last   *WitnessReceipt
	asking bool
}

type anchorPrepared struct {
	witnessKey        *PublicKeyEnvelope
	manifestVerified  bool
	canonicalEnvelope []byte
	env               *PublicKeyEnvelope
	identityID        string
	heads             *HeadVerifier
	produceNow        bool
}

func (a *Anchorer) AnchorPass(ctx context.Context, st *WitnessStatus) error {
	gate, done, err := a.anchorGates(ctx, st)
	if done {
		return err
	}

	if err := a.SettlePending(); err != nil {
		if errors.Is(err, ErrPendingReceiptRefused) {
			logsink.Error("witness.refusal", "anchoring refused: %v", err)
		} else {
			logsink.Error("witness.error", "anchoring refused until the receipt pending beside the ledger is settled: %v", err)
		}
		return err
	}

	cad, done, err := a.anchorCadence(st, gate)
	if done {
		return err
	}
	prep, err := a.anchorPrepare(ctx, gate, cad)
	if err != nil {
		return err
	}

	release := func() {}
	a.mu.Lock()
	if a.pause != nil {
		release = a.pause.PauseAppends()
	}
	a.mu.Unlock()
	defer release()

	req, result, done, err := a.anchorSendBookmark(gate, cad, prep, release)
	if done {
		return err
	}
	if done, err := a.anchorVerifyReceipt(gate, cad, prep, req, result); done {
		return err
	}
	if err := a.anchorStandUnderRule(gate, cad, prep, result); err != nil {
		return err
	}
	if gate.askOnly {
		return a.anchorKeepAsked(gate.ledgerDir, result)
	}
	return a.anchorMintAndSeal(gate, prep, result, release)
}

func (a *Anchorer) anchorGates(ctx context.Context, st *WitnessStatus) (anchorGateState, bool, error) {

	a.mu.Lock()
	latched, askOnly := a.conflict, a.askOnly
	restore, restoreAsk := a.restore, a.restoreAsk && !a.askOnly
	a.mu.Unlock()
	if latched != nil {
		if latched.WitnessSide {
			logsink.Warn("witness.refusal", "anchoring remains off: the witness's row does not continue this record, and that is put right on the witness's side: %v", latched)
		} else {
			logsink.Warn("witness.refusal", "anchoring remains latched off by an unresolved ROLLBACK/FORK conflict: %v", latched)
		}
		return anchorGateState{}, true, fmt.Errorf("anchoring latched off: %w", latched)
	}
	if standing := a.StandingRefusal(); standing != nil {
		logsink.Warn("witness.refusal", "anchoring is off for this run: the witness's refusal stands and asking again would be refused again: %v", standing)
		return anchorGateState{}, true, fmt.Errorf("anchoring off for this run: %w", standing)
	}

	ledgerDir := filepath.Dir(a.ledger.Path())

	if op, err := a.ownOperation(ledgerDir); err == nil && op != nil {
		return anchorGateState{}, true, a.carryOperation(ctx, ledgerDir, op, askOnly, st)
	}
	if err := a.parked(ledgerDir); err != nil {
		return anchorGateState{}, true, err
	}
	return anchorGateState{
		askOnly:    askOnly,
		restore:    restore,
		restoreAsk: restoreAsk,
		ledgerDir:  ledgerDir,
	}, false, nil
}

func (a *Anchorer) anchorCadence(st *WitnessStatus, gate anchorGateState) (anchorCadenceState, bool, error) {

	resend := a.requestToSendAgain(gate.ledgerDir)

	current := a.ledger.LastSeq()
	st, needed, statusErr := a.statusAndCadence(st)

	a.mu.Lock()
	anchored, last := a.lastAnchoredSeq, a.lastReceipt
	a.mu.Unlock()

	asking := restoreAsking(resend, gate.restore, gate.restoreAsk)
	if resend == nil && !gate.askOnly && !asking && (current == 0 || int64(current-anchored) < needed) {
		return anchorCadenceState{}, true, nil
	}

	if hold := statusHold(statusErr, st, a.isProducer()); hold != "" {
		a.tellProducer(hold)
		return anchorCadenceState{}, true, fmt.Errorf("anchoring held this pass: %s", hold)
	}
	return anchorCadenceState{
		st:     st,
		resend: resend,
		last:   last,
		asking: asking,
	}, false, nil
}

func (a *Anchorer) anchorPrepare(ctx context.Context, gate anchorGateState, cad anchorCadenceState) (anchorPrepared, error) {

	witnessKey, manifestVerified, err := a.verifiedWitnessKey(gate.ledgerDir)
	if err != nil {
		return anchorPrepared{}, err
	}

	canonicalEnvelope, env, err := EnsureIdentityEnvelopeUnder(a.guard(), a.key, a.envelopes, gate.ledgerDir)
	if err != nil {
		return anchorPrepared{}, fmt.Errorf("identity envelope: %w", err)
	}
	identityID, err := DeriveIdentityID(canonicalEnvelope, env)
	if err != nil {
		return anchorPrepared{}, fmt.Errorf("identity id: %w", err)
	}

	if cad.last != nil && cad.last.IdentityID != "" && cad.last.IdentityID != identityID {
		logsink.Error("witness.refusal", "anchoring refused: the record's last receipt names %s, the envelope names %s", cad.last.IdentityID, identityID)
		return anchorPrepared{}, fmt.Errorf("%w: the record's last receipt names %s, the envelope names %s", ErrNotTheRecordedIdentity, cad.last.IdentityID, identityID)
	}

	var heads *HeadVerifier
	if a.minter != nil || gate.askOnly {
		heads, err = a.headRule(gate.ledgerDir, cad.last)
		if err != nil {
			logsink.Error("witness.refusal", "the rule the next boot holds a head to did not load — anchoring refused this pass, the witness was not asked: %v", err)
			return anchorPrepared{}, fmt.Errorf("head rule beside the ledger: %w", err)
		}
	}

	produceNow := false
	if cad.resend == nil && !cad.asking {
		cause := a.producerCause(ctx, cad.st, manifestVerified, cad.last, gate.askOnly)
		a.tellProducer(cause)
		produceNow = cause == ""
	}

	if err := ctx.Err(); err != nil {
		return anchorPrepared{}, fmt.Errorf("anchor pass ended before its bookmark: %w", err)
	}
	return anchorPrepared{
		witnessKey:        witnessKey,
		manifestVerified:  manifestVerified,
		canonicalEnvelope: canonicalEnvelope,
		env:               env,
		identityID:        identityID,
		heads:             heads,
		produceNow:        produceNow,
	}, nil
}

func (a *Anchorer) anchorSendBookmark(gate anchorGateState, cad anchorCadenceState, prep anchorPrepared, release func()) (WitnessRequest, *BookmarkResult, bool, error) {
	if err := a.parked(gate.ledgerDir); err != nil {
		return WitnessRequest{}, nil, true, err
	}
	if cad.resend != nil && cad.resend.IdentityID != prep.identityID {

		logsink.Error("witness.refusal", "the bookmark kept beside the ledger names %s and the envelope names %s: it is not sent again", cad.resend.IdentityID, prep.identityID)
		a.retireRequest(gate.ledgerDir)
		return WitnessRequest{}, nil, true, fmt.Errorf("%w: the bookmark kept beside the ledger names %s, the envelope names %s", ErrNotTheRecordedIdentity, cad.resend.IdentityID, prep.identityID)
	}
	if prep.produceNow {
		return WitnessRequest{}, nil, true, a.produce(gate.ledgerDir, prep.identityID, prep.canonicalEnvelope, prep.env, prep.witnessKey, cad.last, prep.heads, cad.st, prep.manifestVerified, release)
	}
	var req WitnessRequest
	var err error
	if cad.resend != nil {
		req = cad.resend.Request
		logsink.Info("witness.decision", "sending again the bookmark for record %d, kept beside the ledger since %s: its answer was never kept here", req.LedgerOrdinal, cad.resend.WrittenAt)
	} else {
		req, err = a.bookmarkFor(prep.identityID, prep.canonicalEnvelope, prep.env, cad.asking, gate.restore)
		if err != nil {
			return WitnessRequest{}, nil, true, err
		}

		now := time.Now()
		if werr := a.guard().WitnessFiles(func() error { return writePendingRequest(gate.ledgerDir, req, now) }); werr != nil {
			logsink.Warn("witness.error", "the bookmark for record %d could not be kept beside the ledger before it left (%v): if its answer is lost, the next pass cannot send it again", req.LedgerOrdinal, werr)
		}
	}

	result, err := a.client.Bookmark(req)
	if err != nil {
		return req, nil, true, a.anchorBookmarkRefused(gate, cad, prep, err, release)
	}
	return req, result, false, nil
}

func (a *Anchorer) anchorBookmarkRefused(gate anchorGateState, cad anchorCadenceState, prep anchorPrepared, err error, release func()) error {

	var ce *ConflictError
	if !errors.As(err, &ce) {
		return fmt.Errorf("anchor failed (non-blocking): %w", err)
	}
	if cad.asking {
		a.restoreAskPaced()
	}
	if ce.IsCadence() {

		logsink.Info("witness.decision", "anchor paced off by server cadence (not an integrity signal): %v", ce)

		a.retireRequest(gate.ledgerDir)
		return fmt.Errorf("anchor refused by cadence gate: %w", ce)
	}
	if ce.IsContextRequired() {

		a.retireRequest(gate.ledgerDir)
		a.stand(ce, "the witness enrols a new identity only from a request that carries a context, which this version does not send")
		return fmt.Errorf("anchor refused: the witness requires a context this version does not send: %w", ce)
	}
	if ce.IsKeyAlreadyEnrolled() {

		a.retireRequest(gate.ledgerDir)
		if gate.askOnly {

			a.stand(ce, "the witness holds this identity's signing key under another enrolment; asked while the start is held, nothing is adopted")
			return fmt.Errorf("anchor refused while held: the witness holds this identity's key under another enrolment: %w", ce)
		}
		return a.adoptRegistered(gate.ledgerDir, ce, prep.witnessKey, cad.last, prep.heads, release, false)
	}
	if ce.IsEvidenceRefusal() {

		a.retireRequest(gate.ledgerDir)
		return a.classifyEvidenceRefusal(ce, prep.identityID, prep.witnessKey)
	}
	if ce.IsContextParked() {

		a.retireRequest(gate.ledgerDir)
		a.stand(ce, "the witness refused with "+ce.Code+", which only a context-producing version acts on")
		return fmt.Errorf("anchor refused (%s), which this version does not act on; nothing latched: %w", ce.Code, ce)
	}
	if ce.Unrecognised() {

		a.refuseUnrecognised(ce)
		return fmt.Errorf("anchor refused by a 409 this program does not recognise (not an integrity signal; nothing latched): %w", ce)
	}

	a.retireRequest(gate.ledgerDir)
	a.recordIntegrityConflict(ce)
	return fmt.Errorf("witness integrity conflict: %w", ce)
}

func (a *Anchorer) anchorVerifyReceipt(gate anchorGateState, cad anchorCadenceState, prep anchorPrepared, req WitnessRequest, result *BookmarkResult) (bool, error) {
	if err := VerifyReceipt(result.Receipt, req, prep.witnessKey); err != nil {

		if cad.resend != nil {
			a.retireRequest(gate.ledgerDir)
			logsink.Error("witness.refusal", "the receipt for the bookmark sent again (record %d) FAILED verification — discarded, not persisted, anchor point not advanced; the bookmark is no longer kept, and the next pass bookmarks the record's end: %v", req.LedgerOrdinal, err)
		} else {
			logsink.Error("witness.refusal", "receipt FAILED verification — discarded, not persisted, anchor point not advanced: %v", err)
		}
		return true, fmt.Errorf("receipt verification: %w", err)
	}
	if a.restoreAlreadyCurrent(cad.asking, cad.last, result.Receipt, gate.ledgerDir) {
		return true, nil
	}
	return false, nil
}

func (a *Anchorer) anchorStandUnderRule(gate anchorGateState, cad anchorCadenceState, prep anchorPrepared, result *BookmarkResult) error {

	if prep.heads == nil && cad.last != nil && !result.First {
		if result.Receipt.PreviousWitnessedLedgerOrdinal != cad.last.LedgerOrdinal ||
			result.Receipt.PreviousWitnessedLedgerHash != cad.last.LedgerHash {
			ce := &ConflictError{Local: true, Message: fmt.Sprintf(
				"witness state fork: receipt chains (%d,%s...) but local last receipt is (%d,%s...) — refusing to anchor over the divergence",
				result.Receipt.PreviousWitnessedLedgerOrdinal, result.Receipt.PreviousWitnessedLedgerHash[:20],
				cad.last.LedgerOrdinal, cad.last.LedgerHash[:20])}
			a.retireRequest(gate.ledgerDir)
			a.recordIntegrityConflict(ce)
			return ce
		}
	}

	if prep.heads != nil {
		if err := a.standsUnder(prep.heads, result.Receipt, nil); err != nil {
			var no *cannotStand
			if errors.As(err, &no) {

				ce := &ConflictError{Local: true}
				if a.witnessSideOnly(gate.ledgerDir, cad.last, result.Receipt) {
					ce.WitnessSide = true
					ce.Message = fmt.Sprintf(
						"the witness's row for this identity does not continue this record: the receipt for record %d (first=%v) cannot stand as its next head: %v — nothing in the answer contradicts the record, which stands; no head is minted",
						result.Receipt.LedgerOrdinal, result.First, err)
				} else {
					ce.Message = fmt.Sprintf(
						"witness state fork: the receipt for record %d (first=%v) cannot stand as the record's next head: %v — refusing to anchor over the divergence",
						result.Receipt.LedgerOrdinal, result.First, err)
				}
				a.retireRequest(gate.ledgerDir)
				a.recordIntegrityConflict(ce)
				return ce
			}

			kept := "kept beside the ledger; the next pass settles it first"
			if werr := a.keepReceipt(gate.ledgerDir, result.Receipt); werr != nil {
				kept = fmt.Sprintf("NOT kept beside the ledger: %v", werr)
			}
			logsink.Error("witness.error", "the receipt for record %d could not be held to the head rule and is not minted (%s): %v", result.Receipt.LedgerOrdinal, kept, err)
			return fmt.Errorf("receipt for record %d not minted (%s): %w", result.Receipt.LedgerOrdinal, kept, err)
		}
	}
	return nil
}

func (a *Anchorer) anchorKeepAsked(ledgerDir string, result *BookmarkResult) error {

	if err := a.keepReceipt(ledgerDir, result.Receipt); err != nil {
		return fmt.Errorf("the witness's receipt for record %d could not be kept beside the ledger, and a receipt the record never carries forks the next pass: %w", result.Receipt.LedgerOrdinal, err)
	}
	logsink.Info("witness.decision", "asked again while held, the witness answered record %d with a receipt that stands as the record's next head (first=%v): kept beside the ledger for the running identity to mint", result.Receipt.LedgerOrdinal, result.First)
	return nil
}

func (a *Anchorer) anchorMintAndSeal(gate anchorGateState, prep anchorPrepared, result *BookmarkResult, release func()) error {

	if a.minter != nil {

		kept := "kept beside the ledger; the next pass settles it first"
		if err := a.keepReceipt(gate.ledgerDir, result.Receipt); err != nil {
			kept = "NOT kept beside the ledger"
			logsink.Error("witness.error", "the receipt for record %d could not be kept beside the ledger before its mint — minting it anyway: %v", result.Receipt.LedgerOrdinal, err)
		}
		head, err := a.minter.MintWitnessed(result.Receipt, prep.witnessKey.KeyID)
		release()
		if err != nil {
			logsink.Error("witness.error", "system.witnessed mint failed — receipt verified but NOT in the chain (%s), anchor point not advanced: %v", kept, err)
			return fmt.Errorf("mint system.witnessed: %w", err)
		}
		if err := a.retireReceipt(gate.ledgerDir, result.Receipt); err != nil {
			logsink.Warn("witness.error", "the receipt for record %d is in the record and its copy beside the ledger could not be retired — the next pass retires it: %v", result.Receipt.LedgerOrdinal, err)
		}

		if a.sealer != nil && prep.manifestVerified && head != nil {
			if !onTime(head, result.Receipt) {
				logsink.Info("witness.decision", "head %d attests record %d: records landed while the witness answered, so it is late — in the record, and the next head on time seals over it", head.Seq, result.Receipt.LedgerOrdinal)
			} else if err := a.sealer.Seal(head.Seq); err != nil {
				logsink.Warn("witness.error", "sealing through record %d failed — ledger containers retained: %v", head.Seq, err)
			}
		}
	}
	a.anchored(result.Receipt)
	a.retireRequest(gate.ledgerDir)
	a.restoreConfirmedByMint(result.Receipt)
	logsink.Info("witness.end", "anchored at seq %d (first=%v, witnessed %s) — receipt in ledger",
		result.Receipt.LedgerOrdinal, result.First, result.Receipt.WitnessedAt)
	return nil
}

func (a *Anchorer) statusAndCadence(st *WitnessStatus) (*WitnessStatus, int64, error) {
	needed := int64(a.intervalEvents)
	var statusErr error
	if st == nil {
		var asked *WitnessStatus
		if asked, statusErr = a.client.Status(); statusErr == nil {
			st = asked
		}
	}
	if st != nil && st.MinPeriodicCadence > needed {

		a.mu.Lock()
		if !a.floorLogged {
			a.floorLogged = true
			logsink.Info("witness.decision", "server minimum periodic cadence %d events overrides configured interval %d — anchors follow the floor", st.MinPeriodicCadence, needed)
		}
		a.mu.Unlock()
		needed = st.MinPeriodicCadence
	}
	return st, needed, statusErr
}

func onTime(head *ledger.Event, r WitnessReceipt) bool {
	return r.LedgerOrdinal >= 0 && head.Seq == uint64(r.LedgerOrdinal)+1 && head.Prev == r.LedgerHash
}

func (a *Anchorer) anchored(r WitnessReceipt) {
	a.mu.Lock()
	a.lastAnchoredSeq = uint64(r.LedgerOrdinal)
	a.lastReceipt = &r
	a.toldUnrecognised = nil
	a.toldKeyKept = false
	a.mu.Unlock()
	tail := LocalTail{
		LedgerOrdinal: r.LedgerOrdinal,

		LedgerHash:            r.LedgerHash,
		WitnessedAt:           r.WitnessedAt,
		WitnessKeyFingerprint: r.WitnessSignature.PublicKeyFingerprint,
	}
	if err := a.guard().WitnessFiles(func() error { return writeLocalTail(filepath.Dir(a.ledger.Path()), tail) }); err != nil {
		logsink.Warn("witness.error", "witness-tail.json write failed (boot truncation check will lag one anchor): %v", err)
	}
}

func (a *Anchorer) verifiedWitnessKey(ledgerDir string) (*PublicKeyEnvelope, bool, error) {
	witnessKey, err := a.client.FetchWitnessKey()
	if err != nil {
		return nil, false, fmt.Errorf("witness key: %w", err)
	}

	manifestVerified := false
	if a.platformPubkeyPath != "" || a.client.HasGenesisURL() {
		manifestRaw, err := a.client.VerifyManifest(witnessKey, a.platformPubkeyPath)
		if err != nil {
			logsink.Error("witness.refusal", "manifest verification failed — anchoring refused this pass: %v", err)
			return nil, false, fmt.Errorf("witness manifest: %w", err)
		}

		keyCanonical, err := canonicalEnvelopeBytes(witnessKey)
		if err != nil {
			return nil, false, fmt.Errorf("witness key: %w", err)
		}
		platform, err := LoadPlatformEnvelope(a.platformPubkeyPath)
		if err != nil {
			return nil, false, fmt.Errorf("witness manifest: %w", err)
		}
		if err := a.parked(ledgerDir); err != nil {
			return nil, false, err
		}
		if err := a.guard().WitnessFiles(func() error {
			return persistWitnessKey(filepath.Dir(a.ledger.Path()), witnessKey.KeyID, manifestRaw, keyCanonical, platform)
		}); err != nil {
			if errors.Is(err, ErrWitnessKeyKept) {

				logsink.Error("witness.refusal", "the witness key kept beside the ledger was not replaced by the manifest the witness serves — anchoring refused this pass, the kept file stands: %v", err)
				a.tellKeyKept(err)
				return nil, false, fmt.Errorf("persist witness key: %w", err)
			}
			logsink.Warn("witness.error", "could not persist the verified witness key beside the ledger — anchoring refused this pass: %v", err)
			return nil, false, fmt.Errorf("persist witness key: %w", err)
		}
		manifestVerified = true
	} else {

		logsink.Warn("witness.refusal", "NO platform key source — witness key is SELF-vouched (no manifest verification possible)")
	}

	return witnessKey, manifestVerified, nil
}

func (a *Anchorer) buildRequest(identityID string, canonicalEnvelope []byte, env *PublicKeyEnvelope, context json.RawMessage) (WitnessRequest, error) {
	last := a.ledger.Last()
	if last.Seq == 0 {
		return WitnessRequest{}, fmt.Errorf("ledger is empty — nothing to anchor")
	}
	return a.buildRequestAt(identityID, canonicalEnvelope, env, last.Seq, last.Hash, context)
}

func (a *Anchorer) buildRequestAt(identityID string, canonicalEnvelope []byte, env *PublicKeyEnvelope, seq uint64, hash string, context json.RawMessage) (WitnessRequest, error) {
	if seq == 0 || hash == "" {
		return WitnessRequest{}, fmt.Errorf("no record entry to name")
	}
	req := WitnessRequest{
		IdentityID:        identityID,
		IdentityPublicKey: canonicalEnvelope,
		LedgerOrdinal:     int64(seq),
		LedgerHash:        hash,
		Context:           context,
	}
	sig, err := SignRequest(a.key, env, req, canonicalEnvelope)
	if err != nil {
		return WitnessRequest{}, err
	}
	req.IdentitySignature = sig
	return req, nil
}

func restoreAsking(resend *pendingRequest, restore *RestoredAsk, pending bool) bool {
	if !pending || restore == nil {
		return false
	}
	return resend == nil || (resend.Request.LedgerOrdinal == int64(restore.Seq) && resend.Request.LedgerHash == restore.Hash)
}

func (a *Anchorer) bookmarkFor(identityID string, canonicalEnvelope []byte, env *PublicKeyEnvelope, asking bool, restore *RestoredAsk) (WitnessRequest, error) {
	if asking {
		return a.buildRequestAt(identityID, canonicalEnvelope, env, restore.Seq, restore.Hash, nil)
	}
	return a.buildRequest(identityID, canonicalEnvelope, env, nil)
}

func (a *Anchorer) restoreAskPaced() {
	a.mu.Lock()
	a.restoreAsk = false
	a.mu.Unlock()
}

func (a *Anchorer) restoreAlreadyCurrent(asking bool, last *WitnessReceipt, r WitnessReceipt, ledgerDir string) bool {
	if !asking || last == nil || r.LedgerOrdinal != last.LedgerOrdinal || r.LedgerHash != last.LedgerHash {
		return false
	}
	a.retireRequest(ledgerDir)
	a.restoreConfirmed(r.LedgerOrdinal)
	return true
}

func (a *Anchorer) restoreConfirmedByMint(r WitnessReceipt) {
	if a.minter != nil {
		a.restoreConfirmed(r.LedgerOrdinal)
	}
}

func (a *Anchorer) CarryWitnessSide(ce *ConflictError) {
	if ce == nil || !ce.WitnessSide {
		return
	}
	a.recordIntegrityConflict(ce)
}

func PendingReceiptOrdinal(ledgerDir string) (int64, bool, error) {
	p, err := readPendingReceipt(ledgerDir)
	if err != nil || p == nil {
		return 0, false, err
	}
	return p.Receipt.LedgerOrdinal, true, nil
}
