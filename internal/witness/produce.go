package witness

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type ProducerGate interface {
	Admit(ctx context.Context) error
	Open() error
}

type ContextMinter interface {
	MintWitnessedWithContext(receipt WitnessReceipt, witnessKeyID string, context json.RawMessage) (*ledger.Event, error)
}

const (
	DefaultRequestBytesMax = 131072
	MinRequestBytesMax     = 65536
	MaxRequestBytesMax     = 1048576
)

var ErrProducerHeld = errors.New("a context head is not minted while the producer gate is closed; its receipt is kept")

var ErrRequestTooLarge = errors.New("the context request is larger than the witness reads or this identity allows")

func (a *Anchorer) SetProducerGate(g ProducerGate) {
	a.mu.Lock()
	a.gate = g
	a.mu.Unlock()
}

func (a *Anchorer) SetRequestAllowance(fn func() (int64, error)) {
	a.mu.Lock()
	a.allowance = fn
	a.mu.Unlock()
}

func (a *Anchorer) SetOnProducerHeld(fn func(cause string)) {
	a.mu.Lock()
	a.onProducerHeld = fn
	a.mu.Unlock()
}

func (a *Anchorer) ProducerHeld() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.producerHeld
}

func (a *Anchorer) producerCause(ctx context.Context, st *WitnessStatus, manifestVerified bool, last *WitnessReceipt, askOnly bool) string {
	a.mu.Lock()
	gate := a.gate
	a.mu.Unlock()
	const legacy = "asked in the older form, without a context: "
	if _, ok := a.minter.(ContextMinter); !ok {
		return legacy + "this program's minter records no context"
	}
	switch {
	case gate == nil:
		return legacy + "this program has no producer gate"
	case askOnly:
		return legacy + "the start is held, and a held start asks in the older form"
	case !manifestVerified:
		return legacy + "the witness key is self-vouched: no platform key source is configured"
	}
	if err := gate.Admit(ctx); err != nil {
		return legacy + err.Error()
	}
	if err := gate.Open(); err != nil {
		return legacy + err.Error()
	}
	return ""
}

func statusHold(statusErr error, st *WitnessStatus, producer bool) string {
	if statusErr != nil {
		return "not asked: the witness's status could not be read (" + statusErr.Error() + ")"
	}
	if !producer {
		return ""
	}
	if !st.Speaks(FeatureContextV1) {
		return "not asked: the witness does not say it reads a request's context"
	}
	if _, ok := st.RequestLimit(); !ok {
		return "not asked: the witness says no request limit this side can use"
	}
	return ""
}

func (a *Anchorer) isProducer() bool {
	a.mu.Lock()
	gate := a.gate
	a.mu.Unlock()
	_, ok := a.minter.(ContextMinter)
	return gate != nil && ok
}

func (a *Anchorer) tellProducer(cause string) {
	a.mu.Lock()
	changed := a.producerHeld != cause
	a.producerHeld = cause
	fn := a.onProducerHeld
	a.mu.Unlock()
	if !changed {
		return
	}
	if cause == "" {
		logsink.Info("witness.decision", "the anchor asks with a context from this pass on")
	} else {
		logsink.Warn("witness.decision", "the anchor's form: %s", cause)
	}
	if fn != nil {
		fn(cause)
	}
}

func (a *Anchorer) requestAllowance() (int64, error) {
	a.mu.Lock()
	fn := a.allowance
	a.mu.Unlock()
	if fn == nil {
		return DefaultRequestBytesMax, nil
	}
	return fn()
}

func (a *Anchorer) ownOperation(dir string) (*Operation, error) {
	op, err := readOperationFile(dir)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %v", ErrWitnessOperationActive, err)
	case op == nil:
		return nil, nil
	case op.Kind != "ordinary":
		return nil, fmt.Errorf("%w (%s, kind %s)", ErrWitnessOperationActive, OperationFileName, op.Kind)
	case op.Route != a.client.Route():
		return nil, fmt.Errorf("%w (%s names %s, this program asks %s)", ErrWitnessOperationActive, OperationFileName, op.Route.URL, a.client.Route().URL)
	}
	return op, nil
}

func (a *Anchorer) produce(dir, identityID string, canonicalEnvelope []byte, env, witnessKey *PublicKeyEnvelope, last *WitnessReceipt, heads *HeadVerifier, st *WitnessStatus, manifestVerified bool, release func()) error {
	keyCanonical, err := canonicalEnvelopeBytes(witnessKey)
	if err != nil {
		return fmt.Errorf("witness key: %w", err)
	}

	expected := json.RawMessage("null")
	if last != nil {
		raw, err := canonicaljson.CanonicalizeV1(mustJSON(map[string]any{"ledger_ordinal": last.LedgerOrdinal, "ledger_hash": last.LedgerHash}))
		if err != nil {
			return err
		}
		expected = raw
	}
	target := sha256Prefixed(keyCanonical)
	ctxBytes, err := canonicaljson.CanonicalizeV1(mustJSON(map[string]any{"v": 1, "target_key_hash": target, "expected_head": json.RawMessage(expected)}))
	if err != nil {
		return err
	}
	digest, err := ContextDigest(ctxBytes)
	if err != nil {
		return err
	}
	req, err := a.buildRequest(identityID, canonicalEnvelope, env, ctxBytes)
	if err != nil {
		return err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}

	limit, _ := st.RequestLimit()
	allowance, aerr := a.requestAllowance()
	switch {
	case aerr != nil:
		logsink.Error("witness.refusal", "witness.request_bytes_max does not read, so no context request is made: %v", aerr)
		return fmt.Errorf("witness.request_bytes_max: %w", aerr)
	case int64(len(body)) > limit || int64(len(body)) > allowance:
		logsink.Error("witness.refusal", "the context request for record %d is %d bytes; the witness reads %d and this identity allows %d — nothing is sent", req.LedgerOrdinal, len(body), limit, allowance)
		return fmt.Errorf("%w: %d bytes, the witness reads %d, this identity allows %d", ErrRequestTooLarge, len(body), limit, allowance)
	}
	op := &Operation{Kind: "ordinary", Route: a.client.Route(), ExpectedHead: json.RawMessage(expected),
		Active: Candidate{RequestB64: base64.StdEncoding.EncodeToString(body), ContextSHA256: digest, TargetKeyID: witnessKey.KeyID,
			TargetKeyHash: target, Outcome: "unknown"},
		Stage: "staged"}

	if err := a.writeOp(dir, op); err != nil {
		logsink.Error("witness.error", "the context request for record %d could not be kept beside the ledger, so it is not sent: %v", req.LedgerOrdinal, err)
		return fmt.Errorf("keep the context request: %w", err)
	}
	a.produceStep("staged")
	return a.sendOperation(dir, op, identityID, witnessKey, heads, manifestVerified, release)
}

func mustJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

func (a *Anchorer) openGate(ctx context.Context) error {
	a.mu.Lock()
	gate := a.gate
	a.mu.Unlock()
	if gate == nil {
		return fmt.Errorf("%w: this program has no producer gate", ErrProducerHeld)
	}
	if err := gate.Admit(ctx); err != nil {
		return fmt.Errorf("%w: %v", ErrProducerHeld, err)
	}
	if err := gate.Open(); err != nil {
		return fmt.Errorf("%w: %v", ErrProducerHeld, err)
	}
	return nil
}

func (a *Anchorer) produceStep(step string) {
	if a.ProduceStep != nil {
		a.ProduceStep(step)
	}
}

func (a *Anchorer) writeOp(dir string, op *Operation) error {
	now := time.Now()
	return a.guard().WitnessFiles(func() error { return writeOperation(dir, op, now) })
}

func (a *Anchorer) retireOp(dir string) {
	if err := a.guard().WitnessFiles(func() error { return retireOperation(dir) }); err != nil {
		logsink.Warn("witness.error", "%s could not be retired (the record carries its head; the next pass retires it): %v", OperationFileName, err)
	}
}

func candidateRequest(op *Operation) ([]byte, WitnessRequest, *witnessContext, error) {
	body, err := base64.StdEncoding.DecodeString(op.Active.RequestB64)
	if err != nil {
		return nil, WitnessRequest{}, nil, err
	}
	var req WitnessRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, WitnessRequest{}, nil, err
	}
	ctx, err := readContext(req.Context)
	if err != nil {
		return nil, WitnessRequest{}, nil, err
	}
	return body, req, ctx, nil
}

func answers(r WitnessReceipt, req WitnessRequest, op *Operation) error {
	switch {
	case r.IdentityID != req.IdentityID:
		return fmt.Errorf("the receipt names %s, the request %s", r.IdentityID, req.IdentityID)
	case r.LedgerOrdinal != req.LedgerOrdinal || r.LedgerHash != req.LedgerHash:
		return fmt.Errorf("the receipt attests record %d, the request asked about %d", r.LedgerOrdinal, req.LedgerOrdinal)
	case r.ContextSHA256 != op.Active.ContextSHA256:
		return fmt.Errorf("the receipt signs context %q, the request carried %s", r.ContextSHA256, op.Active.ContextSHA256)
	}
	return nil
}

func (a *Anchorer) sendOperation(dir string, op *Operation, identityID string, witnessKey *PublicKeyEnvelope, heads *HeadVerifier, manifestVerified bool, release func()) error {
	body, req, ctx, err := candidateRequest(op)
	if err != nil {
		return fmt.Errorf("%w: its request does not read: %v", ErrWitnessOperationActive, err)
	}
	if op.Stage == "staged" {

		op.Stage = "sent"
		if err := a.writeOp(dir, op); err != nil {
			return fmt.Errorf("the context request could not be marked as sent, so it is not sent: %w", err)
		}
	}
	result, err := a.client.BookmarkBody(body)
	a.produceStep("answered")
	if err != nil {
		var ce *ConflictError
		if !errors.As(err, &ce) {
			return fmt.Errorf("anchor failed (non-blocking); the context request is kept and sent again: %w", err)
		}
		return a.refusedOperation(dir, op, req, ctx, ce, identityID, witnessKey, heads, manifestVerified, release)
	}
	return a.receiptForOperation(dir, op, req, ctx, result.Receipt, heads, manifestVerified, release)
}

func (a *Anchorer) receiptForOperation(dir string, op *Operation, req WitnessRequest, ctx *witnessContext, r WitnessReceipt, heads *HeadVerifier, manifestVerified bool, release func()) error {
	if err := answers(r, req, op); err != nil {
		logsink.Error("witness.refusal", "the witness's receipt does not answer the context request kept beside the ledger — discarded, the request is kept and sent again: %v", err)
		return fmt.Errorf("receipt verification: %w", err)
	}
	if err := a.standsUnder(heads, r, ctx); err != nil {
		var no *cannotStand
		switch {
		case errors.Is(err, ErrWitnessSignerUnknown):
			logsink.Error("witness.refusal", "the receipt for the context request cannot be checked: %v — the operation stays unresolved, nothing is minted or retired", err)
			return err
		case errors.As(err, &no):
			ce := &ConflictError{Local: true, Message: fmt.Sprintf(
				"the witness's receipt for the context request (record %d) cannot stand as the record's next head: %v — no head is minted", r.LedgerOrdinal, err)}
			if a.witnessSideOnly(dir, a.lastReceiptNow(), r) {
				ce.WitnessSide = true
			}
			a.recordIntegrityConflict(ce)
			return ce
		}

		if kerr := a.keepOperationReceipt(dir, op, r); kerr != nil {
			return fmt.Errorf("receipt for record %d not minted, and not kept (%v): %w", r.LedgerOrdinal, kerr, err)
		}
		return fmt.Errorf("receipt for record %d kept, not minted: %w", r.LedgerOrdinal, err)
	}
	if err := a.keepOperationReceipt(dir, op, r); err != nil {
		logsink.Error("witness.error", "the receipt for the context request could not be kept in %s before its mint — minting it anyway: %v", OperationFileName, err)
	}
	a.produceStep("receipt")
	if err := a.mintOperation(dir, op, req, r, manifestVerified, release); err != nil {
		return err
	}

	a.restoreConfirmed(r.LedgerOrdinal)
	return nil
}

func (a *Anchorer) lastReceiptNow() *WitnessReceipt {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.lastReceipt
}

func (a *Anchorer) keepOperationReceipt(dir string, op *Operation, r WitnessReceipt) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	op.Receipt = raw
	op.Stage = "receipt"
	op.Active.Outcome = "committed"
	return a.writeOp(dir, op)
}

func (a *Anchorer) mintOperation(dir string, op *Operation, req WitnessRequest, r WitnessReceipt, manifestVerified bool, release func()) error {
	a.mu.Lock()
	gate := a.gate
	a.mu.Unlock()
	if gate == nil {
		return ErrProducerHeld
	}
	if err := gate.Open(); err != nil {
		logsink.Warn("witness.decision", "the receipt for record %d is kept in %s; its head waits for the producer gate: %v", r.LedgerOrdinal, OperationFileName, err)
		return fmt.Errorf("%w: %v", ErrProducerHeld, err)
	}
	cm, ok := a.minter.(ContextMinter)
	if !ok {
		return fmt.Errorf("%w: this program's minter records no context", ErrProducerHeld)
	}
	head, err := cm.MintWitnessedWithContext(r, r.WitnessSignature.KeyID, req.Context)
	release()
	if err != nil {
		logsink.Error("witness.error", "the context head for record %d was not minted; its receipt stays in %s: %v", r.LedgerOrdinal, OperationFileName, err)
		return fmt.Errorf("mint system.witnessed: %w", err)
	}
	a.anchored(r)
	a.produceStep("minted")
	a.retireOp(dir)
	if a.sealer != nil && manifestVerified && head != nil {
		if !onTime(head, r) {
			logsink.Info("witness.decision", "head %d attests record %d: records landed while the witness answered, so it is late — in the record, and the next head on time seals over it", head.Seq, r.LedgerOrdinal)
		} else if err := a.sealer.Seal(head.Seq); err != nil {
			logsink.Warn("witness.error", "sealing through record %d failed — ledger containers retained: %v", head.Seq, err)
		}
	}
	logsink.Info("witness.end", "anchored at seq %d with a context (witnessed %s) — receipt in ledger", r.LedgerOrdinal, r.WitnessedAt)
	return nil
}

func (a *Anchorer) refusedOperation(dir string, op *Operation, req WitnessRequest, ctx *witnessContext, ce *ConflictError, identityID string, witnessKey *PublicKeyEnvelope, heads *HeadVerifier, manifestVerified bool, release func()) error {
	if ce.IsCadence() {

		a.retireOp(dir)
		logsink.Info("witness.decision", "the context request was paced off by the witness's cadence (not an integrity signal); it is retired and the next pass asks again")
		return fmt.Errorf("anchor refused by cadence gate: %w", ce)
	}
	if ce.IsEvidenceRefusal() && ce.Evidence != nil && ce.Evidence.Receipt != nil && ce.Evidence.Receipt.ContextSHA256 == op.Active.ContextSHA256 {

		return a.receiptForOperation(dir, op, req, ctx, *ce.Evidence.Receipt, heads, manifestVerified, release)
	}
	code := ce.Code
	if code == "" {
		code = "unrecognised"
	}
	op.Active.Outcome = "refused:" + code
	if err := a.writeOp(dir, op); err != nil {
		logsink.Warn("witness.error", "the refusal (%s) could not be noted in %s; the file stands as it was: %v", code, OperationFileName, err)
	}
	switch {
	case ce.IsEvidenceRefusal():
		return a.classifyEvidenceRefusal(ce, identityID, witnessKey)
	case ce.Unrecognised():
		a.refuseUnrecognised(ce)
		return fmt.Errorf("anchor refused by a 409 this program does not recognise (not an integrity signal; nothing latched): %w", ce)
	case ce.IsKeyAlreadyEnrolled():

		return a.adoptForOperation(dir, ce, witnessKey, heads, release)
	case ce.IsContextParked(), ce.IsContextRequired():
		a.stand(ce, "the witness refused the context request with "+code+"; it is kept and sent again at the next start")
		return fmt.Errorf("anchor refused (%s); the context request is kept: %w", code, ce)
	}
	a.recordIntegrityConflict(ce)
	return fmt.Errorf("witness integrity conflict: %w", ce)
}

const LaterRecordHeld = "The witness holds a later witnessed record for this identity's key than this record has. This record is not witnessed again until it carries that record."

func (a *Anchorer) adoptForOperation(dir string, ce *ConflictError, witnessKey *PublicKeyEnvelope, heads *HeadVerifier, release func()) error {
	if err := a.adoptRegistered(dir, ce, witnessKey, a.lastReceiptNow(), heads, release, true); err != nil {
		return err
	}
	a.retireOp(dir)
	return nil
}

func (a *Anchorer) operationSettled(dir string, op *Operation) (bool, error) {
	if isNull(op.Receipt) || len(op.Receipt) == 0 {
		return false, nil
	}
	r, err := DecodeReceipt(op.Receipt)
	if err != nil {
		return false, fmt.Errorf("%w: its receipt does not read: %v", ErrWitnessOperationActive, err)
	}
	if last := a.lastReceiptNow(); last != nil && sameReceipt(*last, r) {
		a.retireOp(dir)
		logsink.Info("witness.decision", "the receipt kept in %s (record %d) is in the record — retired", OperationFileName, r.LedgerOrdinal)
		return true, nil
	}
	return false, nil
}

func (a *Anchorer) settleOperation(dir string, op *Operation) (bool, error) {
	if done, err := a.operationSettled(dir, op); done || err != nil {
		return done, err
	}
	if isNull(op.Receipt) || len(op.Receipt) == 0 {
		return false, nil
	}
	r, _ := DecodeReceipt(op.Receipt)
	_, req, ctx, err := candidateRequest(op)
	if err != nil {
		return false, fmt.Errorf("%w: its request does not read: %v", ErrWitnessOperationActive, err)
	}
	if err := answers(r, req, op); err != nil {
		return false, fmt.Errorf("%w: its receipt does not answer its request: %v", ErrWitnessOperationActive, err)
	}
	heads, err := a.headRule(dir, a.lastReceiptNow())
	if err != nil {
		return false, fmt.Errorf("head rule beside the ledger: %w", err)
	}
	if err := a.standsUnder(heads, r, ctx); err != nil {
		return false, fmt.Errorf("the receipt kept in %s cannot be minted now: %w", OperationFileName, err)
	}
	if err := a.openGate(context.Background()); err != nil {
		logsink.Warn("witness.decision", "the receipt for record %d is kept in %s; its head waits for the producer gate: %v", r.LedgerOrdinal, OperationFileName, err)
		return false, err
	}
	release := func() {}
	a.mu.Lock()
	if a.pause != nil {
		release = a.pause.PauseAppends()
	}
	a.mu.Unlock()
	defer release()
	if err := a.mintOperation(dir, op, req, r, false, release); err != nil {
		return false, err
	}
	return true, nil
}

func (a *Anchorer) carryOperation(ctx context.Context, dir string, op *Operation, askOnly bool, st *WitnessStatus) error {
	if askOnly {
		return fmt.Errorf("%w: a held start does not carry out a context operation; the running identity does", ErrWitnessOperationActive)
	}
	if a.minter == nil {
		return fmt.Errorf("%w: this anchorer mints nothing", ErrWitnessOperationActive)
	}
	if settled, err := a.settleOperation(dir, op); settled || err != nil {
		return err
	}
	_, req, _, err := candidateRequest(op)
	if err != nil {
		return fmt.Errorf("%w: its request does not read: %v", ErrWitnessOperationActive, err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("anchor pass ended before its bookmark: %w", err)
	}

	var statusErr error
	if st == nil {
		st, statusErr = a.client.Status()
	}
	if hold := statusHold(statusErr, st, true); hold != "" {
		a.tellProducer(hold)
		return fmt.Errorf("anchoring held this pass; the context request is kept: %s", hold)
	}
	if err := a.openGate(ctx); err != nil {
		logsink.Warn("witness.decision", "the context request for record %d is kept and not sent while the producer gate is closed: %v", req.LedgerOrdinal, err)
		return err
	}
	witnessKey, err := a.client.FetchWitnessKey()
	if err != nil {
		return fmt.Errorf("witness key: %w", err)
	}
	heads, err := a.headRule(dir, a.lastReceiptNow())
	if err != nil {
		return fmt.Errorf("head rule beside the ledger: %w", err)
	}
	release := func() {}
	a.mu.Lock()
	if a.pause != nil {
		release = a.pause.PauseAppends()
	}
	a.mu.Unlock()
	defer release()
	logsink.Info("witness.decision", "sending again the context request for record %d, kept beside the ledger since %s: no checked receipt answers it yet", req.LedgerOrdinal, op.WrittenAt)
	return a.sendOperation(dir, op, req.IdentityID, witnessKey, heads, false, release)
}
