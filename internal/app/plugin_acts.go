package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/broker"
	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/untrusted"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/packagefmt"
	"github.com/aiii-dot-id/aii-os/internal/pluginhost"
	"github.com/aiii-dot-id/aii-os/internal/store"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

const (
	actTTL = 10 * time.Minute

	actsPerPlugin = 8

	actOutcomeBytes = 2048
)

type pendingAct struct {
	ID          string
	Plugin      string
	Tool        string
	Operation   string
	Summary     string
	Effects     string
	Args        map[string]any
	Digest      string
	Session     string
	Finals      []int64
	Proposed    time.Time
	Expires     time.Time
	Owner       any
	Tier        packagefmt.Tier
	PublisherID string
	PackageHash string
}

type pluginActs struct {
	mu   sync.Mutex
	acts map[string]*pendingAct
}

type actProposer struct{ a *App }

func (p actProposer) Propose(ctx context.Context, prop pluginhost.ActProposal) (string, error) {
	return p.a.proposeAct(prop)
}

func (p actProposer) StandingConfirmation(plugin, operation string, subject pluginhost.StandingSubject) (pluginhost.OperatorAct, bool) {
	return p.a.standingConfirmation(plugin, operation, subject)
}

func (p actProposer) AdmitOperation(plugin, operation, effects string) error {
	return p.a.admitOperation(plugin, operation, effects)
}

func (a *App) standingConfirmation(plugin, operation string, subject pluginhost.StandingSubject) (pluginhost.OperatorAct, bool) {
	if _, safe := a.SafeMode(); safe {
		return pluginhost.OperatorAct{}, false
	}
	g, ok := a.effectiveGrant(a.configSnapshot(), a.activePlugin(plugin))
	if !ok || !hasOperation(g.AutoConfirm, operation) {
		return pluginhost.OperatorAct{}, false
	}
	if !a.standingOwnerMatches(plugin, operation, subject) {
		return pluginhost.OperatorAct{}, false
	}
	logsink.Info("act.start", "%s runs %s under the operator's standing confirmation (auto)", plugin, operation)
	return pluginhost.OperatorAct{ID: "auto", ConfirmedAt: time.Now()}, true
}

func (a *App) admitOperation(plugin, operation, effects string) error {
	cfg := a.configSnapshot()
	var g broker.Grant
	var ok bool
	if ap := a.activePlugin(plugin); ap != nil {
		g, ok = a.effectiveGrant(cfg, ap)
	} else {
		g, ok = cfg.Plugins.Grants[plugin]
	}
	if !ok || !g.ReadOnly {
		return nil
	}
	if declaredRead(effects) {
		return nil
	}
	return fmt.Errorf("%s is %s and your operator granted %s read only — it may look, not act; ask your operator to widen the grant on the Plugins page if the work needs it", operation, effectClassPhrase(effects), plugin)
}

func declaredRead(effects string) bool {
	if effects == "" {
		return false
	}
	return broker.IsReadEffect(effects)
}

func effectClassPhrase(effects string) string {
	if effects == "" {
		return "an operation of no declared effect class"
	}
	return "a " + effects + " operation"
}

func hasOperation(list []string, operation string) bool {
	for _, op := range list {
		if op == operation {
			return true
		}
	}
	return false
}

func canonicalArgs(args map[string]any) ([]byte, string, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

func actBindings(args map[string]any) (session string, finals []int64) {
	for _, key := range []string{"session_id", "session"} {
		if s, ok := args[key].(string); ok && s != "" {
			session = s
			break
		}
	}
	for _, key := range []string{"finals", "sequences"} {
		list, ok := args[key].([]any)
		if !ok {
			continue
		}
		for _, v := range list {
			switch n := v.(type) {
			case float64:
				finals = append(finals, int64(n))
			case int64:
				finals = append(finals, n)
			case int:
				finals = append(finals, int64(n))
			case json.Number:
				if i, err := n.Int64(); err == nil {
					finals = append(finals, i)
				}
			}
		}
		break
	}
	return session, finals
}

func (r *pluginActs) sweepLocked(now time.Time) {
	for id, act := range r.acts {
		if !now.Before(act.Expires) {
			delete(r.acts, id)
		}
	}
}

func (a *App) dropPendingActs(pluginID string) int {
	r := &a.acts
	r.mu.Lock()
	defer r.mu.Unlock()
	dropped := 0
	for id, act := range r.acts {
		if act.Plugin == pluginID {
			delete(r.acts, id)
			dropped++
		}
	}
	return dropped
}

func (a *App) hasPendingActs(pluginID string) bool {
	r := &a.acts
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweepLocked(time.Now())
	for _, act := range r.acts {
		if act.Plugin == pluginID {
			return true
		}
	}
	return false
}

func validStandingSubject(s pluginhost.StandingSubject) bool {
	if isPlatformRelease(s.Tier, s.PublisherID) {
		return true
	}
	if isCertifiedPublisher(s.Tier, s.PublisherID) {
		return true
	}
	return !s.Tier.PublisherProven() && s.PackageHash != ""
}

func actMatchesActive(act *pendingAct, ap *pluginhost.ActivePlugin) bool {
	if act == nil || ap == nil || act.Owner == nil {
		return false
	}
	if act.Owner != any(ap) {
		return false
	}
	if ap.Tier != act.Tier {
		return false
	}
	if isPlatformRelease(ap.Tier, ap.PublisherID) {
		return isPlatformRelease(act.Tier, act.PublisherID)
	}
	if isCertifiedPublisher(ap.Tier, ap.PublisherID) {
		return act.PublisherID != "" && ap.PublisherID == act.PublisherID
	}
	return !ap.Tier.PublisherProven() && act.PackageHash != "" && ap.PackageHash == act.PackageHash
}

func (a *App) proposeAct(prop pluginhost.ActProposal) (string, error) {
	if prop.Owner == nil || !validStandingSubject(prop.Subject) {
		return "", fmt.Errorf("plugin %s: cannot propose %s without a verified activation binding", prop.Plugin, prop.Operation)
	}
	raw, digest, err := canonicalArgs(prop.Args)
	if err != nil {
		return "", fmt.Errorf("the arguments cannot be recorded: %w", err)
	}
	session, finals := actBindings(prop.Args)
	if session != "" {
		if a.usableVoiceHandle(session) == nil {
			return "", fmt.Errorf("the arguments name session %q, which is not open", session)
		}
		for _, seq := range finals {
			if _, heard := a.finalText(session, seq); !heard {
				return "", fmt.Errorf("the arguments name final %d, which the host never heard on session %q", seq, session)
			}
		}
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	now := time.Now()
	r := &a.acts
	r.mu.Lock()
	if r.acts == nil {
		r.acts = map[string]*pendingAct{}
	}
	r.sweepLocked(now)
	pending := 0
	for _, act := range r.acts {
		if act.Plugin != prop.Plugin {
			continue
		}
		pending++
		if act.Operation == prop.Operation && act.Digest == digest && act.Owner == prop.Owner {
			r.mu.Unlock()
			return act.ID, nil
		}
	}
	if pending >= actsPerPlugin {
		r.mu.Unlock()
		return "", fmt.Errorf("%d acts of %s already await the operator; the ceiling is %d", pending, prop.Plugin, actsPerPlugin)
	}
	args := make(map[string]any, len(prop.Args))
	for k, v := range prop.Args {
		args[k] = v
	}
	act := &pendingAct{
		ID: "act-" + hex.EncodeToString(nonce[:]), Plugin: prop.Plugin, Tool: prop.Tool, Operation: prop.Operation,
		Summary: prop.Summary, Effects: prop.Effects, Args: args, Digest: digest, Session: session, Finals: finals,
		Proposed: now, Expires: now.Add(actTTL),
		Owner: prop.Owner, Tier: prop.Subject.Tier, PublisherID: prop.Subject.PublisherID, PackageHash: prop.Subject.PackageHash,
	}
	r.acts[act.ID] = act
	r.mu.Unlock()
	logsink.Info("act.decision", "%s proposes %s (%s) — awaiting the operator on the Plugins page (%d bytes of arguments, sha256 %s)", prop.Plugin, prop.Operation, act.ID, len(raw), digest[:12])
	if a.dashboard != nil {
		a.dashboard.BroadcastConfig()
		a.dashboard.BroadcastAsks()
	}
	return act.ID, nil
}

func (a *App) pendingActViews(pluginID string) []dashboard.PluginActView {
	r := &a.acts
	r.mu.Lock()
	r.sweepLocked(time.Now())
	var acts []*pendingAct
	for _, act := range r.acts {
		if act.Plugin == pluginID {
			acts = append(acts, act)
		}
	}
	r.mu.Unlock()
	if len(acts) == 0 {
		return nil
	}
	sort.Slice(acts, func(i, j int) bool { return acts[i].Proposed.Before(acts[j].Proposed) })
	views := make([]dashboard.PluginActView, 0, len(acts))
	for _, act := range acts {
		v := dashboard.PluginActView{ID: act.ID, Operation: act.Operation, Summary: act.Summary, Effects: act.Effects, Args: act.Args, Session: act.Session,
			Proposed: act.Proposed.UTC().Format(time.RFC3339), Expires: act.Expires.UTC().Format(time.RFC3339)}
		for _, seq := range act.Finals {
			text, heard := a.finalText(act.Session, seq)
			v.Finals = append(v.Finals, dashboard.PluginActFinal{Sequence: seq, Text: text, Heard: heard})
		}
		views = append(views, v)
	}
	return views
}

func (a *App) takeAct(pluginID, actID string) (*pendingAct, error) {
	r := &a.acts
	r.mu.Lock()
	r.sweepLocked(time.Now())
	act := r.acts[actID]
	if act != nil && act.Plugin != pluginID {
		act = nil
	}
	if act != nil {
		delete(r.acts, actID)
	}
	r.mu.Unlock()
	if act == nil {
		return nil, fmt.Errorf("no act %q awaits the operator for %s — it was decided, expired, or never proposed", actID, pluginID)
	}
	return act, nil
}

func (a *App) decideAct(ctx context.Context, pluginID, actID string, confirm bool) error {
	act, err := a.takeAct(pluginID, actID)
	if err != nil {
		return err
	}
	defer a.broadcastActs()
	if !confirm {
		logsink.Info("act.refusal", "the operator DENIED %s of %s (%s)", act.Operation, act.Plugin, act.ID)
		return a.recordActOutcome(ctx, act, "denied", "")
	}
	if !actMatchesActive(act, a.activePlugin(pluginID)) {
		_ = a.recordActOutcome(ctx, act, "refused", "the plugin that proposed it is no longer active")
		return fmt.Errorf("act %s belongs to a release of %s that is no longer active; nothing ran", act.ID, pluginID)
	}
	return a.runAct(ctx, act, "confirmed")
}

func (a *App) alwaysAct(ctx context.Context, pluginID, actID string) error {
	act, err := a.takeAct(pluginID, actID)
	if err != nil {
		return err
	}
	defer a.broadcastActs()
	ap := a.activePlugin(pluginID)
	if ap == nil || !actMatchesActive(act, ap) {
		_ = a.recordActOutcome(ctx, act, "refused", "the plugin that proposed it is no longer active")
		return fmt.Errorf("act %s belongs to a release of %s that is no longer active; nothing ran and no standing confirmation was written", act.ID, pluginID)
	}
	target, ok := pluginTargetOf(ap)
	if !ok {
		_ = a.recordActOutcome(ctx, act, "refused", "the plugin that proposed it has no verified subject")
		return fmt.Errorf("act %s belongs to a release of %s without a verified subject; nothing ran and no standing confirmation was written", act.ID, pluginID)
	}
	werr := a.addAutoConfirmFor(pluginID, act.Operation, target)
	if errors.Is(werr, errStandingHeld) {
		werr = nil
	}
	if werr != nil {
		logsink.Warn("act.error", "the operator's ALWAYS for %s of %s was not written: %v", act.Operation, act.Plugin, werr)
		rerr := a.runAct(ctx, act, "confirmed — the standing confirmation was NOT written ("+werr.Error()+"), so the next call asks again")
		if rerr != nil {
			return fmt.Errorf("%v; and the standing confirmation was not written: %v", rerr, werr)
		}
		return fmt.Errorf("the act ran, but the standing confirmation was not written: %v", werr)
	}
	logsink.Info("act.decision", "the operator said ALWAYS to %s of %s — it runs without asking until revoked on the Plugins page", act.Operation, act.Plugin)
	return a.runAct(ctx, act, "confirmed, and always from now on (until revoked on the Plugins page):")
}

var errStandingHeld = errors.New("is already confirmed without asking; nothing was changed")

func (a *App) addAutoConfirmFor(pluginID, operation string, target pluginSubjectTarget) error {
	published, err := func() (bool, error) {
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		book, berr := a.loadOwnersBookLocked()
		if berr != nil {
			return false, berr
		}
		if rec := book.Plugins[pluginID]; rec != nil && recordSubject(rec) != "" && recordSubject(rec) != target.Subject {
			return false, fmt.Errorf("plugin %s changed while recording Always (expected %s, current %s)", pluginID, target.Subject, recordSubject(rec))
		}
		a.cfgMu.Lock()
		origG := a.cfg.Plugins.Grants[pluginID]
		rec := book.Plugins[pluginID]
		existingBound := rec != nil && grantOwnerMatches(rec.GrantOwner, origG, target.Tier, target.PublisherID, target.PackageHash)
		if existingBound && hasOperation(origG.AutoConfirm, operation) {
			if so, ok := rec.Standing[operation]; ok && standingOwnerMatchesTarget(so, target) {
				a.cfgMu.Unlock()
				return false, fmt.Errorf("%s of %s %w", operation, pluginID, errStandingHeld)
			}
		}
		candidate := *a.cfg
		grants := copyGrants(candidate.Plugins.Grants)
		var g broker.Grant
		if existingBound {
			g = grants[pluginID]
		}
		g.AutoConfirm = addOnce(slices.Clone(g.AutoConfirm), operation)
		grants[pluginID] = g
		candidate.Plugins.Grants = grants
		pub, perr := a.persistLocked(&candidate, saveConfig)
		a.cfgMu.Unlock()
		if !pub {
			return false, perr
		}
		if book.Plugins == nil {
			book.Plugins = map[string]*store.PluginOwnerRecord{}
		}
		if rec == nil {
			rec = &store.PluginOwnerRecord{}
			book.Plugins[pluginID] = rec
		}
		setRecordDataOwner(rec, target.Tier, target.PublisherID, target.PackageHash)
		rec.Unowned = false
		if rec.Standing == nil {
			rec.Standing = map[string]store.StandingOwner{}
		}
		rec.Standing[operation] = standingOwnerFor(target)
		rec.GrantOwner = grantOwnerFor(target, g)
		rec.GrantsWithheld = nil
		clearUpgradeEligibility(book, pluginID)
		if oerr := a.saveOwnersBookLocked(book); oerr != nil {
			return true, errors.Join(perr, fmt.Errorf("persist standing confirmation owner: %w", oerr))
		}
		return true, perr
	}()
	if published {
		a.publishGrants(a.configSnapshot())
	}
	if err != nil {
		return fmt.Errorf("always: %w", err)
	}
	return nil
}

func (a *App) revokeAutoConfirm(pluginID, operation string) error {
	defer a.broadcastActs()
	published, err := func() (bool, error) {
		a.ownersMu.Lock()
		defer a.ownersMu.Unlock()
		book, berr := a.loadOwnersBookLocked()
		if berr != nil {
			return false, berr
		}
		a.cfgMu.Lock()
		origG, listed := a.cfg.Plugins.Grants[pluginID]
		if !listed || !hasOperation(origG.AutoConfirm, operation) {
			a.cfgMu.Unlock()
			return false, fmt.Errorf("%s of %s is not confirmed without asking, so there is nothing to revoke; nothing was changed", operation, pluginID)
		}
		candidate := *a.cfg
		grants := copyGrants(candidate.Plugins.Grants)
		g := grants[pluginID]
		g.AutoConfirm = slices.DeleteFunc(slices.Clone(g.AutoConfirm), func(op string) bool { return op == operation })
		if len(g.AutoConfirm) == 0 {
			g.AutoConfirm = nil
		}
		if grantEmpty(g) {
			delete(grants, pluginID)
		} else {
			grants[pluginID] = g
		}
		if len(grants) == 0 {
			grants = nil
		}
		candidate.Plugins.Grants = grants
		pub, perr := a.persistLocked(&candidate, saveConfig)
		a.cfgMu.Unlock()
		if !pub {
			return false, perr
		}
		if rec := book.Plugins[pluginID]; rec != nil {
			dirty := false
			if _, had := rec.Standing[operation]; had {
				delete(rec.Standing, operation)
				if len(rec.Standing) == 0 {
					rec.Standing = nil
				}
				dirty = true
			}
			if rec.GrantOwner != nil && !origG.IsAllEmpty() && origG.Digest() == rec.GrantOwner.GrantDigest {
				if grantEmpty(g) {
					rec.GrantOwner = nil
				} else {
					goCopy := *rec.GrantOwner
					goCopy.GrantDigest = g.Digest()
					rec.GrantOwner = &goCopy
				}
				dirty = true
			}
			if dirty {
				if ownerRecordEmpty(rec) {
					delete(book.Plugins, pluginID)
				}
				if oerr := a.saveOwnersBookLocked(book); oerr != nil {
					return true, errors.Join(perr, fmt.Errorf("persist revoked standing confirmation owner: %w", oerr))
				}
			}
		}
		return true, perr
	}()
	if published {
		a.publishGrants(a.configSnapshot())
		logsink.Info("act.decision", "the operator REVOKED the standing confirmation of %s of %s: its next call asks again", operation, pluginID)
	}
	if err != nil {
		return fmt.Errorf("revoke: %w", err)
	}
	return nil
}

func (a *App) broadcastActs() {
	if a.dashboard != nil {
		a.dashboard.BroadcastConfig()
		a.dashboard.BroadcastAsks()
	}
}

const actAnsweredRefused = "its answer says it refused; what it said is in the act's result"

func (a *App) runAct(ctx context.Context, act *pendingAct, word string) error {
	if act.Session != "" {
		if a.usableVoiceHandle(act.Session) == nil {
			a.recordActOutcome(ctx, act, "refused", "the session it names has ended")
			return fmt.Errorf("act %s names session %q, which has ended; nothing ran", act.ID, act.Session)
		}
	}
	if reason, safe := a.SafeMode(); safe && !declaredRead(act.Effects) {
		a.recordActOutcome(ctx, act, "refused", "SAFE holds ("+reason+")")
		return fmt.Errorf("act %s is %s and this identity is in SAFE (%s); nothing ran", act.ID, effectClassPhrase(act.Effects), reason)
	}
	if act.Owner == nil {
		_ = a.recordActOutcome(ctx, act, "refused", "the act has no activation binding")
		return fmt.Errorf("act %s has no activation binding; nothing ran", act.ID)
	}
	if a.toolReg == nil {
		return fmt.Errorf("no tool registry; nothing ran")
	}
	if t, ok := a.toolReg.Get(act.Tool); ok {
		if owned, yes := t.(interface{ DispatchOwner() any }); !yes || owned.DispatchOwner() != act.Owner {
			_ = a.recordActOutcome(ctx, act, "refused", "the plugin that proposed it is no longer active")
			return fmt.Errorf("act %s belongs to a release of %s that is no longer active; nothing ran", act.ID, act.Plugin)
		}
	}
	if a.store == nil {
		return fmt.Errorf("no tool recorder; nothing ran")
	}
	raw, _, _ := canonicalArgs(act.Args)
	record := appTranscript{st: a.store, safe: a.safeTools, actor: "operator"}
	turn := "operator_act_" + act.ID
	if err := record.RecordToolStart(turn, 1, act.ID, act.Tool, string(raw), ""); err != nil {
		return fmt.Errorf("record operator act before execution: %w; nothing ran", err)
	}
	if a.testBeforeActExecute != nil {
		a.testBeforeActExecute()
	}
	stamp := pluginhost.OperatorAct{ID: act.ID, ConfirmedAt: time.Now()}
	started := time.Now()
	dispatchCtx := tools.WithDispatchOwner(pluginhost.WithOperatorAct(ctx, stamp), act.Owner)
	res, err := a.toolReg.Execute(dispatchCtx, act.Tool, act.Args)
	a.emitToolEvent("call", act.Tool, string(raw))
	failed := err != nil || res.Failed()
	duration := time.Since(started).Milliseconds()
	text := res.Text()
	if err != nil {
		text = err.Error()
	}
	text = observedText(text)
	durable, recordErr := record.recordToolDoneObservedDurable(turn, 1, act.Tool, string(raw), conversation.Observation{Text: text, Failed: failed, DurationMS: &duration, SessionReason: "operator_act"})
	if !durable {
		recordErr = errors.Join(recordErr, a.recordActResultFallback(ctx, act, text, recordErr))
	}
	a.emitPluginEvent(pluginhost.TopicToolCalled, map[string]any{"tool": act.Tool, "failed": failed, "duration_ms": time.Since(started).Milliseconds(), "actor": "operator", "session": "", "act": act.ID})
	switch {
	case err != nil:
		logsink.Warn("act.error", "the operator CONFIRMED %s of %s (%s) — the dispatch failed: %v", act.Operation, act.Plugin, act.ID, err)
		noticeErr := a.recordActOutcome(ctx, act, word+", and the operation failed", "")
		return errors.Join(fmt.Errorf("act %s ran and failed: %v", act.ID, err), recordErr, noticeErr)
	case res.Error != "" || res.AnsweredRefused:
		said := res.Error
		if said == "" {

			said = actAnsweredRefused
		}
		logsink.Warn("act.refusal", "the operator CONFIRMED %s of %s (%s) — the operation refused: %s", act.Operation, act.Plugin, act.ID, said)
		noticeErr := a.recordActOutcome(ctx, act, word+", and the operation refused", "")
		return errors.Join(fmt.Errorf("act %s ran and was refused: %s", act.ID, said), recordErr, noticeErr)
	default:
		logsink.Info("act.end", "the operator CONFIRMED %s of %s (%s) — ran once (%d bytes)", act.Operation, act.Plugin, act.ID, len(res.Text()))
		return errors.Join(recordErr, a.recordActOutcome(ctx, act, word, ""))
	}
}

func (a *App) recordActOutcome(ctx context.Context, act *pendingAct, outcome, detail string) error {
	if a.engine == nil {
		return nil
	}
	detail = strings.TrimSpace(detail)
	if len(detail) > actOutcomeBytes {
		detail = strings.ToValidUTF8(detail[:actOutcomeBytes], "") + "…"
	}
	raw, _, _ := canonicalArgs(act.Args)
	text := fmt.Sprintf("[act %s] %s %s of %s with the arguments %s", act.ID, outcome, act.Operation, act.Plugin, raw)
	if detail != "" {
		text += " — " + detail
	}
	if _, err := a.engine.RecordConversationRef(interaction.WithTurn(context.WithoutCancel(ctx), "operator_act_"+act.ID), string(interaction.Operator), text, interaction.Details{Channel: "plugin", Actor: "operator", Tool: act.Tool, Reason: outcome}); err != nil {
		logsink.Warn("act.error", "outcome not recorded: %v", err)
		return fmt.Errorf("operator act consumed, but outcome recording failed: %w", err)
	}
	return nil
}

func (a *App) recordActResultFallback(ctx context.Context, act *pendingAct, detail string, cause error) error {
	if a.engine == nil {
		return fmt.Errorf("act %s result cannot be retained: no conversation recorder", act.ID)
	}
	if len(detail) > actOutcomeBytes {
		detail = strings.ToValidUTF8(detail[:actOutcomeBytes], "") + "… [observed result excerpt truncated]"
	}
	text := fmt.Sprintf("[Observed result for act %s; durable tool completion was not confirmed by the recorder. Do not repeat the action to repair this record.]\n%s", act.ID, untrusted.Wrap("plugin "+act.Plugin, detail))
	details := interaction.Details{Channel: "plugin", Actor: act.Plugin, Tool: act.Tool}
	if cause != nil {
		details.RecordingError = cause.Error()
	}
	_, err := a.engine.RecordConversationRef(interaction.WithTurn(context.WithoutCancel(ctx), "operator_act_"+act.ID), string(interaction.Participant), text, details)
	return err
}
