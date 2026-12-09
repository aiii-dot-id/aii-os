package conversation

import (
	"context"
	"fmt"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
)

type LLMClient interface {
	Chat(ctx context.Context, messages []llm.Message, opts llm.ChatOptions) (*llm.Response, error)
}

type toolWithholder interface {
	WithheldTools(defs []llm.ToolDefinition) (offered []llm.ToolDefinition, withheld []string)
}

func toolNotOffered(name string) string {
	return declare("%s is not offered this turn: the model provider would not accept its definition", name)
}

type Observation struct {
	Image                                  *llm.Image
	DurationMS                             *int64
	LedgerSeq                              uint64
	WorkSession, SessionReason, ReasonCode string
	Text                                   string
	Failed                                 bool

	Cancelled bool

	Refused   bool
	Truncated bool

	HostNote string

	Foreign, Trailer string

	EndTurn bool

	EndTurnAnswer string

	ExitStatus *int
}

type ToolExecutor interface {
	Execute(ctx context.Context, call llm.ToolCall) Observation
}

type ParallelSafeExecutor interface {
	ParallelSafe(call llm.ToolCall) bool
}

type ToolDefiner interface {
	ToolDefinitions(turn Checkpoint) []llm.ToolDefinition
}

type Checkpoint struct {
	Calls              limits.Ceiling
	GraceRounds, Slack int
}

func (c Checkpoint) declaredLimit(p int) int {
	if p > math.MaxInt/c.Slack {
		return math.MaxInt
	}
	return p * c.Slack
}

type shownKey struct{}

func withShown(ctx context.Context, defs []llm.ToolDefinition) context.Context {
	names := make(map[string]bool, len(defs))
	for _, d := range defs {
		names[d.Function.Name] = true
	}
	return context.WithValue(ctx, shownKey{}, names)
}

func ShownThisTurn(ctx context.Context, name string) (shown, inTurn bool) {
	names, ok := ctx.Value(shownKey{}).(map[string]bool)
	return names[name], ok
}

type Transcript interface {
	RecordToolStart(turnID string, ordinal int, callID, tool, args, model string) error

	RecordToolDone(turnID string, ordinal int, tool, args string, obs Observation) error
	TranscriptResultExcerptLimit() int
}

type durableToolTranscript interface {
	RecordToolDoneDurable(turnID string, ordinal int, tool, args string, obs Observation) (bool, error)
}

type requestToolTranscript interface {
	RecordToolStartOfRequest(turnID string, ordinal int, callID, tool, args, model string, request interaction.RequestFacts) error
}

type durableStartToolTranscript interface {
	RecordToolStartDurable(turnID string, ordinal int, callID, tool, args, model string, request *interaction.RequestFacts) (bool, error)
}

type Emitter interface {
	EmitToolEvent(kind, name, args string)
}

type ReplyEmitter interface {
	ReplyText(call int, piece string)
	ReplyEnded(call int, taken, withdrawn string)
}

type replyObserverKey struct{}

func WithReplyObserver(ctx context.Context, re ReplyEmitter) context.Context {
	if re == nil {
		return ctx
	}
	return context.WithValue(ctx, replyObserverKey{}, re)
}

func ReplyObserverFrom(ctx context.Context) ReplyEmitter {
	re, _ := ctx.Value(replyObserverKey{}).(ReplyEmitter)
	return re
}

const (
	WithdrawnStopped    = "stopped"
	WithdrawnProvider   = "provider"
	WithdrawnAskedAgain = "asked again"
)

type Steering interface {
	DrainSteering() []Steered
}

type Steered struct {
	Words string
	By    SteeredBy
}

type SteeredBy int

const (
	BySomeone SteeredBy = iota

	ByOperatorTyped

	ByOperatorAnswer
)

type Config struct {
	MaxIterations       limits.Ceiling
	MaxToolResultChars  int
	ContextBudgetTokens int

	HistoryChunk int

	ContextBudgetFallback bool
	ThinkingBudget        int

	ToolSchemaRefusals int

	WallFact func(callable []llm.ToolDefinition) string

	TurnTokenBudget limits.Ceiling

	TurnTime time.Duration

	PredictedThisTurn func() (remaining, ordinal int)

	ReflectEvery func(ctx context.Context) int

	Checkpoint Checkpoint

	ReplaySafe func(call llm.ToolCall) bool

	ImagesRefused func(ctx context.Context, refusal error, answered bool)

	BeforeFirstCall func() error

	ThinkingKept func() bool

	MaxToolCalls limits.Ceiling

	WrapUpAtCallLimit bool
}

const (
	callLimitResult = "not executed: this turn's call limit (%d) is reached"
	callLimitLine   = "This turn reached its limit of %d tool calls and was finished without further tools. Ask again to continue."
)

type Bounds struct {
	Rounds, TurnTokens, Calls limits.Ceiling

	TurnTime   time.Duration
	Checkpoint Checkpoint

	ToolResultChars int
}

type UnsetBound string

func (e UnsetBound) Error() string {
	return "conversation: " + string(e) + " is not set — the caller names every limit a turn is held to, and the loop holds no default of its own"
}

func (c Config) unset() error {
	for _, f := range []struct {
		name string
		zero bool
	}{
		{"MaxIterations", c.MaxIterations.IsZero()},
		{"TurnTokenBudget", c.TurnTokenBudget.IsZero()},
		{"MaxToolCalls", c.MaxToolCalls.IsZero()},
		{"Checkpoint.Calls", c.Checkpoint.Calls.IsZero()},
		{"Checkpoint.GraceRounds", c.Checkpoint.GraceRounds <= 0},
		{"Checkpoint.Slack", c.Checkpoint.Slack <= 0},
		{"ToolSchemaRefusals", c.ToolSchemaRefusals <= 0},
		{"MaxToolResultChars", c.MaxToolResultChars <= 0},
	} {
		if f.zero {
			return UnsetBound(f.name)
		}
	}
	return nil
}

type CallReasoning struct {
	Call  int
	Model string
	Text  string

	Account bool
}

type RecordedActionRef struct {
	Tool            string
	Ordinal         int
	TurnID          string
	Outcome         string
	StartRecorded   bool
	RecordedDurable bool
}

type Result struct {
	Spoken    string
	FinalText string
	ModelID   string
	Usage     TurnUsage

	Notes []string

	StatusLine string

	RefusedCalls int

	CallsDone int

	ContractErr error

	Reasoning []CallReasoning

	Interrupted string

	Unanswered []string

	InterruptedActions []RecordedActionRef

	ContinuedAtCap bool

	ContinuedAtUndeclaredCap bool

	ContinuedAtRounds bool

	ContinuedAtPressure bool

	ContinuedAtTimeFence bool

	ContinuedAtTokenBudget bool

	Yielded bool

	RoundsUsed int

	ToolCallsUsed int

	ToolCallsEmitted int

	ToolCallCoverageComplete bool

	ExhaustedBudget bool

	ExhaustedCallBudget bool

	budgetLine string
}

func (r Result) NothingContinues(why string) []string {
	notes := slices.Clone(r.Notes)
	if i := slices.Index(notes, r.budgetLine); r.budgetLine != "" && i >= 0 {
		notes[i] = declare("This turn ended at its budget after %d tool calls. Nothing continues by itself: %s. Ask again to continue.", r.ToolCallsUsed, why)
	}
	return notes
}

func (r Result) Delivered() []string {
	return slices.DeleteFunc(slices.Clone(r.Notes), func(n string) bool { return r.budgetLine != "" && n == r.budgetLine })
}

func (r Result) Said() string {
	return strings.Join(slices.DeleteFunc(append([]string{r.Spoken}, r.Notes...), func(s string) bool { return s == "" }), "\n\n")
}

type TurnUsage struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int

	CachedPromptTokens int
	CacheWriteTokens   int
	CacheWrite5mTokens int
	CacheWrite1hTokens int
	CacheReadReports   int
	CacheWriteReports  int
	UnknownAttempts    int
	Calls              int
	Silent             int
}

func (t TurnUsage) Complete() bool { return t.Calls > 0 && t.Silent == 0 && t.UnknownAttempts == 0 }

func (t TurnUsage) unreported() string {
	s := ""
	if t.Silent > 0 {
		s = fmt.Sprintf(", %d of them unreported", t.Silent)
	}
	if t.UnknownAttempts > 0 {
		s += fmt.Sprintf(", %d lost attempt(s) uncounted", t.UnknownAttempts)
	}
	return s
}

func (t *TurnUsage) failed(err error) {
	t.UnknownAttempts += llm.UnknownAttempts(err)
	t.Calls++
	t.Silent++
}

func (t *TurnUsage) add(u llm.Usage) {
	t.Calls++
	t.UnknownAttempts += u.UnknownAttempts
	if !u.Reported {
		t.Silent++
		return
	}
	t.PromptTokens += u.PromptTokens
	t.CompletionTokens += u.CompletionTokens
	t.TotalTokens += u.TotalTokens
	t.CachedPromptTokens += u.CachedPromptTokens
	t.CacheWriteTokens += u.CacheWriteTokens
	t.CacheWrite5mTokens += u.CacheWrite5mTokens
	t.CacheWrite1hTokens += u.CacheWrite1hTokens
	if u.CacheReadReported {
		t.CacheReadReports++
	}
	if u.CacheWriteReported {
		t.CacheWriteReports++
	}
}

func reportedTotal(u llm.Usage) string {
	if !u.Reported {
		return "not reported"
	}
	return fmt.Sprint(u.TotalTokens)
}

func OneCall(u llm.Usage) TurnUsage {
	var t TurnUsage
	t.add(u)
	return t
}

type Loop struct {
	llm        LLMClient
	tools      ToolExecutor
	defs       ToolDefiner
	transcript Transcript
	emit       Emitter
	cfgMu      sync.RWMutex
	cfg        Config
	steer      Steering

	now func() time.Time
}

func (l *Loop) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

func New(l LLMClient, ex ToolExecutor, d ToolDefiner, tr Transcript, em Emitter, cfg Config) *Loop {
	if cfg.ContextBudgetTokens <= 0 {
		cfg.ContextBudgetTokens = llm.DefaultContextBudgetTokens
	}
	return &Loop{llm: l, tools: ex, defs: d, transcript: tr, emit: em, cfg: cfg}
}

func (l *Loop) SetSteering(s Steering) {
	l.cfgMu.Lock()
	defer l.cfgMu.Unlock()
	l.steer = s
}

func (l *Loop) steering() Steering {
	l.cfgMu.RLock()
	defer l.cfgMu.RUnlock()
	return l.steer
}

func (l *Loop) SetModelLimits(contextBudgetTokens, thinkingBudget int) {
	l.cfgMu.Lock()
	defer l.cfgMu.Unlock()
	if contextBudgetTokens == 0 {
		contextBudgetTokens = llm.DefaultContextBudgetTokens
	}
	l.cfg.ContextBudgetTokens = contextBudgetTokens
	l.cfg.ThinkingBudget = thinkingBudget
}

func (l *Loop) SetTurnBounds(b Bounds) error {
	l.cfgMu.Lock()
	defer l.cfgMu.Unlock()
	next := l.cfg
	next.MaxIterations, next.TurnTokenBudget, next.MaxToolCalls, next.Checkpoint, next.MaxToolResultChars = b.Rounds, b.TurnTokens, b.Calls, b.Checkpoint, b.ToolResultChars
	next.TurnTime = b.TurnTime
	for _, f := range []struct {
		name string
		zero bool
	}{
		{"Rounds", b.Rounds.IsZero()}, {"TurnTokens", b.TurnTokens.IsZero()}, {"Calls", b.Calls.IsZero()},
		{"Checkpoint.Calls", b.Checkpoint.Calls.IsZero()}, {"Checkpoint.GraceRounds", b.Checkpoint.GraceRounds <= 0}, {"Checkpoint.Slack", b.Checkpoint.Slack <= 0},
		{"ToolResultChars", b.ToolResultChars <= 0},
	} {
		if f.zero {
			return UnsetBound(f.name)
		}
	}
	l.cfg = next
	return nil
}

func (l *Loop) SetToolSchemaRefusals(n int) error {
	if n <= 0 {
		return UnsetBound("ToolSchemaRefusals")
	}
	l.cfgMu.Lock()
	defer l.cfgMu.Unlock()
	l.cfg.ToolSchemaRefusals = n
	return nil
}

func (l *Loop) SetContextBudgetFallback(fallback bool) {
	l.cfgMu.Lock()
	defer l.cfgMu.Unlock()
	l.cfg.ContextBudgetFallback = fallback
}

func (l *Loop) ContextBudgetFallback() bool {
	l.cfgMu.RLock()
	defer l.cfgMu.RUnlock()
	return l.cfg.ContextBudgetFallback
}

func (l *Loop) Run(ctx context.Context, systemPrompt string, history []llm.Message) (Result, error) {
	return l.RunSystem(ctx, llm.Message{Role: "system", Content: systemPrompt}, history, 0)
}

func (l *Loop) RunSystem(ctx context.Context, system llm.Message, history []llm.Message, omittedHistory int) (Result, error) {
	return l.RunTurn(ctx, system, history, omittedHistory, "")
}

func (l *Loop) RunTurn(ctx context.Context, system llm.Message, history []llm.Message, omittedHistory int, facts string) (Result, error) {
	t, err := l.newTurn(ctx, system, history, omittedHistory, facts)
	if err != nil {
		return Result{}, err
	}

	softCapFinal := -1
	yielded := false
	continuedAtCap := false
	continuedAtUndeclaredCap := false
	continuedAtRounds := false
	checkpointByRounds := false
	checkpointDeclared := false
	continuedAtPressure := false
	continuedAtTokenBudget := false
	continuedAtTimeFence := false
	exhaustedBudget := false
	exhaustedCallBudget := false
	budgetLine := ""

	checkpointLine := func() string {
		if checkpointByRounds {
			return declare("This turn ended at its checkpoint after %d tool calls, before its limit of %d rounds; the work continues automatically in a fresh turn.", t.toolCallsSoFar, t.cfg.MaxIterations.N)
		}
		if !checkpointDeclared {
			return declare("This turn ended at its undeclared tool-call checkpoint after %d tool calls; the work continues automatically in a fresh turn.", t.toolCallsSoFar)
		}
		return declare("This turn ended at its declared budget after %d tool calls; the work continues automatically in a fresh turn.", t.toolCallsSoFar)
	}

	endsAtCheckpoint := func() {
		if softCapFinal < 0 {
			return
		}
		continuedAtCap = !checkpointByRounds
		continuedAtUndeclaredCap = !checkpointByRounds && !checkpointDeclared
		continuedAtRounds = checkpointByRounds
		budgetLine = checkpointLine()
		t.notes = append(t.notes, budgetLine)
	}

	silentSpent := 0
	degenNudged := false
	truncated := false
	for i := 0; t.cfg.MaxIterations.Allows(i); i++ {
		fenceLine, byTime, err := t.beginRound(i, silentSpent)
		if err != nil {
			return t.fail(err)
		}
		if fenceLine != "" {
			budgetLine = fenceLine
			continuedAtTimeFence, continuedAtTokenBudget = byTime, !byTime
			break
		}
		pressureLine, err := t.fitRound(i)
		if err != nil {
			return t.fail(err)
		}
		if pressureLine != "" {
			budgetLine, continuedAtPressure = pressureLine, true
			break
		}
		reply, err := t.askRound(i, truncated)
		if err != nil {
			return t.fail(err)
		}
		silentSpent += reply.estimatedTokens
		truncated = truncated || reply.markedTruncated
		disposition, err := t.classifyReply(reply.choice, reply.modelID, degenNudged)
		if err != nil {
			return t.fail(err)
		}
		if disposition == replyEndsTurn {
			endsAtCheckpoint()
			break
		}
		if disposition == replyNeedsRetry {
			degenNudged = true
			continue
		}

		batch, err := t.executeRoundBatch(reply.choice, reply.modelID)
		if err != nil {
			return t.fail(err)
		}
		yielded = batch.yielded
		if batch.exhaustedCallBudget {
			exhaustedCallBudget = true
			break
		}
		softCapFinal, checkpointByRounds, checkpointDeclared = t.armAndWarn(i, softCapFinal, checkpointByRounds, checkpointDeclared)
		t.appendRoundBoundary(i, softCapFinal, yielded)
		end, err := t.finishRoundIfDue(i, softCapFinal, checkpointByRounds, checkpointDeclared, batch, checkpointLine)
		if err != nil {
			return t.fail(err)
		}
		if end.budgetLine != "" {
			continuedAtCap, continuedAtUndeclaredCap, continuedAtRounds = end.continuedAtCap, end.continuedAtUndeclaredCap, end.continuedAtRounds
			exhaustedBudget, budgetLine = end.exhaustedBudget, end.budgetLine
			break
		}
	}

	result := Result{Spoken: strings.Join(t.spoken, "\n\n"), Notes: t.notes, FinalText: t.finalText, ModelID: t.modelID, Usage: t.turnUsage, StatusLine: t.lastStatus, RefusedCalls: t.callsRefused, CallsDone: t.callsOK + t.callsFailed, ContinuedAtCap: continuedAtCap, ContinuedAtUndeclaredCap: continuedAtUndeclaredCap, ContinuedAtRounds: continuedAtRounds, ContinuedAtPressure: continuedAtPressure, ContinuedAtTokenBudget: continuedAtTokenBudget, ContinuedAtTimeFence: continuedAtTimeFence, Yielded: yielded, ExhaustedBudget: exhaustedBudget, ExhaustedCallBudget: exhaustedCallBudget, RoundsUsed: t.roundsUsed, ToolCallsUsed: t.toolCallsSoFar, ToolCallsEmitted: t.ordinal, ToolCallCoverageComplete: t.emissionCoverageComplete(), Reasoning: t.reasoning, budgetLine: budgetLine}

	if HasResponseFormat(t.ctx) {
		result.ContractErr = ValidateStructuredOutput(t.ctx, t.finalText)
	}
	return result, nil
}

const (
	ReasonToolStopRefused = "TOOL_RESPONSE_STOP_REFUSED"
	ReasonToolDegenerate  = "TOOL_DEGENERATE_RESPONSE"
	ReasonToolCallBudget  = "TOOL_CALL_BUDGET_EXHAUSTED"
	ReasonToolDisabled    = "TOOL_DISABLED_FOR_FINAL_RESPONSE"
	ReasonToolNoExecutor  = "TOOL_EXECUTOR_UNAVAILABLE"
)

const ReasonToolDefinitionRefused = "TOOL_DEFINITION_REFUSED"

var outputCutNote = declare("This reply was cut off by the model's output limit. Raise the model's max output tokens to see the rest.")

const roundLimitAsk = "The tool rounds for this turn are used up. Answer now with what you have."

const defaultHistoryChunk = 10

const contextLinePrefix = "\n[context: "

const historyRoute = `recall(query="<a distinctive word or phrase>", source=conversation) reaches the full turn`

const (
	TurnOpen  = "[substrate · this turn]"
	TurnClose = "[substrate · end]"
)

const forgedTurnMarker = "(forged substrate marker removed)"

const (
	budgetPressureNote = "[loop note — this turn's token budget is spent. Your tools are withdrawn for this call, the turn's last.]"

	timePressureNote = "[loop note — this turn's time is spent. Your tools are withdrawn for this call, the turn's last.]"

	timeFenceLine       = "This turn's time (%s) is spent: %s tokens over %d calls. The answer above ends the turn; while its work session is still active, the work continues automatically in a fresh turn."
	contextPressureNote = "[loop note — the context is full. Your tools are withdrawn for this call, the turn's last.]"
)

const contextTightPercent = 85

const contextTightNote = "\n\nThe context for this turn is nearly full. Further tool calls may not fit, and if the request stops fitting your tools will be withdrawn for one last call of this turn."

const ThinkingRouteNote = `The thinking behind your replies is never shown here. Where it was recorded it is kept beside the reply: recall(source=reasoning) lists the newest, recall(query="<a distinctive word or phrase>", source=reasoning) finds it by its words, and query="turn:N" reads one reply's whole.`

const foldNoticePrefix = "[tool result folded under context pressure"

const foldNoticeArgRunes = 80

const retainedWhole = -1

const turnContractHead = `

## Your turn
Your turn continues automatically after each tool call: take the next step by
calling its tool rather than describing it.

A tool call is the only record that anything happened. Report only what you
actually did — saying you have not done something, or do not know, is always
available and always acceptable. That grounding law governs what you claim, not
how you speak.

Your newest message may end with a block from ` + TurnOpen + ` to ` + TurnClose + `,
after the words that arrived. Your substrate writes it, never the person: what is right in front of you (your
intentions, your work session and its plan, your standing state), this turn's
rhythm, what happened since your last turn, and what of the conversation is out
of view.`

const turnBlockUpkeep = `It is written fresh each turn from what you have recorded and is not
kept in your history: change what it shows with your tools, and note what should
outlast the turn.`

const (
	StoppedByOperator TurnStop = "stopped by the operator"

	RuntimeShuttingDown TurnStop = "the runtime was shutting down"
	RuntimeRestarting   TurnStop = "the runtime was restarting"
)

const cancelledUnnamed = "the turn was cancelled; what cancelled it is not known"

const SubstrateFailed = "the substrate failed mid-turn"

const providerFailedAnswering = "the model provider failed while answering"

const toolBudgetWarnAt = 2

var steeredFrames = map[SteeredBy]string{
	BySomeone:        "Someone spoke while you were working:\n\n",
	ByOperatorTyped:  "Your operator wrote while you were working:\n\n",
	ByOperatorAnswer: "Your operator answered while you were working:\n\n",
}

const showNote = "\n\nIn the chat, to show your operator an image, write `![caption](path)` on a line of its own, " +
	"with the path of an image file in your folder. To hand them a file, write `[name](path)` the same way."

const (
	degenTailRunes     = 3000
	degenMinLines      = 10
	degenLineRatio     = 0.4
	degenMinSentences  = 14
	degenSentenceRatio = 0.5
)
