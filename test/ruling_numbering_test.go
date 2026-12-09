package test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

var (
	rulingHeadingFull = regexp.MustCompile(`^## (R[0-9]+[a-z]?)( .*)$`)
	rulingNumberRef   = regexp.MustCompile(`\b(R[0-9]+[a-z]?)\b`)
)

// EVERY RULING HEADING IN A RULINGS DOCUMENT HAS ITS OWN NUMBER, AND EVERY R<N>
// CITED IN STANDING RULES NAMES A HEADING IN THAT REGISTER. An addendum to an
// existing ruling says so in its heading (`## R97 — addendum: ...`) after the
// primary heading for that number; two independent decisions never share a
// number, and standing rules never point at a ruling number the register does
// not head.
//
// guard:tree
func TestRulingsHeadingsAreUniqueAndAgentsCitationsResolve(t *testing.T) {
	t.Skip("this tree carries no rulings or standing-rules document; the guard's own refusals are held by the test below")
}

// guard:tree
func TestTheRulingNumberingGuardRefusesWhatItIsFor(t *testing.T) {
	rulings := []byte("# RULINGS\n\n" +
		"## R1 — First Rule\nText.\n" +
		"## R2 — Second Decision (2026-08-17)\nText.\n" +
		"## R2 — Duplicate Sharing R2 (2026-08-18)\nText.\n" +
		"## R2b — Distinct Suffix Heading (2026-08-18)\nWas R2.\n" +
		"## R3 — Safe Conformance\nText.\n" +
		"## R4 — Gate Validated\nText.\n" +
		"## R5 — Primary Rule\nText.\n" +
		"## R5 — addendum: follow-up note\nText.\n" +
		"## R9 — addendum: orphan addendum without primary\nText.\n" +
		"## Unnumbered Section\nText.\n")
	rules := []byte("# STANDING RULES\n" +
		" Valid: (R1), (R2), (R2b), (R3), (R4), (R5).\n" +
		" Dangling: (R6) and (R7).\n")
	_, _, problems := judgeRulingNumbering(rulings, rules)
	got := strings.Join(problems, "\n")
	for _, want := range []string{
		"rulings.md:7: duplicate heading R2 (already headed at line 5)",
		"rulings.md:19: addendum heading R9 has no earlier R9 heading",
		`rulings.md:21: unnumbered section heading "## Unnumbered Section"`,
		"rules.md:3: cites R6, which has no heading in rulings.md",
		"rules.md:3: cites R7, which has no heading in rulings.md",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the guard did not refuse %q; it said:\n%s", want, got)
		}
	}
	for _, ok := range []string{"R1", "R2b", "R3", "R4", "cites R2,", "R5"} {
		if strings.Contains(got, ok) {
			t.Errorf("the guard refused %q, which holds; it said:\n%s", ok, got)
		}
	}
	if len(problems) != 5 {
		t.Errorf("got %d problems, want 5:\n%s", len(problems), got)
	}
}

func judgeRulingNumbering(rulingsDoc, rulesDoc []byte) (headingCount, citeCount int, problems []string) {
	primaryLine := map[string]int{}
	for i, line := range strings.Split(string(rulingsDoc), "\n") {
		lineNo := i + 1
		if !strings.HasPrefix(line, "## ") {
			continue
		}
		m := rulingHeadingFull.FindStringSubmatch(line)
		if m == nil {
			problems = append(problems, fmt.Sprintf("rulings.md:%d: unnumbered section heading %q", lineNo, line))
			continue
		}
		id, rest := m[1], m[2]
		if strings.HasPrefix(rest, " — addendum:") {
			if primaryLine[id] == 0 {
				problems = append(problems, fmt.Sprintf("rulings.md:%d: addendum heading %s has no earlier %s heading", lineNo, id, id))
			}
			continue
		}
		headingCount++
		if prev := primaryLine[id]; prev != 0 {
			problems = append(problems, fmt.Sprintf("rulings.md:%d: duplicate heading %s (already headed at line %d)", lineNo, id, prev))
			continue
		}
		primaryLine[id] = lineNo
	}

	for i, line := range strings.Split(string(rulesDoc), "\n") {
		lineNo := i + 1
		for _, m := range rulingNumberRef.FindAllStringSubmatch(line, -1) {
			citeCount++
			id := m[1]
			if primaryLine[id] == 0 {
				problems = append(problems, fmt.Sprintf("rules.md:%d: cites %s, which has no heading in rulings.md", lineNo, id))
			}
		}
	}
	return headingCount, citeCount, problems
}
