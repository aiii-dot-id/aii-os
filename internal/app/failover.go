package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

type failoverState struct {
	mu sync.Mutex

	gen uint64

	appliedSeq uint64

	appliedResetSeq uint64

	listedSeq uint64

	retryFailedSeq    uint64
	retryFailedSum    [32]byte
	retryFailedHasSum bool

	scope       context.Context
	scopeCancel context.CancelFunc

	providers [32]byte

	inUse *failoverRuntime

	turn *failoverRuntime

	next *failoverProbe

	back *failoverBack

	watching bool

	tries int

	say *failoverSaying

	listed []providerEntry

	beat time.Duration

	retryWake chan struct{}

	onRetryWait func(time.Duration)
}

type failoverRuntime struct {
	pos      int
	choice   FailoverChoice
	entry    providerEntry
	model    string
	endpoint string
	client   *llm.Client
	budget   int
	source   budgetSource
	gen      uint64
}

type failoverProbe struct {
	done    chan struct{}
	gen     uint64
	scope   context.Context
	failed  failedChoice
	found   *failoverRuntime
	skipped []failoverSkip

	complete bool
}

type failedChoice struct {
	source string
	pos    int
	entry  string
	model  string
	cause  string
	at     time.Time
}

type failoverSkip struct {
	entry, model, cause string
}

type failoverBack struct {
	gen                    uint64
	entry, endpoint, model string
}

type failoverSaying struct{ to, text string }

const (
	failoverSwitchSaid    = "### Model changed\nYour last turn ended because %s failed: %s. What that turn had already done stands; do not repeat it. From this turn you answer with %s, the next on your operator's list. You will return to %s when it answers again, and you will be told."
	failoverReturnSaid    = "### Model changed\n%s answers again. From this turn you answer with it, your operator's first choice; until your last turn it was %s."
	failoverExhaustedSaid = "Every provider on your operator's list failed; this turn uses the first choice, %s, again."
	failoverSkipSaid      = "%s was skipped: %s."
)

const (
	skipWindow    = "its window cannot hold the identity"
	skipNotListed = "it is not on the provider list"
	skipNoKey     = "it has no usable key or sign-in"
	skipRefused   = "it refused the key"
	skipNoTools   = "its model cannot call tools"
	skipSame      = "it is the same as an earlier choice"
	skipNotChat   = "it cannot be used for chat"
)

const (
	failoverSwitchTold    = "%s failed at %s (%s). %s %s is now answering with %s, the next on your list. AII OS will switch back when %s answers again."
	failoverReturnTold    = "%s answers again. %s is back on it."
	failoverExhaustedTold = "%s failed at %s (%s). %s Every provider on your list failed; %s is answering with your first choice, %s, again."
	failoverSkipTold      = "Skipped %s: %s."
)

const (
	operatorTurnNotAnswered = "Your last message was not answered."
	timerTurnNotCompleted   = "The timer turn at %s was not completed."
	arrivalTurnNotCompleted = "The arrival turn at %s was not completed."
	someTurnNotCompleted    = "A turn at %s was not completed."
)

func turnNotCompleted(source, at string) string {
	switch source {
	case turnSourceOperator:
		return operatorTurnNotAnswered
	case turnSourceTimer:
		return fmt.Sprintf(timerTurnNotCompleted, at)
	case turnSourceArrival:
		return fmt.Sprintf(arrivalTurnNotCompleted, at)
	}
	return fmt.Sprintf(someTurnNotCompleted, at)
}

func modelNamed(model, entry string) string {
	if entry == "" {
		return model
	}
	if model == "" {
		return fmt.Sprintf("provider entry %q", entry)
	}
	return model + fmt.Sprintf(" (provider entry %q)", entry)
}

func choiceTold(entry, model string) string {
	if model == "" {
		return entry
	}
	return entry + " (" + model + ")"
}

func validFailover(l LLMConfig) error {
	seen := map[FailoverChoice]bool{}
	if l.Provider != "" {
		seen[FailoverChoice{Provider: l.Provider, Model: l.Model}] = true
	}
	for i, c := range l.Failover {
		if strings.TrimSpace(c.Provider) == "" {
			return fmt.Errorf("llm.failover[%d] names no provider", i)
		}
		if seen[c] {
			return fmt.Errorf("llm.failover[%d] (provider %q, model %q) is already a choice: named twice, or the first choice (llm.provider, llm.model)", i, c.Provider, c.Model)
		}
		seen[c] = true
	}
	return nil
}

func doorFailover(v any) ([]FailoverChoice, error) {
	if v == nil {
		return nil, nil
	}
	items, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("llm.failover: want a list of {provider, model}")
	}
	var list []FailoverChoice
	for i, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("llm.failover[%d]: want {provider, model}", i)
		}
		var c FailoverChoice
		for k, val := range m {
			s, ok := val.(string)
			if !ok {
				return nil, fmt.Errorf("llm.failover[%d].%s: want a string", i, k)
			}
			switch k {
			case "provider":
				c.Provider = s
			case "model":
				c.Model = s
			default:
				return nil, fmt.Errorf("llm.failover[%d]: %q is not a key of a choice", i, k)
			}
		}
		list = append(list, c)
	}
	return list, nil
}

func sameChoices(a, b LLMConfig) bool {
	return a.Provider == b.Provider && a.Model == b.Model && slices.Equal(a.Failover, b.Failover)
}

func usableCredential(cc llm.ClientConfig, entry providerEntry) error {
	if cc.APIKey == "" && cc.Credential == nil && !entry.Local {
		return fmt.Errorf("provider %q has no credential: no key, no set variable and no sign-in", entry.Name)
	}
	return nil
}

type failoverTicket struct {
	seq      uint64
	resetSeq uint64
}

func (a *App) nextFailoverTicketLocked(reset bool) failoverTicket {
	a.failoverPubSeq++
	if reset {
		a.failoverResetSeq = a.failoverPubSeq
	}
	return failoverTicket{seq: a.failoverPubSeq, resetSeq: a.failoverResetSeq}
}

func (a *App) mintFailoverTicketIfLocked(published, reset bool) failoverTicket {
	if !published {
		return failoverTicket{}
	}
	return a.nextFailoverTicketLocked(reset)
}

func (a *App) reloadFailoverTicketLocked(current, fresh LLMConfig, llmChanged, providersMoved bool) failoverTicket {
	if !providersMoved && !llmChanged && sameLLM(current, fresh) {
		return failoverTicket{}
	}
	return a.nextFailoverTicketLocked(llmChanged || !sameChoices(current, fresh))
}

func (a *App) applyFailoverTicket(cfg Config, ticket failoverTicket) {
	if ticket.seq == 0 {
		return
	}
	a.failoverMovedTicket(cfg, ticket)
}

func (a *App) applyOrRetryFailover(cfg Config, ticket failoverTicket) {
	if ticket.seq != 0 {
		a.failoverMovedTicket(cfg, ticket)
		return
	}
	a.retryFailoverList()
}

func (a *App) failoverMovedCurrent(reset bool) {
	a.providers.ready.Store(true)
	a.cfgMu.Lock()
	cfg := *a.cfg
	ticket := a.nextFailoverTicketLocked(reset)
	a.cfgMu.Unlock()
	a.failoverMovedTicket(cfg, ticket)
}

func (a *App) failoverMoved(cfg Config, reset bool) {
	a.cfgMu.Lock()
	ticket := a.nextFailoverTicketLocked(reset)
	a.cfgMu.Unlock()
	a.failoverMovedTicket(cfg, ticket)
}

func (a *App) applyFailoverMovedLocked(listed []providerEntry, reset bool) {
	ticket := a.nextFailoverTicketLocked(reset)
	f := &a.failover
	f.mu.Lock()
	f.appliedSeq = ticket.seq
	f.gen++
	if f.scopeCancel != nil {
		f.scopeCancel()
	}
	f.scope, f.scopeCancel = nil, nil
	f.next, f.back = nil, nil
	f.listed = listed
	f.listedSeq = ticket.seq
	f.retryFailedSeq = 0
	f.retryFailedHasSum = false
	doReset := ticket.resetSeq > f.appliedResetSeq
	moved := doReset && f.inUse != nil
	if doReset {
		f.appliedResetSeq = ticket.resetSeq
		f.inUse, f.say = nil, nil
	}
	f.mu.Unlock()
	if moved {
		logsink.Info("providers.decision", "the configuration of the first choice or of llm.failover changed: the identity's next turn answers with the first choice")
	}
}

func (a *App) failoverMovedTicket(cfg Config, ticket failoverTicket) {
	if fn := a.failoverStep; fn != nil {
		fn("before-apply")
	}
	f := &a.failover
	f.mu.Lock()
	stale := ticket.seq <= f.appliedSeq
	f.mu.Unlock()
	if stale {
		return
	}
	listed, failedSum, hasFailedSum, readErr := a.readFailoverList(cfg)
	if fn := a.failoverStep; fn != nil {
		fn("after-read")
	}
	f.mu.Lock()
	if ticket.seq <= f.appliedSeq {
		f.mu.Unlock()
		return
	}
	f.appliedSeq = ticket.seq
	f.gen++
	if f.scopeCancel != nil {
		f.scopeCancel()
	}
	f.scope, f.scopeCancel = nil, nil
	f.next, f.back = nil, nil
	if readErr == nil {
		f.listed = listed
		f.listedSeq = ticket.seq
		f.retryFailedSeq = 0
		f.retryFailedHasSum = false
	} else if hasFailedSum {
		f.retryFailedSeq = ticket.seq
		f.retryFailedSum = failedSum
		f.retryFailedHasSum = true
	} else {
		f.retryFailedSeq = 0
		f.retryFailedHasSum = false
	}
	doReset := ticket.resetSeq > f.appliedResetSeq
	moved := doReset && f.inUse != nil
	if doReset {
		f.appliedResetSeq = ticket.resetSeq
		f.inUse, f.say = nil, nil
	}
	f.mu.Unlock()
	if moved {
		logsink.Info("providers.decision", "the configuration of the first choice or of llm.failover changed: the identity's next turn answers with the first choice")
	}
}

func (a *App) retryFailoverList() {
	a.cfgMu.RLock()
	cfg := *a.cfg
	seq := a.failoverPubSeq
	a.cfgMu.RUnlock()

	f := &a.failover
	f.mu.Lock()
	pending := seq != 0 && f.appliedSeq == seq && f.listedSeq < f.appliedSeq
	prevFailedSeq, prevFailedSum, prevHasSum := f.retryFailedSeq, f.retryFailedSum, f.retryFailedHasSum
	f.mu.Unlock()
	if !pending {
		return
	}

	var listed []providerEntry
	var failedSum [32]byte
	var hasFailedSum bool
	var readErr error
	if len(cfg.LLM.Failover) > 0 {
		path := providerFilePath(cfg.SourcePath)
		data, err := readExistingProvidersBytes(path)
		if err != nil {
			return
		}
		sum := sha256.Sum256(data)
		if prevHasSum && prevFailedSeq == seq && prevFailedSum == sum {
			return
		}
		listed, readErr = a.resolveFailoverListFromBytes(cfg, path, data)
		if readErr != nil {
			failedSum = sum
			hasFailedSum = true
		}
	}
	if fn := a.failoverStep; fn != nil {
		fn("after-retry-read")
	}
	a.cfgMu.RLock()
	f.mu.Lock()
	if a.failoverPubSeq == seq && f.appliedSeq == seq && f.listedSeq < f.appliedSeq {
		if readErr == nil {
			f.listed = listed
			f.listedSeq = seq
			f.retryFailedSeq = 0
			f.retryFailedHasSum = false
		} else if hasFailedSum {
			f.retryFailedSeq = seq
			f.retryFailedSum = failedSum
			f.retryFailedHasSum = true
		}
	}
	f.mu.Unlock()
	a.cfgMu.RUnlock()
}

func (a *App) genScopeLocked() context.Context {
	f := &a.failover
	if f.scope == nil {
		f.scope, f.scopeCancel = context.WithCancel(a.lifetime())
	}
	return f.scope
}

func (a *App) retryWakeLocked() <-chan struct{} {
	f := &a.failover
	if f.retryWake == nil {
		f.retryWake = make(chan struct{})
	}
	return f.retryWake
}

func (a *App) rescheduleFailoverRetry() {
	f := &a.failover
	f.mu.Lock()
	if f.retryWake != nil {
		close(f.retryWake)
		f.retryWake = nil
	}
	f.mu.Unlock()
}

func (a *App) failoverSawProviders(sum [32]byte) bool {
	f := &a.failover
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.providers == sum {
		return false
	}
	seen := f.providers != [32]byte{}
	f.providers = sum
	return seen
}

func (a *App) failoverPublishedProviders(sum [32]byte) {
	f := &a.failover
	f.mu.Lock()
	f.providers = sum
	f.mu.Unlock()
}

func (a *App) readFailoverList(cfg Config) ([]providerEntry, [32]byte, bool, error) {
	if len(cfg.LLM.Failover) == 0 {
		return nil, [32]byte{}, false, nil
	}
	path := providerFilePath(cfg.SourcePath)
	data, err := readExistingProvidersBytes(path)
	if err != nil {
		logsink.Warn("config.refusal", "llm.failover was not read: %v", err)
		return nil, [32]byte{}, false, err
	}
	sum := sha256.Sum256(data)
	listed, err := a.resolveFailoverListFromBytes(cfg, path, data)
	if err != nil {
		return nil, sum, true, err
	}
	return listed, [32]byte{}, false, nil
}

func (a *App) resolveFailoverListFromBytes(cfg Config, path string, data []byte) ([]providerEntry, error) {
	reg, err := decodeProviders(path, data)
	if err != nil {
		logsink.Warn("config.refusal", "llm.failover was not read: %v", err)
		return nil, err
	}
	return a.readFailoverListFrom(cfg, reg), nil
}

func (a *App) readFailoverListFrom(cfg Config, reg *providerRegistry) []providerEntry {
	if len(cfg.LLM.Failover) == 0 || reg == nil {
		return nil
	}
	var listed []providerEntry
	for i, choice := range cfg.LLM.Failover {
		cc, entry, err := a.resolveRouteLLM(cfg, reg, choice.Provider, choice.Model)
		if err != nil {
			logsink.Warn("config.refusal", "llm.failover[%d] (provider %q) is kept and will be skipped: %v", i, choice.Provider, err)
			continue
		}
		listed = append(listed, entry)
		if err := usableCredential(cc, entry); err != nil {
			logsink.Warn("config.refusal", "llm.failover[%d] is kept and will be skipped: %v", i, err)
		}
	}
	if err := a.resolvedDuplicate(cfg, reg); err != nil {
		logsink.Warn("config.refusal", "%v: it is kept and will be skipped", err)
	}
	return listed
}

func (a *App) failoverListed() []providerEntry {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	return a.failover.listed
}

func (a *App) failoverTurnRuntime() *failoverRuntime {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	return a.failover.turn
}

func (a *App) failoverInUse() *failoverRuntime {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	return a.failover.inUse
}

func (a *App) turnProvider() providerEntry {
	if rt := a.failoverTurnRuntime(); rt != nil {
		return rt.entry
	}
	return a.currentProvider()
}

func (a *App) failoverSaid(now string) string {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	if s := a.failover.say; s != nil && s.to == now {
		return s.text
	}
	return ""
}

func (a *App) failoverToldIdentity(text string) {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	if s := a.failover.say; s != nil && s.text == text {
		a.failover.say = nil
	}
}

func (a *App) failoverTurn(ctx context.Context) (*failoverRuntime, func()) {
	cfg := a.configSnapshot()
	a.failoverSettle(ctx, cfg)
	a.failover.mu.Lock()
	rt := a.failover.inUse
	a.failover.turn = rt
	a.failover.mu.Unlock()
	if rt == nil {
		return nil, func() {}
	}
	restore := a.useForTurn(cfg, rt)
	return rt, func() {
		restore()
		a.failover.mu.Lock()
		a.failover.turn = nil
		a.failover.mu.Unlock()
	}
}

func (a *App) useForTurn(cfg Config, rt *failoverRuntime) func() {
	if a.llmSwap != nil {
		a.llmSwap.answerTurnsWith(rt.client)
	}
	a.applyTurnBudget(rt.budget, rt.source, rt.entry.ThinkingBudget)
	a.applyResidentLimits(limitsFor(cfg, rt.entry, rt.model))
	return func() {
		if a.llmSwap != nil {
			a.llmSwap.answerTurnsWith(nil)
		}
		entry, _ := a.activeRuntime()
		if budget, source := a.currentPromptBudget(); budget > 0 {
			a.applyTurnBudget(budget, source, entry.ThinkingBudget)
		}
		a.applyResidentLimits(a.residentLimitsFor(a.configSnapshot()))
	}
}

func (a *App) applyTurnBudget(budget int, source budgetSource, thinking int) {
	if a.composer != nil {
		a.composer.SetMaxTokens(budget)
	}
	if a.conv != nil {
		a.conv.SetModelLimits(budget, thinking)
		a.conv.SetContextBudgetFallback(source == budgetFallback)
	}
}

func (a *App) failoverSettle(ctx context.Context, cfg Config) {
	f := &a.failover
	f.mu.Lock()
	next, back, inUse, gen := f.next, f.back, f.inUse, f.gen
	f.mu.Unlock()
	if next == nil && back == nil && (inUse == nil || inUse.gen == gen) {
		return
	}
	if next != nil && back == nil {

		wait := time.NewTimer(checkTimeout(0, cfg.LLM.ProbeTimeoutSeconds))
		select {
		case <-next.done:
		case <-wait.C:
		case <-ctx.Done():
		}
		wait.Stop()
	}
	proved := false
	if next != nil {
		select {
		case <-next.done:
			proved = true
		default:
		}
	}

	reg, regErr := loadExistingProvidersFile(providerFilePath(cfg.SourcePath))
	backHolds := back != nil && back.gen == gen && regErr == nil && a.firstChoiceIs(cfg, reg, back)
	foundHolds := proved && next.found != nil && next.found.gen == gen && regErr == nil && a.choiceIs(cfg, reg, next.found)

	var renewed *failoverRuntime
	if inUse != nil && inUse.gen != gen && regErr == nil && a.choiceIs(cfg, reg, inUse) {
		if cc, entry, err := a.resolveRouteLLM(cfg, reg, inUse.choice.Provider, inUse.choice.Model); err == nil {
			budget, source := promptBudgetFor(entry, promptCeilingFor(cfg, entry, cc.Model))
			renewed = &failoverRuntime{pos: inUse.pos, choice: inUse.choice, entry: entry, model: cc.Model, endpoint: cc.Endpoint,
				client: a.newLLMClient(cc, budget), budget: budget, source: source, gen: gen}
		}
	}
	first, firstNow := a.firstChoiceNames(cfg)
	name := a.identityNameForPress()

	var told []string
	startWatch := false
	f.mu.Lock()
	if f.gen != gen {
		f.mu.Unlock()
		return
	}
	if inUse != nil && f.inUse == inUse && inUse.gen != gen {
		f.inUse = renewed
		if renewed == nil {
			f.say = nil
			logsink.Info("providers.decision", "llm.failover's %q no longer resolves as it was proved: the identity's next turn answers with the first choice", inUse.entry.Name)
		}
	}
	if back != nil && f.back == back {
		f.back = nil
		if backHolds && f.inUse != nil {
			from := f.inUse
			f.inUse, f.next = nil, nil
			f.say = &failoverSaying{to: firstNow, text: fmt.Sprintf(failoverReturnSaid, modelNamed(first.model, first.entry), modelNamed(from.model, from.entry.Name))}
			told = append(told, fmt.Sprintf(failoverReturnTold, choiceTold(first.entry, first.model), name))
			logsink.Info("providers.decision", "the first choice %q answers again: the identity's turns answer with it from this turn", first.entry)
		}
	}
	if proved && f.next == next {
		f.next = nil
		onFailed := (next.failed.pos == 0 && f.inUse == nil) || (f.inUse != nil && f.inUse.pos == next.failed.pos)
		said, skippedTold := failoverSkipLines(next.skipped)
		switch {
		case next.gen != gen || !onFailed:

		case next.found != nil && foundHolds:
			to := next.found
			f.inUse = to
			text := fmt.Sprintf(failoverSwitchSaid, modelNamed(next.failed.model, next.failed.entry), next.failed.cause,
				modelNamed(to.model, to.entry.Name), modelNamed(first.model, first.entry))
			f.say = &failoverSaying{to: modelNamed(to.model, to.entry.Name), text: joinLines(text, said)}
			at := next.failed.at.Format("15:04")
			told = append(told, joinSentences(fmt.Sprintf(failoverSwitchTold, choiceTold(next.failed.entry, next.failed.model), at,
				next.failed.cause, turnNotCompleted(next.failed.source, at), name, choiceTold(to.entry.Name, to.model), choiceTold(first.entry, first.model)), skippedTold))
			logsink.Warn("providers.decision", "%q failed (%s): the identity's turns answer with llm.failover's %q (model %s) from this turn", next.failed.entry, next.failed.cause, to.entry.Name, to.model)
		case next.found == nil && !next.complete:

			logsink.Info("providers.decision", "the check of the later choices in llm.failover did not finish: nothing moves, and the next failure checks them again")
		case next.found == nil:

			f.inUse = nil
			head := "### Model\n"
			if next.failed.pos > 0 {
				head = "### Model changed\n"
			}
			f.say = &failoverSaying{to: firstNow, text: joinLines(head+fmt.Sprintf(failoverExhaustedSaid, modelNamed(first.model, first.entry)), said)}
			at := next.failed.at.Format("15:04")
			told = append(told, joinSentences(fmt.Sprintf(failoverExhaustedTold, choiceTold(next.failed.entry, next.failed.model), at,
				next.failed.cause, turnNotCompleted(next.failed.source, at), name, choiceTold(first.entry, first.model)), skippedTold))
			logsink.Warn("providers.decision", "%q failed (%s) and every later choice in llm.failover failed: the identity's turns answer with the first choice %q", next.failed.entry, next.failed.cause, first.entry)
		}

	}
	if f.inUse != nil && !f.watching && f.back == nil {
		f.watching, startWatch = true, true
	}
	f.mu.Unlock()
	if startWatch && !a.runBackground(a.watchFirstChoice) {
		f.mu.Lock()
		f.watching = false
		f.mu.Unlock()
	}
	for _, text := range told {
		a.failoverNotice(text)
	}
}

func failoverSkipLines(skipped []failoverSkip) (said, told []string) {
	for _, s := range skipped {
		if s.cause == "" {
			continue
		}
		said = append(said, fmt.Sprintf(failoverSkipSaid, modelNamed(s.model, s.entry), s.cause))
		told = append(told, fmt.Sprintf(failoverSkipTold, choiceTold(s.entry, s.model), s.cause))
	}
	return said, told
}

func joinLines(head string, lines []string) string {
	return strings.Join(append([]string{head}, lines...), "\n")
}

func joinSentences(head string, sentences []string) string {
	return strings.Join(append([]string{head}, sentences...), " ")
}

func (a *App) failoverNotice(text string) {
	if a.store == nil {
		return
	}
	id := fmt.Sprintf("failover_%d", time.Now().UTC().UnixNano())
	if err := a.store.AddOutboxNotice(id, "operator", "", text, nil); err != nil {
		logsink.Warn("providers.error", "the operator's notice of a provider move was not recorded: %v", err)
	}
}

type firstChoice struct{ entry, model string }

func (a *App) firstChoiceNames(cfg Config) (firstChoice, string) {
	entry, client := a.activeRuntime()
	model := cfg.LLM.Model
	if client != nil {
		model = client.ModelName()
	}
	return firstChoice{entry: entry.Name, model: model}, modelNamed(model, cfg.LLM.Provider)
}

func (a *App) choiceIs(cfg Config, reg *providerRegistry, rt *failoverRuntime) bool {
	if rt.pos < 1 || rt.pos > len(cfg.LLM.Failover) || cfg.LLM.Failover[rt.pos-1] != rt.choice {
		return false
	}
	cc, entry, err := a.resolveRouteLLM(cfg, reg, rt.choice.Provider, rt.choice.Model)
	return err == nil && entry.Name == rt.entry.Name && cc.Endpoint == rt.endpoint && cc.Model == rt.model
}

func (a *App) firstChoiceIs(cfg Config, reg *providerRegistry, back *failoverBack) bool {
	cc, entry, err := a.resolveLLMConfig(cfg, reg)
	return err == nil && entry.Name == back.entry && cc.Endpoint == back.endpoint && cc.Model == back.model
}

func (a *App) failoverAfter(ctx context.Context, err error, on *failoverRuntime) (string, bool) {
	cause, unavailable := conversation.ProviderUnavailable(ctx, err)
	if !unavailable {
		return "", false
	}
	cfg := a.configSnapshot()
	if len(cfg.LLM.Failover) == 0 {
		return "", false
	}
	failed := failedChoice{source: interaction.TurnSource(ctx), cause: cause, at: time.Now()}
	if on != nil {
		failed.pos, failed.entry, failed.model = on.pos, on.entry.Name, on.model
	} else {
		entry, client := a.activeRuntime()
		failed.entry = entry.Name
		if client != nil {
			failed.model = client.ModelName()
		}
	}
	f := &a.failover
	f.mu.Lock()
	if f.next != nil {
		f.mu.Unlock()
		return cause, true
	}
	p := &failoverProbe{done: make(chan struct{}), gen: f.gen, scope: a.genScopeLocked(), failed: failed}
	f.next = p
	f.mu.Unlock()
	logsink.Warn("providers.decision", "%q failed (%s): the later choices in llm.failover are being checked for the next turn", failed.entry, cause)
	if !a.runBackground(func() { a.proveLaterChoices(cfg, p) }) {
		f.mu.Lock()
		if f.next == p {
			f.next = nil
		}
		f.mu.Unlock()
		close(p.done)
	}
	return cause, true
}

func (a *App) proveLaterChoices(cfg Config, p *failoverProbe) {
	defer close(p.done)
	reg, err := loadExistingProvidersFile(providerFilePath(cfg.SourcePath))
	if err != nil {
		logsink.Warn("providers.decision", "the later choices in llm.failover were not checked: %v", err)
		return
	}
	seen := map[string]bool{}
	if key, ok := a.firstChoiceKey(cfg, reg); ok {
		seen[key] = true
	}
	for i := range cfg.LLM.Failover {
		key, ok := a.choiceKey(cfg, reg, cfg.LLM.Failover[i])
		if i < p.failed.pos {
			if ok {
				seen[key] = true
			}
			continue
		}
		if !a.failoverGenIs(p.gen) {
			logsink.Info("providers.decision", "the configuration changed while the later choices in llm.failover were checked: the check stops")
			return
		}
		if ok && seen[key] {
			logsink.Warn("providers.decision", "llm.failover[%d] (provider %q) skipped: it resolves to a choice already made", i, cfg.LLM.Failover[i].Provider)
			p.skipped = append(p.skipped, failoverSkip{entry: cfg.LLM.Failover[i].Provider, model: cfg.LLM.Failover[i].Model, cause: skipSame})
			continue
		}
		if ok {
			seen[key] = true
		}
		rt, skip := a.proveChoice(p.scope, cfg, reg, i+1, p.gen)
		if rt != nil {
			p.found = rt
			return
		}
		p.skipped = append(p.skipped, skip)
	}
	p.complete = true
}

func (a *App) failoverGenIs(gen uint64) bool {
	a.failover.mu.Lock()
	defer a.failover.mu.Unlock()
	return a.failover.gen == gen
}

func (a *App) choiceKey(cfg Config, reg *providerRegistry, c FailoverChoice) (string, bool) {
	cc, entry, err := a.resolveRouteLLM(cfg, reg, c.Provider, c.Model)
	if err != nil {
		return "", false
	}
	return entry.Name + "\x00" + cc.Model, true
}

func (a *App) firstChoiceKey(cfg Config, reg *providerRegistry) (string, bool) {
	cc, entry, err := a.resolveLLMConfig(cfg, reg)
	if err != nil {
		return "", false
	}
	return entry.Name + "\x00" + cc.Model, true
}

func (a *App) resolvedDuplicate(cfg Config, reg *providerRegistry) error {
	seen := map[string]bool{}
	if key, ok := a.firstChoiceKey(cfg, reg); ok {
		seen[key] = true
	}
	for i, c := range cfg.LLM.Failover {
		key, ok := a.choiceKey(cfg, reg, c)
		if !ok {
			continue
		}
		if seen[key] {
			return fmt.Errorf("llm.failover[%d] (provider %q, model %q) resolves to a choice already made: named twice, or the first choice (llm.provider, llm.model)", i, c.Provider, c.Model)
		}
		seen[key] = true
	}
	return nil
}

func (a *App) proveChoice(scope context.Context, cfg Config, reg *providerRegistry, pos int, gen uint64) (*failoverRuntime, failoverSkip) {
	choice := cfg.LLM.Failover[pos-1]
	skip := failoverSkip{entry: choice.Provider, model: choice.Model}
	cc, entry, err := a.resolveRouteLLM(cfg, reg, choice.Provider, choice.Model)
	if err != nil {

		skip.cause = skipNotListed
		if entryNamed(reg, choice.Provider) != nil || brokenNamed(reg, choice.Provider) != nil {
			skip.cause = skipNotChat
		}
		logsink.Warn("providers.decision", "llm.failover[%d] (provider %q) skipped: %v", pos-1, choice.Provider, err)
		return nil, skip
	}
	skip.entry, skip.model = entry.Name, cc.Model
	if err := usableCredential(cc, entry); err != nil {
		skip.cause = skipNoKey
		logsink.Warn("providers.decision", "llm.failover[%d] (provider %q) skipped: %v", pos-1, choice.Provider, err)
		return nil, skip
	}

	if err := a.windowHoldsIdentity(entry, cc.Model); err != nil {
		skip.cause = skipWindow
		logsink.Warn("providers.decision", "llm.failover[%d] (provider %q, model %s) skipped: %v", pos-1, entry.Name, cc.Model, err)
		return nil, skip
	}
	budget, source := promptBudgetFor(entry, promptCeilingFor(cfg, entry, cc.Model))
	client := a.newLLMClient(cc, budget)
	measured, err := a.probeSubstrateIn(scope, client, cc, entry, reg, cfg.LLM.ProbeTimeoutSeconds)
	if err != nil {
		skip.cause = probeCause(a.lifetime(), err)
		var refused *llm.HTTPError
		if skip.cause == "" && errors.As(err, &refused) && refused.AuthFailure() {
			skip.cause = skipRefused
		}
		logsink.Warn("providers.decision", "llm.failover[%d] (provider %q, model %s) skipped: %v", pos-1, entry.Name, cc.Model, err)
		return nil, skip
	}

	if measured.toolCalls == capNo {
		skip.cause = skipNoTools
		logsink.Warn("providers.decision", "llm.failover[%d] (provider %q, model %s) skipped: %s", pos-1, entry.Name, cc.Model, measured.note)
		return nil, skip
	}
	return &failoverRuntime{pos: pos, choice: choice, entry: entry, model: cc.Model, endpoint: cc.Endpoint,
		client: client, budget: budget, source: source, gen: gen}, skip
}

func probeCause(ctx context.Context, err error) string {
	if cause, ok := conversation.ProviderUnavailable(ctx, err); ok {
		return cause
	}
	if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return conversation.ProviderUnreached
	}
	return ""
}

func (a *App) watchFirstChoice() {
	f := &a.failover
	for {
		f.mu.Lock()
		if f.inUse == nil || f.back != nil || a.lifetime().Err() != nil {
			f.watching = false
			f.mu.Unlock()
			return
		}
		beat, tries, gen, scope, retryWake, onWait := f.beat, f.tries, f.gen, a.genScopeLocked(), a.retryWakeLocked(), f.onRetryWait
		f.mu.Unlock()
		if beat <= 0 {
			beat = a.watcherInterval()
		}
		cfg := a.configSnapshot()
		wait := refusedRetryWait(tries+1, beat, max(cfg.LLM.refusedRetryMax(), beat))
		if onWait != nil {
			onWait(wait)
		}
		timer := time.NewTimer(wait)
		select {
		case <-a.lifetime().Done():
			timer.Stop()
			f.mu.Lock()
			f.watching = false
			f.mu.Unlock()
			return
		case <-scope.Done():
			timer.Stop()
			continue
		case <-retryWake:
			timer.Stop()
			continue
		case <-timer.C:
		}

		f.mu.Lock()
		moved := f.gen != gen || f.inUse == nil
		f.mu.Unlock()
		if moved {
			continue
		}
		cfg = a.configSnapshot()
		back, err := a.proveFirstChoice(scope, cfg, gen)
		f.mu.Lock()
		if err == nil && f.gen == gen && f.inUse != nil {
			f.back, f.watching = back, false
			f.mu.Unlock()
			logsink.Info("providers.decision", "the first choice %q answered a probe: the identity's next turn answers with it", back.entry)
			return
		}
		if err != nil && scope.Err() == nil {
			f.tries++
		}
		f.mu.Unlock()
		if err != nil {
			logsink.Info("providers.decision", "the first choice still does not answer: %v", err)
		}
	}
}

func (a *App) proveFirstChoice(scope context.Context, cfg Config, gen uint64) (*failoverBack, error) {
	reg, err := loadExistingProvidersFile(providerFilePath(cfg.SourcePath))
	if err != nil {
		return nil, err
	}
	cc, entry, err := a.resolveLLMConfig(cfg, reg)
	if err != nil {
		return nil, err
	}
	budget, _ := promptBudgetFor(entry, promptCeilingFor(cfg, entry, cc.Model))
	if _, err := a.probeSubstrateIn(scope, a.newLLMClient(cc, budget), cc, entry, reg, cfg.LLM.ProbeTimeoutSeconds); err != nil {
		return nil, err
	}
	return &failoverBack{gen: gen, entry: entry.Name, endpoint: cc.Endpoint, model: cc.Model}, nil
}

func (a *App) failoverServed(on *failoverRuntime) {
	if on != nil {
		return
	}
	a.failover.mu.Lock()
	a.failover.tries = 0
	a.failover.mu.Unlock()
}
