package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
	"github.com/aiii-dot-id/aii-os/internal/prompt"
	"github.com/aiii-dot-id/aii-os/internal/tokenestimate"
)

// THE CLOCK SURVIVES A FOLD OF THE TURN'S FACTS (row C2). The turn section
// ("This Turn", source "turn") is second on the fold ladder, and a fold keeps
// a section's head. The Now line leads the turn's facts, so a fold of that
// section must keep it. The turn is composed as a turn composes it
// (buildWorkState, buildTurnFacts, composeTurn), under a budget a little
// short of the unfolded prompt, so the ladder folds the turn section and
// nothing has to be omitted. A sentinel rides the last pending arrival, late
// in the section. The run shows the fold: the section is marked folded, the
// sentinel is gone, and observeFold's line names turn as folded. The same
// run shows the Now line that compose was handed is in the block it sent.
//
// The expected Now line is the one buildTurnFacts gave compose, so it holds
// the instant compose used and a clock tick cannot move it.
//
// The control: the same facts with the Now paragraph moved to just after the
// sentinel, composed under the same budget, must fail the same assertion,
// and fail it because Now was lost, not because nothing folded.
func TestTheNowLineSurvivesAFoldOfTheTurnSection(t *testing.T) {
	a, _ := promptCacheApp(t)
	logs := logsink.CaptureForTest(t)
	const sentinel = "c2-sentinel-7f3a9e"
	filler := strings.Repeat("The keeper logged the tide, the wind and the lamp oil, line after line. ", 10)
	for i := 1; i <= 6; i++ {
		body := filler
		if i == 6 {
			body += sentinel
		}
		if _, err := a.store.RecordInbound(fmt.Sprintf("c2-mail-%d", i), "mail", "friend", body); err != nil {
			t.Fatal(err)
		}
	}
	work, err := a.buildWorkState(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	facts, err := a.buildTurnFacts(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	// The Now paragraph is found, not assumed first: where it stands is what
	// the fold decides on, and the assertion below is what judges it.
	paras := strings.Split(facts, "\n\n")
	at := slices.IndexFunc(paras, func(p string) bool { return strings.HasPrefix(p, "### Now\n") })
	if at < 0 || !strings.Contains(paras[at], " UTC, ") {
		t.Fatalf("the turn's facts carry no Now line:\n%s", facts)
	}
	now := paras[at]
	if !strings.Contains(facts, sentinel) || strings.Contains(now, sentinel) {
		t.Fatalf("the sentinel is not in the turn's facts apart from Now:\n%s", facts)
	}
	compose := func(facts string, budget int) *prompt.Prompt {
		t.Helper()
		a.composer.SetMaxTokens(budget)
		p, err := a.composeTurn(a.readSafe(), work, facts, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Unfolded, to size the budget from: the prompt as FoldAndTrim prices it.
	whole := compose(facts, 10_000_000)
	if s := turnSection(whole); s == nil || s.Folded || !strings.Contains(whole.Turn, sentinel) || !strings.Contains(whole.Turn, now) {
		t.Fatalf("with room to spare the turn section is not whole:\n%s", whole.Turn)
	}
	for _, s := range whole.Sections {
		if s.Source == "brief" && s.Content != "" {
			t.Fatalf("the fixture has a brief, which folds before the turn section")
		}
	}
	budget := tokenestimate.EstimateWire(whole.Text) + tokenestimate.EstimateWire(whole.Turn) - 64

	logs.Reset()
	folded := compose(facts, budget)
	if err := nowSurvivedTurnFold(folded, logs.String(), now, sentinel); err != nil {
		t.Fatalf("%v\nblock:\n%s\nlog:\n%s", err, folded.Turn, logs.String())
	}

	// The control: Now after the sentinel, the same bytes, the same budget.
	rest := slices.Delete(slices.Clone(paras), at, at+1)
	late := slices.IndexFunc(rest, func(p string) bool { return strings.Contains(p, sentinel) })
	variant := strings.Join(slices.Insert(rest, late+1, now), "\n\n")
	if len(variant) != len(facts) || strings.Index(variant, now) < strings.Index(variant, sentinel) {
		t.Fatalf("the control is not the same facts with Now after the sentinel:\n%s", variant)
	}
	logs.Reset()
	lost := compose(variant, budget)
	if err := nowSurvivedTurnFold(lost, logs.String(), now, sentinel); !errors.Is(err, errNowLost) {
		t.Fatalf("the assertion does not reject a fold that loses the Now line: %v\nblock:\n%s\nlog:\n%s", err, lost.Turn, logs.String())
	}
}

var (
	errTurnNotFolded = errors.New("the turn section did not fold in this run")
	errNowLost       = errors.New("the Now line did not survive the fold")
)

// nowSurvivedTurnFold is the row's assertion, one helper for the run and its
// control. It first requires that the turn section folded in this compose:
// the section is there, marked folded and carrying the summary marker; the
// sentinel is in neither half of the composed prompt; and observeFold's line
// (logs) names turn as folded and not as omitted. Only then does it ask
// whether the Now line is in the composed block, and errNowLost is the
// answer when it is not.
func nowSurvivedTurnFold(p *prompt.Prompt, logs, now, sentinel string) error {
	s := turnSection(p)
	switch {
	case s == nil || s.Content == "":
		return fmt.Errorf("%w: the section is absent or omitted", errTurnNotFolded)
	case !s.Folded || !strings.Contains(s.Content, prompt.SummaryMarker) || !strings.Contains(p.Turn, prompt.SummaryMarker):
		return fmt.Errorf("%w: the section is not marked folded", errTurnNotFolded)
	case strings.Contains(p.Turn, sentinel) || strings.Contains(p.Text, sentinel):
		return fmt.Errorf("%w: the sentinel is still in the composed prompt", errTurnNotFolded)
	case !foldLogNamesTurn(logs):
		return fmt.Errorf("%w: no prompt.budget line names turn as folded", errTurnNotFolded)
	}
	if !strings.Contains(p.Turn, now) || !strings.Contains(s.Content, now) {
		return fmt.Errorf("%w: %q is not in the composed block", errNowLost, now)
	}
	return nil
}

func turnSection(p *prompt.Prompt) *prompt.Section {
	for i := range p.Sections {
		if p.Sections[i].Source == "turn" {
			return &p.Sections[i]
		}
	}
	return nil
}

// foldLogNamesTurn reads observeFold's line: folded=[...] names turn, and
// omitted=[...] does not.
func foldLogNamesTurn(logs string) bool {
	field := func(line, key string) []string {
		i := strings.Index(line, key+"[")
		if i < 0 {
			return nil
		}
		rest := line[i+len(key)+1:]
		j := strings.IndexByte(rest, ']')
		if j < 0 {
			return nil
		}
		return strings.Fields(rest[:j])
	}
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "prompt.budget") {
			continue
		}
		if slices.Contains(field(line, "folded="), "turn") && !slices.Contains(field(line, "omitted="), "turn") {
			return true
		}
	}
	return false
}
