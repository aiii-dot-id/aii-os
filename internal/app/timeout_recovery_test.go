package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/conversation"
	"github.com/aiii-dot-id/aii-os/internal/interaction"
	"github.com/aiii-dot-id/aii-os/internal/limits"
	"github.com/aiii-dot-id/aii-os/internal/llm"
	"github.com/aiii-dot-id/aii-os/internal/tools"
)

type passableDeadline struct {
	context.Context
	done    chan struct{}
	once    sync.Once
	bounded atomic.Bool
}

func newPassableDeadline(t *testing.T) *passableDeadline {
	d := &passableDeadline{Context: t.Context(), done: make(chan struct{})}
	bound := time.AfterFunc(2*time.Minute, func() { d.passBy(true) })
	t.Cleanup(func() { bound.Stop() })
	return d
}

func (d *passableDeadline) pass() { d.passBy(false) }
func (d *passableDeadline) passBy(bound bool) {
	d.once.Do(func() { d.bounded.Store(bound); close(d.done) })
}
func (d *passableDeadline) Done() <-chan struct{} { return d.done }
func (d *passableDeadline) Deadline() (time.Time, bool) {
	return time.Time{}, false
}
func (d *passableDeadline) Err() error {
	select {
	case <-d.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

const timeoutCheckpoint = "timeout checkpoint — continuation 1"

func TestATimedOutResidentTurnResumesRecordedWork(t *testing.T) {
	for _, mode := range []string{"request_no_work", "request_work", "turn_deadline", "turn_deadline_between_calls"} {
		t.Run(mode, func(t *testing.T) {
			work := mode != "request_no_work"
			passAtTurn := mode == "turn_deadline" || mode == "turn_deadline_between_calls"
			a, _ := dispatchApp(t)
			obs := &contScript{}
			obs.logOnFailure(t)
			turn := newPassableDeadline(t)
			abort := make(chan struct{})
			var mu sync.Mutex
			originals, heldContinuation := 0, false
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				body := string(b)
				obs.addAt(r.URL.Path, body)
				w.Header().Set("Content-Type", "application/json")
				hold := func() {
					if strings.Contains(body, timeoutCheckpoint) {
						mu.Lock()
						heldContinuation = true
						mu.Unlock()
					}
					select {
					case <-r.Context().Done():
					case <-abort:
					}
				}
				if strings.Contains(body, timeoutCheckpoint) {
					fmt.Fprint(w, textReply("Recovered the unfinished request"))
					return
				}
				mu.Lock()
				originals++
				n := originals
				mu.Unlock()
				switch {
				case n == 1 && mode == "turn_deadline_between_calls":
					fmt.Fprint(w, callReply("I am checking the existing work",
						toolCall("once", "work", `{"action":"start","description":"timeout recovery fixture"}`),
						toolCall("pass", "fixture_turn_deadline", `{}`)))
				case n == 1 && work:
					fmt.Fprint(w, callReply("I am checking the existing work", toolCall("once", "work", `{"action":"start","description":"timeout recovery fixture"}`)))
				case n == 1:
					hold()
				default:
					if mode == "turn_deadline" {
						turn.pass()
					}
					hold()
				}
			}))

			t.Cleanup(srv.Close)
			t.Cleanup(func() { stopApp(t, a) })
			t.Cleanup(func() { turn.pass(); close(abort) })
			if mode == "turn_deadline_between_calls" {
				a.toolReg.Register(&fixtureTool{name: "fixture_turn_deadline", run: func(ctx context.Context) (tools.Result, error) {

					turn.pass()
					select {
					case <-ctx.Done():
						return tools.Result{Output: "ok"}, nil
					case <-time.After(10 * time.Second):
						return tools.Result{}, errors.New("the passed deadline never reached the turn's tool call")
					}
				}})
			}
			timeout := 1
			var ctx context.Context = turn
			if passAtTurn {
				timeout = 600
			} else {
				c, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				defer cancel()
				ctx = c
			}
			a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "fake", MaxOutputTokens: 4096, Retries: -1, TimeoutSeconds: timeout, NoStream: true}))
			if e := a.acquireTurn(ctx); e != nil {
				t.Fatal(e)
			}
			if _, e := a.observeChat(ctx, "Finish this request", func(string, string, string) {}); !errors.Is(e, context.DeadlineExceeded) {
				t.Fatalf("original timeout must remain a failure: %v", e)
			}
			if turn.bounded.Load() {
				t.Fatal("the turn never reached the point its deadline is passed at; the test's two-minute bound ended it")
			}

			waitFor(t, "automatic timeout recovery", func() bool {
				mu.Lock()
				held := heldContinuation
				mu.Unlock()
				if held {
					t.Fatal("the recovery's request was held as the original turn's")
				}
				var n int
				e := a.store.DB().QueryRow(`SELECT COUNT(*) FROM conversations WHERE role='resident' AND content='Recovered the unfinished request'`).Scan(&n)
				if e != nil || a.TurnActive() {
					return false
				}
				if work {
					return n == 1 && resumesOnOf(t, a) == "word"
				}
				return n == 1
			})
			reqs := obs.snapshot()
			want, recovery := 2, 1
			switch mode {
			case "request_work", "turn_deadline":
				want, recovery = 3, 2
			}
			if len(reqs) != want {
				t.Fatalf("requests=%d want%d", len(reqs), want)
			}
			for i, r := range reqs {
				if strings.Contains(r, timeoutCheckpoint) != (i == recovery) {
					t.Fatalf("request %d of %d: only the recovery's (%d) carries the checkpoint", i+1, len(reqs), recovery+1)
				}
			}
			last := reqs[recovery]
			if !strings.Contains(last, timeoutCheckpoint) || !strings.Contains(last, "completed tool calls are not to be replayed") {
				t.Fatal("recovery lacks scoped timeout instruction")
			}
			if work {
				if !strings.Contains(last, "I am checking the existing work") || strings.Count(last, "[the reply above is incomplete — the turn ran out of time]") != 1 {
					t.Fatal("partial history or cause missing")
				}
				var n int
				if e := a.store.DB().QueryRow(`SELECT COUNT(*) FROM work_sessions WHERE description='timeout recovery fixture'`).Scan(&n); e != nil || n != 1 {
					t.Fatalf("work creation repeated: %d %v", n, e)
				}
				var partialID string
				if e := a.store.DB().QueryRow(`SELECT id FROM conversations WHERE role='resident' AND content='I am checking the existing work'`).Scan(&partialID); e != nil || partialID == "" {
					t.Fatalf("partial reply row lookup failed: id=%q err=%v", partialID, e)
				}
				var totalInterrupted int
				if e := a.store.DB().QueryRow(`SELECT COUNT(*) FROM conversations WHERE kind='notice' AND json_extract(details,'$.reason_code')='interrupted'`).Scan(&totalInterrupted); e != nil || totalInterrupted != 1 {
					t.Fatalf("interrupted notice count=%d %v", totalInterrupted, e)
				}
				var markerContent, relatedID string
				if e := a.store.DB().QueryRow(`SELECT content, related_id FROM conversations WHERE kind='notice' AND json_extract(details,'$.reason_code')='interrupted'`).Scan(&markerContent, &relatedID); e != nil {
					t.Fatalf("interrupted notice read failed: %v", e)
				}
				if relatedID != partialID {
					t.Fatalf("interrupted notice related_id=%q, want partial reply %q", relatedID, partialID)
				}
				lines := strings.Split(markerContent, "\n")
				if len(lines) != 2 || lines[0] != "[the reply above is incomplete — the turn ran out of time]" {
					t.Fatalf("interrupted notice lines=%q, want exact cause line + bounded action reference", markerContent)
				}
				const actionPrefix = "[interrupted turn state-changing tool calls — host recorder references only, raw tool output omitted; inspect state or the record before acting again: "
				if !strings.HasPrefix(lines[1], actionPrefix) || !strings.HasSuffix(lines[1], "]") {
					t.Fatalf("unexpected action reference line: %q", lines[1])
				}
				actionBody := strings.TrimSuffix(strings.TrimPrefix(lines[1], actionPrefix), "]")
				if mode == "turn_deadline_between_calls" {
					bothRe := regexp.MustCompile(`^work \(#1, ref=(tool_result_[0-9a-z_]+), recorded_outcome=succeeded — recorded completion only, not verified external effect\); fixture_turn_deadline \(#2, ref=(tool_result_[0-9a-z_]+), recorded_outcome=succeeded — recorded completion only, not verified external effect\)$`)
					m := bothRe.FindStringSubmatch(actionBody)
					if len(m) != 3 {
						t.Fatalf("expected exact ordered work (#1) and fixture_turn_deadline (#2) action body in %q", actionBody)
					}
					workRec, ok := resolveInteractionByID(t, a.store, m[1])
					if !ok || workRec.Kind != interaction.ToolResult || workRec.Details.Tool != "work" || workRec.Details.Ordinal != 1 || string(workRec.Outcome) != "succeeded" {
						t.Fatalf("resolved work action ref %q mismatch: ok=%v rec=%+v", m[1], ok, workRec)
					}
					fixRec, ok := resolveInteractionByID(t, a.store, m[2])
					if !ok || fixRec.Kind != interaction.ToolResult || fixRec.Details.Tool != "fixture_turn_deadline" || fixRec.Details.Ordinal != 2 || string(fixRec.Outcome) != "succeeded" {
						t.Fatalf("resolved fixture_turn_deadline ref %q mismatch: ok=%v rec=%+v", m[2], ok, fixRec)
					}
				} else {
					oneRe := regexp.MustCompile(`^work \(#1, ref=(tool_result_[0-9a-z_]+), recorded_outcome=succeeded — recorded completion only, not verified external effect\)$`)
					m := oneRe.FindStringSubmatch(actionBody)
					if len(m) != 2 {
						t.Fatalf("expected exact single work (#1) action body in %s, got %q", mode, actionBody)
					}
					workRec, ok := resolveInteractionByID(t, a.store, m[1])
					if !ok || workRec.Kind != interaction.ToolResult || workRec.Details.Tool != "work" || workRec.Details.Ordinal != 1 || string(workRec.Outcome) != "succeeded" {
						t.Fatalf("resolved work action ref %q mismatch: ok=%v rec=%+v", m[1], ok, workRec)
					}
				}
			}
			a.turn.mu.Lock()
			chain := a.turn.contChain
			a.turn.mu.Unlock()
			if chain != 0 {
				t.Fatalf("natural reply did not reset chain:%d", chain)
			}
		})
	}
}

func TestTimeoutRecoveryHonorsStopsRecordingAndConfiguration(t *testing.T) {
	for _, name := range []string{"operator_stop", "unnamed_cancel", "not_recorded", "other_error", "disabled", "bound", "timer_owner", "unknown_source", "constrained", "shutdown"} {
		t.Run(name, func(t *testing.T) {
			a, _ := dispatchApp(t)
			defer stopApp(t, a)
			ctx := withTurnSource(t.Context(), turnSourceOperator)
			e := error(context.DeadlineExceeded)
			kept := true
			switch name {
			case "operator_stop":
				c, cancel := context.WithCancelCause(ctx)
				cancel(conversation.StoppedByOperator)
				ctx = c
			case "unnamed_cancel":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case "constrained":
				names := []string{}
				var x error
				ctx, x = conversation.WithRequestOptions(ctx, conversation.RequestOptions{AllowedTools: &names})
				if x != nil {
					t.Fatal(x)
				}
			case "shutdown":
				a.bgCancel()
			case "timer_owner":
				ctx = withTurnSource(ctx, turnSourceTimer)
			case "unknown_source":
				ctx = withTurnSource(ctx, "")
			case "not_recorded":
				kept = false
			case "other_error":
				e = errors.New("fixture non-timeout")
			case "disabled":
				off := false
				a.cfgMu.Lock()
				a.cfg.Agency.TurnContinuation = &off
				a.cfgMu.Unlock()
			case "bound":
				a.turn.mu.Lock()
				a.turn.contChain = continuationsSetting.value(a.configSnapshot()).N
				a.turn.mu.Unlock()
			}
			a.resumeTimedOutTurn(ctx, e, kept)
			a.turn.mu.Lock()
			chain := a.turn.contChain
			a.turn.mu.Unlock()
			if name != "bound" && chain != 0 {
				t.Fatalf("refused recovery incremented chain:%d", chain)
			}

			var n int
			if err := a.store.DB().QueryRow(`SELECT COUNT(*) FROM conversations WHERE content LIKE '[timeout checkpoint%'`).Scan(&n); err != nil || n != 0 {
				t.Fatalf("unexpected recovery:%d %v", n, err)
			}
			if name == "disabled" || name == "bound" {
				if got := outboxReply(t, a, "continuation_timeout_"); !strings.Contains(got, "Nothing continues by itself:") {
					t.Fatalf("missing visible stand-down: %q", got)
				}
			}
		})
	}
}

func TestTimeoutRecoveryDoesNotTakeOverDifferentWork(t *testing.T) {
	for _, target := range []string{"", "ws_missing", "ws_old"} {
		t.Run("target_"+target, func(t *testing.T) {
			a, _ := dispatchApp(t)
			defer stopApp(t, a)
			if target == "ws_old" {
				if e := a.store.StartWorkSession(t.Context(), target, "old fixture"); e != nil {
					t.Fatal(e)
				}
			}
			if e := a.store.StartWorkSession(t.Context(), "ws_current", "current fixture"); e != nil {
				t.Fatal(e)
			}
			a.continueCappedTurn(target, 1, capDeadline, "", false, "")
			if got := outboxReply(t, a, "continuation_1_"); !strings.Contains(got, "work selection changed") {
				t.Fatalf("missing stand-down:%q", got)
			}
			ws, e := a.store.ActiveWorkSession()
			if e != nil || ws == nil || ws.ID != "ws_current" {
				t.Fatalf("current work changed:%+v %v", ws, e)
			}
		})
	}
}

func TestRepeatedTimeoutRecoveryStopsAtConfiguredBound(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	a.cfgMu.Lock()
	a.cfg.Agency.MaxTurnContinuations = limits.Of(1)
	a.cfgMu.Unlock()
	obs := &contScript{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		obs.add(string(b))
		<-r.Context().Done()
	}))
	defer srv.Close()
	a.llmSwap.Swap(llm.New(&llm.ClientConfig{Endpoint: srv.URL, Model: "fake", Retries: -1, TimeoutSeconds: 1, NoStream: true}))
	if e := a.acquireTurn(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := a.observeChat(t.Context(), "Finish the unanswered request", func(string, string, string) {}); !errors.Is(e, context.DeadlineExceeded) {
		t.Fatalf("original error:%v", e)
	}
	waitFor(t, "bounded timeout stand-down", func() bool {
		rows, e := a.store.UndeliveredFor("operator")
		if e != nil {
			return false
		}
		for _, r := range rows {
			if strings.Contains(r.Content, "limit (agency.max_turn_continuations)") && !a.TurnActive() {
				return true
			}
		}
		return false
	})
	if n := len(obs.snapshot()); n != 2 {
		t.Fatalf("sent %d requests, want original plus one fresh leg", n)
	}
}

func TestATimeoutsContinuationCountsAsScheduled(t *testing.T) {
	a, _ := dispatchApp(t)
	defer stopApp(t, a)
	if e := a.store.StartWorkSession(t.Context(), "ws_timeout", "a long task"); e != nil {
		t.Fatal(e)
	}
	if e := a.acquireTurn(t.Context()); e != nil {
		t.Fatal(e)
	}
	held := true
	defer func() {
		if held {
			a.releaseTurn()
		}
	}()
	ctx := withTurnSource(interaction.WithTurn(t.Context(), "turn-timeout"), turnSourceOperator)
	a.resumeTimedOutTurn(ctx, context.DeadlineExceeded, true)
	w, err := a.workQueueState()
	if err != nil {
		t.Fatal(err)
	}
	if w.NothingScheduled {
		t.Fatal("the page is told nothing is scheduled while a timeout's continuation waits for the gate")
	}
	held = false
	a.releaseTurn()
	waitFor(t, "the leg holding the gate", func() bool {
		a.turn.mu.Lock()
		defer a.turn.mu.Unlock()
		return a.turn.legsQueued == 0
	})
}
