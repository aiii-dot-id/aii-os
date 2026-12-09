package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/agentmemory"
	"github.com/aiii-dot-id/aii-os/internal/cognitive"
	"github.com/aiii-dot-id/aii-os/internal/continuity"
	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/identity"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/prompt"
	"github.com/aiii-dot-id/aii-os/internal/ring"
	"github.com/aiii-dot-id/aii-os/internal/secretscreen"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
	"github.com/aiii-dot-id/aii-os/internal/updates"
	"github.com/aiii-dot-id/aii-os/internal/witness"
)

type ringAuthority struct {
	gate *prompt.Gate
	st   *store.Store

	about func() int
}

func (r ringAuthority) AuthorityPreamble() (string, error) {
	text, _, err := r.AuthorityPrefix()
	return text, err
}

func (r ringAuthority) AuthorityPrefix() (string, int, error) {
	return r.AuthorityPrefixWithin(0)
}

func (r ringAuthority) AuthorityPrefixWithin(reserve int) (string, int, error) {
	if r.gate == nil || r.st == nil {
		return "", 0, fmt.Errorf("identity prompt source is not wired")
	}
	identity, err := r.st.PromptIdentity()
	if err != nil {
		return "", 0, fmt.Errorf("load identity projection: %w", err)
	}
	ring2Text := prompt.RenderRing2(identity.Ring2, identity.Ring2EvidenceChars)
	parts := []string{"# Facility prompt"}
	if rendered := prompt.RenderSelfModel(identity.SelfModel); rendered != "" {
		parts = append(parts, rendered)
	}
	operator := prompt.RenderWhoYouWorkWith(identity.OperatorName, identity.AboutOperator, prompt.OperatorBeliefsMaxChars(r.about))
	text, seam := r.gate.SystemWithin(strings.Join(parts, "\n\n"), identity.Charter, operator, ring2Text, reserve)
	return text, seam, nil
}

type appRingSource struct {
	rm         *ring.Manager
	priorities prioritiesSource
}

type prioritiesSource interface {
	PriorityGroups() (active, paused []string, err error)
}

func (r appRingSource) Ring0() string { return r.rm.GetContent(ring.Ring0) }
func (r appRingSource) Ring5() string { return r.rm.GetContent(ring.Ring5) }

func (r appRingSource) Ring3() string {
	return prompt.RenderRing3ForFacility(r.rm.Sections(ring.Ring3))
}
func (r appRingSource) Ring4() string {
	if r.priorities == nil {
		return ""
	}
	active, paused, err := r.priorities.PriorityGroups()
	if err != nil {
		return ""
	}
	return prompt.RenderRing4ForFacilityWithPaused(active, paused)
}

type appTimers struct {
	time *cognitive.TIME
	read identity.TimerSetter
}

func (t appTimers) SetTimer(id, payload string, deadline int64) error {
	return t.time.SetAlarm(id, "timers", "wall", deadline, nil, payload)
}

func (t appTimers) SetRepeating(id, payload string, deadline, every int64) error {
	return t.time.SetAlarm(id, "timers", "wall", deadline, &every, payload)
}

func (t appTimers) CancelTimer(id string) error {
	return t.time.CancelAlarm("timers", id)
}

func (t appTimers) ListTimers() ([]identity.TimerInfo, error) {
	return t.read.ListTimers()
}

type selfModelCommitter struct{ engine *identity.Engine }

func (c selfModelCommitter) Definition() llm.ToolDefinition {
	for _, verb := range identity.Verbs() {
		if verb.Name == "commit" {
			return llm.ToolDefinition{Type: "function", Function: llm.ToolFunction{
				Name:        verb.Name,
				Description: verb.Description,
				Parameters:  narrowToSelfModel(verb.Params),
			}}
		}
	}
	panic("identity registry has no commit verb")
}

func selfModelKeys() map[string]bool {
	keys := map[string]bool{"variant": true}
	t := reflect.TypeOf(ledger.SelfModelSynthesisPayload{})
	for i := 0; i < t.NumField(); i++ {
		tag := t.Field(i).Tag.Get("json")
		if tag == "" || tag == "-" {
			continue
		}
		if comma := strings.IndexByte(tag, ','); comma >= 0 {
			tag = tag[:comma]
		}

		if tag == "" || tag == "model_id" {
			continue
		}
		keys[tag] = true
	}
	return keys
}

func narrowToSelfModel(params map[string]any) map[string]any {
	props, ok := params["properties"].(map[string]any)
	if !ok {
		return params
	}
	allowed := selfModelKeys()
	kept := make(map[string]any, len(allowed))
	for name, spec := range props {
		if allowed[name] {
			kept[name] = spec
		}
	}
	kept["variant"] = map[string]any{
		"type":        "string",
		"enum":        []string{"self_model.synthesize"},
		"description": "The self-authorship act. This facility commits exactly one.",
	}
	out := make(map[string]any, len(params))
	for k, v := range params {
		out[k] = v
	}
	out["properties"] = kept
	out["required"] = []string{"variant", "synthesis_text", "continuity_thread", "source_entity_refs"}
	return out
}

func (c selfModelCommitter) Commit(ctx context.Context, args map[string]any) (string, error) {
	return c.engine.ExecuteAction(ctx, "verb", "commit", args)
}

type ledgerAdapter struct {
	*ledger.Ledger
	kp          *crypto.KeyPair
	st          eventProjection
	mu          sync.Mutex
	onIntegrity func(safeTrigger, error)

	recoverSeal    func() error
	appendPrepared func(ledger.EventType, int, ledger.PreparedPayload, *crypto.KeyPair) (*ledger.Event, error)
	captureRecord  func(string) (ledger.Capture, error)

	onAppend func(*ledger.Event)

	held func() secretscreen.HeldSet

	pauseUntil time.Time
	pauseEnd   chan struct{}
}

const defaultAppendPauseBound = 2 * time.Second

func (l *ledgerAdapter) PauseAppends() (release func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pauseEnd != nil && time.Now().Before(l.pauseUntil) {
		return func() {}
	}
	end := make(chan struct{})
	l.pauseEnd, l.pauseUntil = end, time.Now().Add(appendPauseBound)
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.pauseEnd == end {
			close(end)
			l.pauseEnd, l.pauseUntil = nil, time.Time{}
		}
	}
}

func (l *ledgerAdapter) awaitPause() {
	if l.pauseEnd == nil {
		return
	}
	wait := time.Until(l.pauseUntil)
	if wait <= 0 {
		return
	}
	end := l.pauseEnd
	l.mu.Unlock()
	timer := time.NewTimer(wait)
	select {
	case <-end:
	case <-timer.C:
	}
	timer.Stop()
	l.mu.Lock()
}

type eventProjection interface {
	ValidateEvent(ledger.EventType, int, []byte) error
	Materialize(*ledger.Event) error
}

func (l *ledgerAdapter) Append(eventType ledger.EventType, ring int, payload any, modelID string) (*ledger.Event, error) {
	evt, _, err := l.admit(eventType, ring, payload, modelID, false)
	return evt, err
}

func (l *ledgerAdapter) AppendTelling(eventType ledger.EventType, ring int, payload any, modelID string) (*ledger.Event, []secretscreen.Hit, error) {
	return l.admit(eventType, ring, payload, modelID, false)
}

func (l *ledgerAdapter) appendHead(eventType ledger.EventType, ring int, payload any) (*ledger.Event, error) {
	evt, _, err := l.admit(eventType, ring, payload, "", true)
	return evt, err
}

func (l *ledgerAdapter) admit(eventType ledger.EventType, ring int, payload any, modelID string, head bool) (*ledger.Event, []secretscreen.Hit, error) {

	if l.Ledger == nil {
		return nil, nil, fmt.Errorf("refused before append: no ledger is open — the record could not be read at startup")
	}

	if err := l.Ledger.FrozenError(); err != nil {
		return nil, nil, err
	}
	held := secretscreen.HeldSet{}
	if l.held != nil {
		held = l.held()
	}
	l.mu.Lock()
	if err := l.Ledger.FrozenError(); err != nil {
		l.mu.Unlock()
		return nil, nil, err
	}
	if !head {
		l.awaitPause()
	}
	var hits []secretscreen.Hit
	prepared, err := l.Ledger.PreparePayloadScreened(eventType, payload, modelID, func(t ledger.EventType, canonical []byte) ([]byte, error) {
		out, found, err := secretscreen.Screen(t, canonical, held)
		hits = found
		return out, err
	})
	if err == nil {
		err = l.st.ValidateEvent(eventType, ring, prepared.Bytes())
	}
	if err != nil {
		l.mu.Unlock()
		if store.Fault(err) {

			return nil, nil, fmt.Errorf("admission could not run; nothing was appended: %w", err)
		}
		return nil, nil, fmt.Errorf("%w before append: %w", store.ErrRefused, err)
	}
	appendPrepared := l.appendPrepared
	if appendPrepared == nil {
		appendPrepared = l.Ledger.AppendPrepared
	}
	evt, err := appendPrepared(eventType, ring, prepared, l.kp)
	if errors.Is(err, ledger.ErrSealRecoveryRequired) && l.recoverSeal != nil {
		err = l.recoverSeal()
		if err == nil {

			evt, err = appendPrepared(eventType, ring, prepared, l.kp)
		}
	}
	if err != nil {
		integrity := errors.Is(err, ledger.ErrTailIntegrity) || errors.Is(err, ledger.ErrAppendUncertain)
		l.mu.Unlock()
		if integrity && l.onIntegrity != nil {
			l.onIntegrity(safeRecordAtRuntime, err)
		}
		return nil, nil, err
	}
	logRemoved(evt, hits)
	if err := l.st.Materialize(evt); err != nil {
		err = fmt.Errorf("event %d (%s) is durable but did not materialize: %w", evt.Seq, evt.Type, err)
		l.Ledger.SetFrozen(err.Error())
		l.mu.Unlock()
		if l.onIntegrity != nil {
			l.onIntegrity(safeDivergence, err)
		}
		return evt, hits, err
	}
	l.mu.Unlock()
	if l.onAppend != nil {
		l.onAppend(evt)
	}
	return evt, hits, nil
}

func logRemoved(evt *ledger.Event, hits []secretscreen.Hit) {
	for _, h := range hits {
		logsink.Warn("ledger.refusal", "removed before it was signed: %s, record %d (%s)", h, evt.Seq, evt.Type)
	}
}

func (l *ledgerAdapter) WitnessFiles(fn func() error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return fn()
}

type statePinner interface {
	PinAt(ctx context.Context, seq uint64, hash string) (*store.Pin, error)
}

func (l *ledgerAdapter) capture(ctx context.Context, tailDst string) (_ ledger.Capture, _ *store.Pin, retErr error) {
	if l == nil || l.Ledger == nil {
		return ledger.Capture{}, nil, fmt.Errorf("no ledger is open — there is no record to capture")
	}
	pinner, ok := l.st.(statePinner)
	if !ok {
		return ledger.Capture{}, nil, fmt.Errorf("the projection cannot be pinned — there is no state to capture")
	}
	l.mu.Lock()
	defer func() {
		l.mu.Unlock()
		if errors.Is(retErr, ledger.ErrTailIntegrity) && l.onIntegrity != nil {
			l.onIntegrity(safeRecordAtRuntime, retErr)
		}
	}()
	capture := l.captureRecord
	if capture == nil {
		capture = l.Ledger.Capture
	}
	c, err := capture(tailDst)
	if errors.Is(err, ledger.ErrSealRecoveryRequired) && l.recoverSeal != nil {
		err = l.recoverSeal()
		if err == nil {
			c, err = capture(tailDst)
		}
	}
	if err != nil {
		return ledger.Capture{}, nil, err
	}
	snapshotStep("tail-copied")

	if _, err := witness.CaptureFiles(filepath.Dir(l.Ledger.Path()), filepath.Dir(tailDst)); err != nil {
		os.Remove(tailDst)
		return ledger.Capture{}, nil, err
	}
	pin, err := pinner.PinAt(ctx, c.LastSeq, c.LastHash)
	if err != nil {
		os.Remove(tailDst)
		return ledger.Capture{}, nil, err
	}
	return c, pin, nil
}

type appTranscript struct {
	st *store.Store

	actor string

	safe *safeToolRecord
}

func (t appTranscript) frozen() bool {
	if t.safe == nil || t.st == nil {
		return false
	}
	_, on := t.st.Frozen()
	return on
}

func (t appTranscript) diverts(err error) bool {
	if t.safe == nil {
		return false
	}
	var frozen *store.FrozenError
	return errors.As(err, &frozen)
}

func (t appTranscript) RecordToolStart(turnID string, ordinal int, callID, tool, args, model string) error {
	_, err := t.recordToolStartDurable(turnID, ordinal, callID, tool, args, model, nil)
	return err
}

func (t appTranscript) RecordToolStartOfRequest(turnID string, ordinal int, callID, tool, args, model string, request interaction.RequestFacts) error {
	_, err := t.recordToolStartDurable(turnID, ordinal, callID, tool, args, model, &request)
	return err
}

func (t appTranscript) RecordToolStartDurable(turnID string, ordinal int, callID, tool, args, model string, request *interaction.RequestFacts) (bool, error) {
	return t.recordToolStartDurable(turnID, ordinal, callID, tool, args, model, request)
}

func (t appTranscript) recordToolStartDurable(turnID string, ordinal int, callID, tool, args, model string, request *interaction.RequestFacts) (bool, error) {
	actor := t.actor
	if actor == "" {
		actor = "main"
	}
	err := t.st.RecordToolStartOfRequest(turnID, ordinal, actor, model, callID, tool, args, request)
	if t.diverts(err) {

		if actor == "main" {
			actor = "safe"
		}
		seat, lookup := t.st.StartSeat(turnID, actor)
		if lookup != nil {
			seat = store.CallSeat{Actor: actor, Reason: "session_lookup_failed"}
		}
		return false, t.safe.recordToolStart(turnID, ordinal, tool, model, seat)
	}
	return err == nil, err
}

func (t appTranscript) RecordToolDone(turnID string, ordinal int, tool, args string, obs conversation.Observation) error {
	_, err := t.recordToolDoneObservedDurable(turnID, ordinal, tool, args, obs)
	return err
}

func (t appTranscript) RecordToolDoneDurable(turnID string, ordinal int, tool, args string, obs conversation.Observation) (bool, error) {
	return t.recordToolDoneObservedDurable(turnID, ordinal, tool, args, obs)
}

func (t appTranscript) recordToolDoneObservedDurable(turnID string, ordinal int, tool, args string, obs conversation.Observation) (bool, error) {
	return t.recordToolDoneDurable(turnID, ordinal, tool, args, obs.Text, observedOutcome(obs), obs.Truncated, store.ToolMeasurement{DurationMS: obs.DurationMS, ExitStatus: obs.ExitStatus, ReasonCode: obs.ReasonCode, LedgerSeq: obs.LedgerSeq})
}

func (t appTranscript) recordToolDoneDurable(turnID string, ordinal int, tool, args, result string, outcome interaction.Outcome, truncated bool, m store.ToolMeasurement) (bool, error) {
	err := t.st.RecordToolDoneMeasured(turnID, ordinal, tool, args, result, outcome, truncated, m)
	if !t.diverts(err) {
		return err == nil, err
	}
	serr := t.safe.recordToolDone(turnID, ordinal, tool, outcome)
	if serr == nil {
		return false, nil
	}

	started, qerr := t.st.ToolCallStarted(turnID, ordinal)
	switch {
	case qerr != nil:
		logsink.Warn("tool.error", "SAFE: the durable record could not be asked about %s #%d (%s): %v", turnID, ordinal, tool, qerr)
		return false, fmt.Errorf("%w; and whether it started durably is unknown: %v", serr, qerr)
	case !started:
		return false, serr
	}
	id, parent, model, readErr := t.st.StartedToolInteraction(turnID, ordinal)
	if readErr != nil {
		return false, fmt.Errorf("SAFE completion cannot identify its durable attempt: %w", readErr)
	}
	logsink.Warn("tool.refusal", "SAFE began during %s #%d (%s): the freeze refuses its durable done, so its start stays open", turnID, ordinal, tool)
	return false, t.safe.RecordDurableCompletion(turnID, ordinal, tool, model, id, parent, outcome)
}

func (t appTranscript) TranscriptResultExcerptLimit() int {
	if t.frozen() {
		return 0
	}
	return t.st.ToolResultRunes()
}

type appToolExecutor struct{ a *App }

func (x appToolExecutor) Execute(ctx context.Context, call llm.ToolCall) conversation.Observation {
	started := time.Now()

	obs := x.a.executeSeated(ctx, call, x.a.startedSeat(ctx, call))

	var note string
	obs.Text, note = observedTextAndNote(obs.Text)
	if note != "" {
		if obs.HostNote != "" {
			note = obs.HostNote + "\n" + note
		}
		obs.HostNote = note
	}
	if ctx.Err() == nil {
		obs.Text += x.a.failureContext(ctx, call.Function.Name, obs)
	}

	if obs.Failed && !obs.Refused && errors.Is(ctx.Err(), context.Canceled) {
		obs.Cancelled = true
	}
	if obs.DurationMS == nil {
		elapsed := time.Since(started).Milliseconds()
		obs.DurationMS = &elapsed
	}
	return obs
}

const notUTF8Note = "[this result held bytes that are not UTF-8 text; each run of them is shown as \uFFFD. Text in another encoding reads whole once the command writes it as UTF-8; a file that is not text does not read as text]"

func observedText(s string) string {
	text, note := observedTextAndNote(s)
	if note == "" {
		return text
	}
	return text + "\n" + note
}

func observedTextAndNote(s string) (string, string) {
	if utf8.ValidString(s) {
		return s, ""
	}
	return strings.ToValidUTF8(s, "\uFFFD"), notUTF8Note
}

func (x appToolExecutor) ParallelSafe(call llm.ToolCall) bool {
	call = routedCall(x.a.toolReg, call)
	for _, v := range identity.Verbs() {
		if v.Name == call.Function.Name {
			return false
		}
	}
	if x.a.toolReg == nil {
		return false
	}
	return x.a.toolReg.ParallelSafe(call.Function.Name)
}

type appToolDefiner struct{ a *App }

func (d appToolDefiner) ToolDefinitions(turn conversation.Checkpoint) []llm.ToolDefinition {
	if safe, told := d.a.turnSafe(); told {
		return d.a.toolDefinitionsIn(turn, safe)
	}
	return d.a.toolDefinitions(turn)
}

type requestToolDefiner struct {
	a    *App
	safe bool
}

func (d requestToolDefiner) ToolDefinitions(turn conversation.Checkpoint) []llm.ToolDefinition {
	return d.a.toolDefinitionsIn(turn, d.safe)
}

func (a *App) tellTurnSafe(safe *bool) func() {
	a.turn.mu.Lock()
	a.turn.requestSafe = safe
	a.turn.mu.Unlock()
	return func() {
		a.turn.mu.Lock()
		a.turn.requestSafe = nil
		a.turn.mu.Unlock()
	}
}

func (a *App) turnSafe() (safe, told bool) {
	a.turn.mu.Lock()
	defer a.turn.mu.Unlock()
	if a.turn.requestSafe == nil {
		return false, false
	}
	return *a.turn.requestSafe, true
}

type appEmitter struct {
	a *App

	actor string
}

func (e appEmitter) EmitToolEvent(kind, name, args string) {
	e.a.turn.mu.Lock()
	emit := e.a.turn.toolEmit
	e.a.turn.mu.Unlock()
	if emit != nil {
		if e.actor != "" {
			args = "[" + e.actor + "] " + args
		}
		emit(kind, name, args)
	}
}

func (e appEmitter) ReplyText(call int, piece string) {
	if re := e.replyEmit(); re != nil {
		re.ReplyText(call, piece)
	}
}

func (e appEmitter) ReplyEnded(call int, taken, withdrawn string) {
	if re := e.replyEmit(); re != nil {
		re.ReplyEnded(call, taken, withdrawn)
	}
}

func (e appEmitter) replyEmit() conversation.ReplyEmitter {
	if e.actor != "" {
		return nil
	}
	e.a.turn.mu.Lock()
	defer e.a.turn.mu.Unlock()
	return e.a.turn.replyEmit
}

type toolDiscovererAdapter struct{ reg *tools.Registry }

func (t toolDiscovererAdapter) Discover(depth int) []identity.ToolInfo {
	infos := t.reg.Discover(depth)
	out := make([]identity.ToolInfo, 0, len(infos))
	for _, i := range infos {
		out = append(out, identity.ToolInfo{Name: i.Name, Description: i.Description})
	}
	return out
}

func (t toolDiscovererAdapter) HomeDocs() []string {
	home, _ := t.reg.Roots()
	if _, err := os.Stat(filepath.Join(home, agentmemory.Folder, agentmemory.Index)); err != nil {
		return nil
	}
	return []string{agentmemory.Pointer}
}

func pluginOperations(reg *tools.Registry) func() prompt.PluginOperations {
	return func() prompt.PluginOperations {
		b := reg.Brief()
		_, unlisted := reg.PromptNames(registryRoom())
		out := prompt.PluginOperations{MoreFamilies: b.MoreFamilies, Unlisted: unlisted}
		for _, f := range b.Families {
			out.Families = append(out.Families, prompt.PluginFamily{Name: f.Name, Count: f.Count, Names: append([]string(nil), f.Names...), More: f.More})
		}
		return out
	}
}

func (t toolDiscovererAdapter) Brief() identity.ToolBrief {
	b := t.reg.Brief()
	out := identity.ToolBrief{Total: b.Total, Unavailable: b.Unavailable, MoreFamilies: b.MoreFamilies}
	for _, f := range b.Families {
		out.Families = append(out.Families, identity.ToolFamily{Name: f.Name, Count: f.Count, Names: f.Names, More: f.More})
	}
	return out
}

func (t toolDiscovererAdapter) Search(query string, limit int) []identity.ToolHit {
	hits := t.reg.Search(query, limit)
	out := make([]identity.ToolHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, identity.ToolHit{Name: h.Name, Operation: h.Operation, Plugin: h.Plugin, Summary: h.Summary, Effects: h.Effects, Primary: h.Primary})
	}
	return out
}

func (t toolDiscovererAdapter) Show(ref string) (identity.ToolCard, error) {
	c, err := t.reg.Show(ref)
	if err != nil {
		return identity.ToolCard{}, err
	}
	return identity.ToolCard{Name: c.Name, Operation: c.Operation, Plugin: c.Plugin, Version: c.Version, Tier: c.Tier,
		Family: c.Family, Summary: c.Summary, Effects: c.Effects, Capabilities: c.Capabilities, MaxResultBytes: c.MaxResultBytes,
		Examples: c.Examples, Primary: c.Primary, Reason: c.Reason, Receipt: c.Receipt, Parameters: c.Parameters}, nil
}

var producerGateFor = func(dataDir string) (witness.ProducerGate, error) {
	g, err := updates.NewProducerGate(dataDir)
	if err != nil {
		return nil, err
	}
	return g, nil
}

type witnessMinter struct {
	door *ledgerAdapter

	successor *successorDoor

	gate witness.ProducerGate
}

type successorDoor struct {
	mu      sync.Mutex
	keyPath string
	st      interface {
		SuccessorCommitments() ([]store.SuccessorRecord, error)
	}

	held func() bool

	afterTake, afterAppend, afterRead, beforeLock func()
}

var errSuccessorRecordHeld = errors.New("the record is held, so nothing was set aside")

func (d *successorDoor) setAside(successorKeyFile []byte) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.held != nil && d.held() {
		return false, errSuccessorRecordHeld
	}
	return continuity.SetSuccessorAside(successorKeyFile, d.keyPath, func(commitment string) (bool, error) {
		done, err := d.recorded(commitment)
		if d.afterRead != nil {
			d.afterRead()
		}
		return done, err
	})
}

func (d *successorDoor) recorded(commitment string) (bool, error) {
	recs, err := d.st.SuccessorCommitments()
	if err != nil {
		return false, err
	}
	for _, r := range recs {
		if r.Commitment == commitment {
			return true, nil
		}
	}
	return false, nil
}

func (m witnessMinter) MintWitnessed(receipt witness.WitnessReceipt, witnessKeyID string) (*ledger.Event, error) {
	if receipt.ContextSHA256 != "" {
		return nil, fmt.Errorf("the receipt for record %d: %w", receipt.LedgerOrdinal, witness.ErrLaterReceiptForm)
	}
	payload := map[string]any{
		"receipt": store.WitnessReceiptPayload{
			IdentityID:                     receipt.IdentityID,
			PreviousWitnessedLedgerOrdinal: receipt.PreviousWitnessedLedgerOrdinal,
			PreviousWitnessedLedgerHash:    receipt.PreviousWitnessedLedgerHash,
			LedgerOrdinal:                  receipt.LedgerOrdinal,
			LedgerHash:                     receipt.LedgerHash,
			WitnessedAt:                    receipt.WitnessedAt,
			WitnessKeyID:                   witnessKeyID,
			WitnessSigB64:                  receipt.WitnessSignature.SigB64,
		},
	}
	return m.appendWithSuccessor(receipt, payload)
}

func (m witnessMinter) appendWithSuccessor(receipt witness.WitnessReceipt, payload map[string]any) (*ledger.Event, error) {
	if m.successor == nil {
		return m.door.appendHead(ledger.EventSystemWitnessed, 0, payload)
	}

	d := m.successor
	if d.beforeLock != nil {
		d.beforeLock()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	claim, err := continuity.TakeSuccessor(d.keyPath, d.recorded)
	if err != nil {
		logsink.Warn("escrow.error", "the head for record %d is minted without the successor set aside for the record: %v", receipt.LedgerOrdinal, err)
	}
	if claim != nil {
		payload["successor_commitment"] = claim.Commitment
		if d.afterTake != nil {
			d.afterTake()
		}
	}
	evt, err := m.door.appendHead(ledger.EventSystemWitnessed, 0, payload)
	if err != nil || claim == nil {

		return evt, err
	}
	if d.afterAppend != nil {
		d.afterAppend()
	}
	if rerr := claim.Recorded(); rerr != nil {

		logsink.Warn("escrow.error", "record %d carries the successor %s; its claim was not removed: %v", evt.Seq, claim.Commitment, rerr)
	}
	return evt, nil
}

func (m witnessMinter) MintWitnessedWithContext(receipt witness.WitnessReceipt, witnessKeyID string, context json.RawMessage) (*ledger.Event, error) {
	if m.gate == nil {
		return nil, fmt.Errorf("%w: this program has no producer gate", witness.ErrProducerHeld)
	}
	if err := m.gate.Open(); err != nil {
		return nil, fmt.Errorf("%w: %v", witness.ErrProducerHeld, err)
	}
	if receipt.ContextSHA256 == "" || len(context) == 0 {
		return nil, fmt.Errorf("the receipt for record %d carries no context to mint with", receipt.LedgerOrdinal)
	}
	if digest, err := witness.ContextDigest(context); err != nil || digest != receipt.ContextSHA256 {
		return nil, fmt.Errorf("the context does not digest to the receipt's %s (%v)", receipt.ContextSHA256, err)
	}
	payload := map[string]any{
		"receipt": store.WitnessReceiptPayload{
			IdentityID:                     receipt.IdentityID,
			PreviousWitnessedLedgerOrdinal: receipt.PreviousWitnessedLedgerOrdinal,
			PreviousWitnessedLedgerHash:    receipt.PreviousWitnessedLedgerHash,
			LedgerOrdinal:                  receipt.LedgerOrdinal,
			LedgerHash:                     receipt.LedgerHash,
			WitnessedAt:                    receipt.WitnessedAt,
			WitnessKeyID:                   witnessKeyID,
			WitnessSigB64:                  receipt.WitnessSignature.SigB64,
			ContextSHA256:                  receipt.ContextSHA256,
		},
		"context": context,
	}
	return m.appendWithSuccessor(receipt, payload)
}

type trustEpochGuard struct {
	door *ledgerAdapter
	st   *store.Store
}

func (g trustEpochGuard) TrustEpochHighWater(root string) (int64, string, bool, error) {
	return g.st.TrustEpochHighWater(root)
}

func (g trustEpochGuard) AcceptTrustEpoch(root string, epoch int64, payloadSHA256 string) error {
	_, err := g.door.Append(ledger.EventTrustEpochAccepted, 0,
		store.TrustEpochPayload{Root: root, TrustEpoch: epoch, PayloadSHA256: payloadSHA256}, "")
	return err
}

type cognitionFacilities struct {
	consolidateFacility atomic.Pointer[cognitive.ConsolidateFacility]

	reviewFacility atomic.Pointer[cognitive.IdentityReviewFacility]

	rhythm atomic.Pointer[rhythmSet]

	condMu     sync.Mutex
	conditions map[string]cognitionCondition
}

type rhythmSet struct {
	dream       *cognitive.DreamFacility
	consolidate *cognitive.ConsolidateFacility
	selfModel   *cognitive.SelfModelFacility
	brief       *cognitive.MorningBriefFacility
	rhythm      *cognitive.Rhythm

	pulseSeconds int
}

type cognitionCondition struct {
	cognitive.Condition
	at time.Time
}

func (a *App) ledgerAppended(evt *ledger.Event) {
	if evt == nil {
		return
	}

	if f := a.cognition.consolidateFacility.Load(); f != nil && (evt.Type == ledger.EventBeliefSupersede || evt.Type == ledger.EventBeliefArchive) {
		f.BeliefRetired()
	}
	a.emitPluginEvent(pluginhost.TopicLedgerAppended, map[string]any{"event_type": string(evt.Type), "ring": evt.Ring, "seq": evt.Seq})
}

func (a *App) reconcileRing3(f *cognitive.ConsolidateFacility) {
	snaps, err := a.store.RingSnapshots()
	if err != nil {
		logsink.Warn("ring.error", "the restored Ring 3 cannot be checked against the record's retirements: %v", err)
		f.BeliefRetired()
		return
	}
	for _, sn := range snaps {
		if sn.RingLevel != int(ring.Ring3) || sn.Section != "working_truth" {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, sn.UpdatedAt)
		if err != nil {
			at = time.Now().UTC()
		}
		f.ReconcileRing3(at)
	}
}
