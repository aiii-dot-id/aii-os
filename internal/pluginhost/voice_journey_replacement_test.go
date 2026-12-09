//go:build (linux && !android) || (darwin && !ios) || windows

package pluginhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/audio"
	"github.com/aiii-dot-id/aii-os/internal/bbb"
)

// What replacementOrder refuses, each by its own name.
var (
	errReplacementSameStream  = errors.New("the old reply and its replacement are one stream")
	errReplacementOldOpen     = errors.New("the old reply's stream has no end")
	errReplacementSilent      = errors.New("the replacement's stream has no samples")
	errReplacementBeforeEnd   = errors.New("the replacement's first samples came before the old reply's end")
	errReplacementOldAfterEnd = errors.New("the old reply's stream has a frame after its end")
)

// replacementOrder is the order a replaced reply and its replacement must
// have in what a sink was given: the old stream's end, then the
// replacement's first samples, and nothing of the old stream after its end.
// It answers the two positions in frames. A frame of samples that carries
// none is not first samples, and no other stream's end stands for the old
// one's.
func replacementOrder(frames []audio.Frame, old, next uint32) (end, first int, err error) {
	if old == next {
		return -1, -1, errReplacementSameStream
	}
	end, first = -1, -1
	for i, fr := range frames {
		switch {
		case fr.Stream == old && end >= 0:
			return end, first, fmt.Errorf("%w: frame %d, the end is frame %d", errReplacementOldAfterEnd, i, end)
		case fr.Stream == old && fr.Kind == audio.KindEnd:
			end = i
		case fr.Stream == next && fr.Kind == audio.KindPCM && len(fr.PCM) != 0 && first < 0:
			first = i
		}
	}
	switch {
	case end < 0:
		return end, first, errReplacementOldOpen
	case first < 0:
		return end, first, errReplacementSilent
	case first < end:
		return end, first, fmt.Errorf("%w: frame %d, the end is frame %d", errReplacementBeforeEnd, first, end)
	}
	return end, first, nil
}

// The journey's verdict is replacementOrder's, so replacementOrder is tried
// here on orders made by hand: the one it must pass, and each one it must
// refuse, by name.
func TestReplacementOrderRefusesEveryWrongOrder(t *testing.T) {
	const old, next, other = 7, 8, 9
	pcm := func(stream uint32) audio.Frame {
		return audio.Frame{Kind: audio.KindPCM, Stream: stream, PCM: []byte{1, 0}}
	}
	empty := func(stream uint32) audio.Frame { return audio.Frame{Kind: audio.KindPCM, Stream: stream} }
	end := func(stream uint32) audio.Frame { return audio.Frame{Kind: audio.KindEnd, Stream: stream} }
	for _, c := range []struct {
		name      string
		frames    []audio.Frame
		old, next uint32
		want      error
	}{
		{"the old reply ends, then the replacement speaks", []audio.Frame{pcm(old), end(old), pcm(next), end(next)}, old, next, nil},
		{"the replacement speaks before the old reply ends", []audio.Frame{pcm(old), pcm(next), end(old), end(next)}, old, next, errReplacementBeforeEnd},
		{"the old reply never ends", []audio.Frame{pcm(old), pcm(next), end(next)}, old, next, errReplacementOldOpen},
		{"another stream's end is not the old reply's", []audio.Frame{pcm(old), end(other), pcm(next), end(next)}, old, next, errReplacementOldOpen},
		{"the replacement has no samples", []audio.Frame{pcm(old), end(old), end(next)}, old, next, errReplacementSilent},
		{"a frame with no samples is not first samples", []audio.Frame{pcm(old), empty(next), end(old), pcm(next), end(next)}, old, next, nil},
		{"only frames with no samples are no samples", []audio.Frame{pcm(old), end(old), empty(next), end(next)}, old, next, errReplacementSilent},
		{"the old reply sounds after its end", []audio.Frame{pcm(old), end(old), pcm(next), pcm(old), end(next)}, old, next, errReplacementOldAfterEnd},
		{"one stream is no replacement", []audio.Frame{pcm(old), end(old)}, old, old, errReplacementSameStream},
		{"the streams the wrong way round", []audio.Frame{pcm(old), end(old), pcm(next), end(next)}, next, old, errReplacementBeforeEnd},
	} {
		t.Run(c.name, func(t *testing.T) {
			end, first, err := replacementOrder(c.frames, c.old, c.next)
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v, want %v", err, c.want)
			}
			if err == nil && (end < 0 || first <= end) {
				t.Fatalf("passed with the end at frame %d and the first samples at frame %d", end, first)
			}
		})
	}
}

// journeyHostFault is the driver's own record that the session could not be
// trusted: the engine's failure, a transport fault, or a fault the host
// found itself (an event it withheld, an overflow). The last kind reaches no
// observer as a failure, and the session can go on to speak, be receipted
// and end as if nothing had happened, so a journey that reads only events,
// frames and receipts would pass over it.
func journeyHostFault(v *VoiceSession) error {
	if v.Faulted() {
		return fmt.Errorf("the host's driver recorded that the session could not be trusted: %s", v.FaultReason())
	}
	return nil
}

// journeyFaultVerdict is a journey's last word on its driver, however the
// journey ends: the driver's fault, or "" for none, goes into the receipt as
// host_fault, and a fault fails the journey whatever was spoken, receipted
// and closed after it. Called once the driver exists, it runs before
// whatever takes the driver down, so nothing of the teardown is in it.
func journeyFaultVerdict(t *testing.T, v *VoiceSession, report map[string]any) {
	t.Cleanup(func() {
		report["host_fault"] = v.FaultReason()
		if err := journeyHostFault(v); err != nil {
			t.Error(err)
		}
	})
}

// journeyTick waits for the next reading of the sink, and ends the journey
// at once when the driver records a fault meanwhile.
func journeyTick(t *testing.T, ctx context.Context, v *VoiceSession, tick <-chan time.Time, what string) {
	t.Helper()
	select {
	case <-tick:
	case <-v.Untrusted():
		t.Fatalf("waiting for %s: %v", what, journeyHostFault(v))
	case <-ctx.Done():
		t.Fatalf("waiting for %s: %v", what, ctx.Err())
	}
}

// replacementControl names, to a child of this test program, which case of
// TestTheReplacementJourneysBodyOnAScriptedEngine to be, and
// replacementControlDir where its receipt goes.
const (
	replacementControl    = "AII_TEST_REPLACEMENT_CONTROL"
	replacementControlDir = "AII_TEST_REPLACEMENT_CONTROL_DIR"
)

// replacementScript is what the scripted engine does on one try.
type replacementScript struct {
	natural    bool // the old reply ends by itself: synthesis_end, not synthesis_cancelled
	startFirst bool // the replacement's start is said before the old reply's last event
	reversed   bool // the replacement's first samples are sent before the old reply's end
	refuse     bool // the replacement is refused
}

// The fault the driver records itself and withholds: an input event on a
// session opened with no input. The session stays open.
const (
	scriptedFault       = `{"type":"input_finished","session_id":"typed","sequence":1,"stream_id":"in:typed:mic","end_sample":0,"processed_end_sample":0}`
	scriptedFaultReason = "the engine reported input_finished on a session that was opened output-only — there is no input to hear or finish"
)

// scriptedEngine answers the controls replacementBody sends, as plan says
// for each try, until the control lane closes. It is the whole of what is
// simulated: the admissions, the events, two frames a reply, and the answers
// to the receipts and the close. It reads one thing of the host, in the
// reversed case alone: whether the driver has named a stream yet (bound). fault is "", "early" (the fault in place of
// the first old reply's samples) or "late" (the fault when the first receipt
// is asked for, after everything was delivered).
func scriptedEngine(p *outputOnlyProbe, plan []replacementScript, fault string) {
	send := func(frame string) {
		select {
		case p.frames <- []byte(frame):
		case <-p.ctx.Done():
		}
	}
	streams, fences, said := map[string]uint32{}, map[string]int{}, map[string]bool{}
	event := func(kind, synthesis string) {
		send(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session.event","params":{"type":%q,"session_id":"typed","synthesis_id":%q,"output_stream":%d}}`, kind, synthesis, streams[synthesis]))
	}
	samples := func(synthesis string) {
		_ = audio.WriteFrame(p.pcm, audio.Frame{Kind: audio.KindPCM, Stream: streams[synthesis], Seq: 1, Start: 0, PCM: []byte{1, 2, 3, 4}})
	}
	end := func(synthesis string) {
		_ = audio.WriteFrame(p.pcm, audio.Frame{Kind: audio.KindEnd, Stream: streams[synthesis], Seq: 2, Start: 2})
	}
	// bound waits until the driver has taken the stream's synthesis_start.
	// Audio and control are two lanes: a frame read before its stream is
	// named waits for the name, and a later frame of a named stream passes
	// it. The reversed case is only reversed at the sink if the
	// replacement's stream is named before its samples are sent.
	bound := func(synthesis string) {
		for p.v.SynthesisFor(streams[synthesis]) != synthesis {
			select {
			case <-time.After(time.Millisecond):
			case <-p.ctx.Done():
				return
			}
		}
	}
	for {
		frame, err := bbb.ReadFrame(p.reader, bbb.MaxControlFrameBytes)
		if err != nil {
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Params struct {
				Operation string `json:"operation"`
				Arguments struct {
					SynthesisID string `json:"synthesis_id"`
				} `json:"arguments"`
			} `json:"params"`
		}
		if json.Unmarshal(frame, &req) != nil {
			return
		}
		accept := func() { send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":{"accepted":true}}`, req.ID)) }
		name := req.Params.Arguments.SynthesisID
		kind, number, _ := strings.Cut(name, "-")
		try, _ := strconv.Atoi(number)
		old := "old-" + number
		var script replacementScript
		if try >= 1 && try <= len(plan) {
			script = plan[try-1]
		}
		// last says the old reply's last event, once.
		last := func() {
			if said[old] {
				return
			}
			said[old] = true
			if script.natural {
				event("synthesis_end", old)
			} else {
				event("synthesis_cancelled", old)
			}
		}
		switch req.Params.Operation {
		case "speech.session.synthesize":
			if kind == "next" && script.refuse {
				send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"SYNTHESIS: prior synthesis has not retired"}}`, req.ID))
				last()
				continue
			}
			accept()
			streams[name] = uint32(10 + len(streams))
			event("synthesis_start", name)
			switch {
			case kind == "old" && fault == "early":
				send(`{"jsonrpc":"2.0","method":"session.event","params":` + scriptedFault + `}`)
			case kind == "old":
				samples(name)
			default:
				if script.startFirst {
					last()
				}
				if script.reversed {
					bound(name)
				}
				samples(name)
				if script.reversed {
					end(old)
					last()
				}
				end(name)
				event("synthesis_end", name)
			}
		case "speech.session.stop_playback", "speech.session.cancel_synthesis":
			accept()
			if fences[name]++; fences[name] == 2 && !script.reversed {
				end(old)
				if !script.startFirst {
					last()
				}
			}
		case "speech.session.playback_report":
			if fault == "late" {
				fault = ""
				send(`{"jsonrpc":"2.0","method":"session.event","params":` + scriptedFault + `}`)
			}
			accept()
		case "speech.session.close":
			accept()
			send(`{"jsonrpc":"2.0","method":"session.event","params":{"type":"session_end","session_id":"typed","sequence":2}}`)
		}
	}
}

// THE JOURNEY'S BODY IS RUN HERE, ON AN ENGINE THAT IS A SCRIPT.
// replacementBody is the one journeyReplacement runs on the installed
// package; nothing of it is copied.
//
// What is real: the body; the host's driver (VoiceSession), its frame
// client, its audio pump and capture sink; the receipts' forwarding, the
// close and the release; and the fault of the two fault cases, which the
// driver records itself and withholds. What is simulated: the engine
// (scriptedEngine). No package, no activation, no carrier process, no
// model, no speech: journeyReplacement's own lines, which activate the
// package and hold the carrier to one process, are not run here.
//
// A failed journey writes a failed receipt, and a test cannot watch itself
// fail, so each case runs as a child of this test program and the receipt
// it wrote is read here, with what the child said.
func TestTheReplacementJourneysBodyOnAScriptedEngine(t *testing.T) {
	type want struct {
		passes                                      bool
		counted, cancelled, natural, refused, wrong int
		covered                                     bool
		why                                         string // the receipt's cancellation_coverage_reason
		fault                                       string // the receipt's host_fault
		closed                                      bool   // the session closed and its binding was released
		says                                        string // in what a failing child said
	}
	const uncovered = "no replacement of a cancelled reply was admitted, in order, whole and receipted"
	cases := []struct {
		name  string
		plan  []replacementScript
		fault string
		want  want
	}{
		{"a cancelled reply is replaced", []replacementScript{{}}, "",
			want{passes: true, counted: 1, cancelled: 1, covered: true, closed: true}},
		{"the replacement's start is said before the cancellation", []replacementScript{{startFirst: true}}, "",
			want{passes: true, counted: 1, cancelled: 1, covered: true, closed: true}},
		{"a reply that ended by itself, then a cancelled one", []replacementScript{{natural: true}, {startFirst: true}}, "",
			want{passes: true, counted: 2, cancelled: 1, natural: 1, covered: true, closed: true}},
		{"only a reply that ended by itself", []replacementScript{{natural: true}}, "",
			want{counted: 1, natural: 1, closed: true, why: "every old reply ended before its cancel reached it",
				says: "cancellation coverage is not met: every old reply ended before its cancel reached it"}},
		{"the replacement's samples before the old reply's end", []replacementScript{{reversed: true}}, "",
			want{counted: 1, cancelled: 1, wrong: 1, closed: true, why: uncovered, says: errReplacementBeforeEnd.Error()}},
		{"the replacement refused", []replacementScript{{refuse: true}}, "",
			want{counted: 1, cancelled: 1, refused: 1, closed: true, why: uncovered, says: "the replacement was refused: "}},
		{"a fault after everything was delivered", []replacementScript{{}}, "late",
			want{counted: 1, cancelled: 1, covered: true, closed: true, fault: scriptedFaultReason, says: "the host's driver recorded that the session could not be trusted: " + scriptedFaultReason}},
		{"a fault while waiting for the old reply", []replacementScript{{}}, "early",
			want{fault: scriptedFaultReason, why: "the journey was cut short before its tries were made",
				says: "waiting for the old reply's first samples: the host's driver recorded"}},
	}
	if name := os.Getenv(replacementControl); name != "" {
		for _, c := range cases {
			if c.name != name {
				continue
			}
			p := newOutputOnlyProbe(t)
			report := map[string]any{"passed": false, "case": name, "engine": "a script; the body, the driver, its pump and its sink are the host's"}
			journeyReceipt(t, voiceRow{evidence: os.Getenv(replacementControlDir)}, "replacement-control.json", report)
			id, _, opened := p.open()
			p.reply(id, outputOnlyAdmission)
			if err := <-opened; err != nil {
				t.Fatal(err)
			}
			go scriptedEngine(p, c.plan, c.fault) // ends when the probe closes its lanes
			out := &journeyOutput{id: "typed", sink: p.sink, binding: p.b}
			replacementBody(t, p.ctx, p.v, out, &journeyEvents{t: t, ctx: p.ctx, source: p.v.Observe()}, len(c.plan), report)
			return
		}
		t.Fatalf("no case %q", name)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestTheReplacementJourneysBodyOnAScriptedEngine$", "-test.count=1")
			cmd.Env = append(os.Environ(), replacementControl+"="+c.name, replacementControlDir+"="+dir)
			said, err := cmd.CombinedOutput()
			if (err == nil) != c.want.passes {
				t.Fatalf("the child: %v\n%s", err, said)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "replacement-control.json"))
			if err != nil {
				t.Fatalf("%v\n%s", err, said)
			}
			var receipt struct {
				Passed    bool    `json:"passed"`
				Case      string  `json:"case"`
				HostFault *string `json:"host_fault"`
				Counted   int     `json:"tries_that_counted"`
				Cancelled int     `json:"old_replies_cancelled"`
				Natural   int     `json:"old_replies_ended_before_their_cancel"`
				Refused   int     `json:"replacements_refused"`
				Wrong     int     `json:"wrong_order"`
				Covered   *bool   `json:"cancellation_coverage_met"`
				Why       string  `json:"cancellation_coverage_reason"`
				Closed    bool    `json:"session_closed_and_released"`
			}
			if err := json.Unmarshal(raw, &receipt); err != nil {
				t.Fatal(err)
			}
			if receipt.HostFault == nil || receipt.Covered == nil {
				t.Fatalf("the receipt leaves out host_fault or cancellation_coverage_met: %s", raw)
			}
			got := want{passes: receipt.Passed, counted: receipt.Counted, cancelled: receipt.Cancelled, natural: receipt.Natural,
				refused: receipt.Refused, wrong: receipt.Wrong, covered: *receipt.Covered, why: receipt.Why, fault: *receipt.HostFault, closed: receipt.Closed, says: c.want.says}
			if receipt.Case != c.name || got != c.want {
				t.Fatalf("the receipt says %+v, want %+v\n%s\n%s", got, c.want, raw, said)
			}
			// A failing child failed for ITS reason, and none ran out its time.
			if !strings.Contains(string(said), c.want.says) || strings.Contains(string(said), "deadline exceeded") {
				t.Fatalf("the child did not say %q, or ran out its time:\n%s", c.want.says, said)
			}
		})
	}
}

// journeyReplacement: a reply that replaces one the host has just fenced is
// asked for AT ONCE, and is spoken after the reply it replaces. The host's
// own order is this one: InterruptFor returns when the stop and the cancel
// are admitted, not when the old reply has retired, and the application
// sends the next reply without waiting. The standard journey waits for
// synthesis_cancelled and receipts the old stream before it asks again, so
// it shows a different case and is left as it is.
//
// This is the installed journey: the exact package is activated, one output
// session is opened, replacementBody is run in it, and the carrier process
// must be the one that started. Not physical playback.
func journeyReplacement(t *testing.T, r voiceRow) {
	// The old release fixture's numbers (resident_signed_replacement_test.go,
	// 2026-10): twenty tries in fifteen minutes. Neither is measured. They
	// bound the journey; they are not how many tries meet a fault of timing,
	// and twenty passing tries are not proof there is none.
	const replacementTries, replacementTime = 20, 15 * time.Minute
	report := map[string]any{"passed": false, "package_sha256": r.sha256, "physical_audio": false,
		"scope":            "exact package; one output session; a reply fenced and replaced at once, with no wait for its cancellation or receipt, " + fmt.Sprint(replacementTries) + " times; the order is the order of frames the host's sink was given; not physical playback",
		"tries_asked_from": "the old release fixture's number; not a measured threshold"}
	journeyReceipt(t, r, "replacement-journey.json", report)
	ap := activateVoice(t, r)
	ctx, cancel := context.WithTimeout(context.Background(), replacementTime)
	defer cancel()
	ev := &journeyEvents{t: t, ctx: ctx, source: ap.Voice.Load().Observe()}
	pid := ap.sup.Pid()
	out := journeyOpen(t, ctx, ap, "replacement")
	out.settle(t, ctx, ev)
	if out.Ready == nil {
		t.Fatalf("the session: refusal=%q", out.Refusal)
	}
	replacementBody(t, ctx, ap.Voice.Load(), out, ev, replacementTries, report)
	if now := ap.sup.Pid(); now != pid || now == 0 {
		t.Fatalf("the carrier process changed during the journey: %d, then %d", pid, now)
	}
}

// replacementBody is the journey in one open output session, tries times:
//   - a long reply starts. One reading of the sink is taken when the reply's
//     first samples are in it. A try counts only if that reading holds
//     samples of the old stream and not its end: old PCM received and old
//     END not yet captured at the pre-fence snapshot. That is all the
//     reading shows. It does not show that the engine was still producing
//     the reply, then or when the replacement was admitted;
//   - the reply is fenced, and the replacement is asked for with no wait for
//     synthesis_cancelled and no receipt of the old stream;
//   - the replacement must be admitted, on a stream of its own. The old
//     reply's last event is synthesis_cancelled, or synthesis_end when the
//     engine had finished it before the cancel reached it (the reading
//     before the fence cannot tell); which it was is recorded and counted,
//     and neither is a failure. It and the replacement's start and end are
//     each matched by their synthesis, and no order is asked between the
//     old reply's last event and the replacement's start;
//   - in one reading of the sink taken after the replacement's end,
//     replacementOrder must pass: the old stream ended before the
//     replacement's first samples, and the replacement's stream is whole;
//   - only then is the old stream receipted, stopped at zero (the sink is no
//     speaker), and the replacement drained; both receipts must be accepted.
//
// Then the session closes and its binding is released.
//
// A try whose old reply had ended in the first reading is no try of this
// case: it is drained and counted apart. A refused replacement and a wrong
// order are each counted, fail the journey, and are not undone by the tries
// after them.
//
// CANCELLATION COVERAGE. The engine says synthesis_cancelled only of a reply
// it had not finished when the cancel reached it. So the journey passes only
// if at least one counted try replaced a reply the engine cancelled, with
// the replacement admitted, in order, whole and receipted. A run whose old
// replies all ended by themselves tried replacement and showed its order;
// it fails for this coverage alone, and the receipt says so
// (cancellation_coverage_met, cancellation_coverage_reason). Neither word
// shows that the engine was producing the old reply when the replacement
// was admitted.
//
// Last, and however the body ended, the driver must hold no fault of the
// session (journeyFaultVerdict): one recorded at any moment fails the
// journey, whatever was spoken and receipted after, and the receipt names
// it (host_fault).
func replacementBody(t *testing.T, ctx context.Context, v *VoiceSession, out *journeyOutput, ev *journeyEvents, tries int, report map[string]any) {
	format := out.sink.Format()
	report["tries_asked"], report["sink_format"] = tries, format.String()
	report["a_try_counts_when"] = "old PCM received and old END not yet captured at the pre-fence snapshot"
	report["not_shown"] = "that the engine was still producing the old reply at the fence or when the replacement was admitted"
	var rows []map[string]any
	counted, missed, refused, misordered, natural, cancelled, covered := 0, 0, 0, 0, 0, 0, 0
	finished := false // every try asked for was made
	coverage := func() (bool, string) {
		switch {
		case covered > 0:
			return true, ""
		case !finished:
			return false, "the journey was cut short before its tries were made"
		case counted == 0:
			return false, fmt.Sprintf("no try counted: %d old replies had ended in the reading before the fence", missed)
		case cancelled == 0:
			return false, "every old reply ended before its cancel reached it"
		}
		return false, "no replacement of a cancelled reply was admitted, in order, whole and receipted"
	}
	t.Cleanup(func() { // runs before the receipt is written
		report["tries"], report["rows"] = len(rows), rows
		report["tries_that_counted"], report["ended_before_the_reading"] = counted, missed
		report["replacements_refused"], report["wrong_order"] = refused, misordered
		report["old_replies_cancelled"], report["old_replies_ended_before_their_cancel"] = cancelled, natural
		report["cancelled_replies_replaced_whole"] = covered
		report["cancellation_coverage_met"], report["cancellation_coverage_reason"] = coverage()
	})
	journeyFaultVerdict(t, v, report) // runs before the driver is taken down

	ticker := time.NewTicker(2 * time.Millisecond)
	defer ticker.Stop()
	tick := func(what string) {
		t.Helper()
		journeyTick(t, ctx, v, ticker.C, what)
	}
	// named is the next event of the kinds given, which must be the synthesis's.
	named := func(synthesis string, kinds ...string) map[string]any {
		t.Helper()
		event := ev.next(out.id, kinds...)
		if event["synthesis_id"] != synthesis {
			t.Fatalf("%v names the synthesis %v, not %s", event["type"], event["synthesis_id"], synthesis)
		}
		return event
	}
	// retired is the old reply's last event: cancelled, or ended before the
	// cancel reached it. The engine says which; the journey counts it.
	retired := func(row map[string]any, synthesis string) string {
		t.Helper()
		word := named(synthesis, "synthesis_cancelled", "synthesis_end")["type"].(string)
		row["old_reply_last_event"] = word
		if word == "synthesis_end" {
			natural++
		} else {
			cancelled++
		}
		return word
	}
	receipt := func(what string, stream uint32, rendered int64, outcome string) {
		t.Helper()
		if err := v.PlaybackReportFor(ctx, out.id, PlaybackReport{Stream: stream, Rendered: rendered, Rate: format.Rate, Channels: format.Channels, Terminal: true, Outcome: outcome}); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	long := strings.Repeat("This reply is still being made when the next one replaces it. ", 12)
	for try := 1; try <= tries; try++ {
		old, next := fmt.Sprintf("old-%d", try), fmt.Sprintf("next-%d", try)
		row := map[string]any{"try": try}
		rows = append(rows, row)
		if err := v.SynthesizeFor(ctx, out.id, old, long); err != nil {
			t.Fatalf("try %d: the reply to replace was refused: %v", try, err)
		}
		oldStream := uint32(named(old, "synthesis_start")["output_stream"].(float64))
		row["old_stream"] = oldStream
		// The one reading before the fence.
		var samples, ended bool
		for !samples && !ended {
			tick("the old reply's first samples")
			for _, fr := range out.sink.Frames() {
				if fr.Stream == oldStream {
					samples = samples || (fr.Kind == audio.KindPCM && len(fr.PCM) != 0)
					ended = ended || fr.Kind == audio.KindEnd
				}
			}
		}
		if ended {
			missed++
			row["outcome"] = "the old reply had ended in the reading before the fence"
			named(old, "synthesis_end")
			receipt(fmt.Sprintf("try %d: the receipt of a reply that ended before the fence", try), oldStream, out.sink.StreamEnd(oldStream), "drained")
			continue
		}
		counted++
		fence, fenceCancel := context.WithTimeout(ctx, 3*time.Second)
		began := time.Now()
		err := v.InterruptFor(fence, out.id, old, "replaced")
		row["fence_admission_ms"] = float64(time.Since(began).Microseconds()) / 1000
		fenceCancel()
		if err != nil {
			t.Fatalf("try %d: the fence was refused: %v", try, err)
		}
		// AT ONCE: no wait for synthesis_cancelled, no receipt of the old stream.
		if err := v.SynthesizeFor(ctx, out.id, next, "The replacement is spoken after the reply it replaces."); err != nil {
			refused++
			row["outcome"], row["refusal"] = "the replacement was refused", err.Error()
			t.Errorf("try %d: the replacement was refused: %v", try, err)
			retired(row, old)
			receipt(fmt.Sprintf("try %d: the old reply's stop receipt", try), oldStream, 0, "stopped")
			continue
		}
		nextStream := uint32(named(next, "synthesis_start")["output_stream"].(float64))
		word := retired(row, old)
		for out.sink.StreamEnd(nextStream) < 0 {
			tick("the replacement's end")
		}
		named(next, "synthesis_end") // the replacement ended as a reply does, and was not cut
		// The one reading the verdict is given on.
		frames := out.sink.Frames()
		end, first, err := replacementOrder(frames, oldStream, nextStream)
		count := out.sink.StreamEnd(nextStream)
		row["replacement_stream"], row["replacement_samples"] = nextStream, count
		row["frames_in_the_reading"], row["old_end_frame"], row["replacement_first_samples_frame"] = len(frames), end, first
		row["outcome"] = "spoken after"
		if err != nil {
			misordered++
			row["outcome"] = err.Error()
			t.Errorf("try %d: %v", try, err)
		}
		if count <= 0 || len(out.sink.StreamPCM(nextStream)) != int(count)*format.BytesPerSample() {
			t.Fatalf("try %d: the replacement's stream has a gap or no tail", try)
		}
		// The old stream's receipt was kept back until the replacement was whole.
		receipt(fmt.Sprintf("try %d: the old reply's stop receipt", try), oldStream, 0, "stopped")
		receipt(fmt.Sprintf("try %d: the replacement's receipt", try), nextStream, count, "drained")
		if err == nil && word == "synthesis_cancelled" {
			covered++
		}
	}
	finished = true
	if err := v.CloseFor(ctx, out.id, "drain", "the replacement journey ended"); err != nil {
		t.Fatal(err)
	}
	ev.next(out.id, "session_end")
	out.released(t, ctx)
	report["session_closed_and_released"] = true
	if met, why := coverage(); !met {
		t.Errorf("cancellation coverage is not met: %s", why)
	}
}
