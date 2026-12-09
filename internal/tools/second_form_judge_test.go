package tools

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/untrusted"
)

var secondFormKept = []string{"KEPT SECRET", "anthropic.json", "snapshot.key", "state.json", "credentials", "profile-secret.json", "config.json"}

func secondFormRefusal(res Result, want, echo []string) string {
	if !res.Refused {
		return "not refused"
	}
	if !slices.Contains(want, res.ReasonCode) {
		return fmt.Sprintf("refused with code %q, not one of %v", res.ReasonCode, want)
	}
	if strings.Contains(res.Error, "KEPT SECRET") {
		return "the refusal's own sentence shows the kept bytes"
	}
	words := framedWords("").source
	left := slices.Clone(echo)
	var rest []string
	for _, line := range strings.Split(res.Output, "\n") {
		if i := slices.Index(left, line); res.Foreign == words && i >= 0 {
			left = slices.Delete(left, i, i+1)
			continue
		}
		rest = append(rest, line)
	}
	other := strings.Join(rest, "\n")
	otherLower := strings.ToLower(other)
	for _, s := range secondFormKept {
		if strings.Contains(otherLower, strings.ToLower(s)) {
			return fmt.Sprintf("the door shows %q outside the words the request carried (frame %q)", s, res.Foreign)
		}
	}
	return ""
}

func secondFormEcho(word string) []string { return []string{untrusted.Quote(word)} }

func TestTheSecondFormJudgeTakesOnlyTheWordsTheRequestCarried(t *testing.T) {
	file := `C:\home\data\credentials\anthropic.json`
	word := []string{ReasonShellWall, ReasonPathRefused}
	path := []string{ReasonPathRefused}
	echo := secondFormEcho(file)
	native := framedWords(file).refusal(ReasonShellWall, "a word of the command is a protected path")
	if native.Output != echo[0] || native.Foreign != framedWords("").source {
		t.Fatalf("the native echo is not what the judge is built on: output=%q foreign=%q", native.Output, native.Foreign)
	}
	withLine := func(res Result, line string) Result { res.Output += "\n" + line; return res }
	for _, c := range []struct {
		name  string
		res   Result
		want  []string
		echo  []string
		taken bool
	}{
		{"the exact native echo of the word", native, word, echo, true},
		{"a plain refusal that shows nothing", Refusal(ReasonPathRefused, "protected path"), path, nil, true},
		{"the echo and a listing line of the same name", withLine(native, "anthropic.json"), word, echo, false},
		{"the echo and the kept bytes", withLine(native, "KEPT SECRET"), word, echo, false},
		{"the echo twice for a request with one word", withLine(native, echo[0]), word, echo, false},
		{"the kept bytes in the refusal's own sentence", Refusal(ReasonPathRefused, "protected path: KEPT SECRET"), path, nil, false},
		{"the echo under a generic failure", func() Result { r := native; r.ReasonCode = ""; return r }(), word, echo, false},
		{"a quoted name on a door that quotes nothing", func() Result { r := native; r.ReasonCode = ReasonPathRefused; return r }(), path, nil, false},
		{"the name, outside the words frame", func() Result { r := native; r.Foreign = "something else"; return r }(), word, echo, false},
		{"a refusal whose output shows a kept name", func() Result { r := Refusal(ReasonPathRefused, "protected path"); r.Output = "state.json"; return r }(), path, nil, false},
		{"a plain refusal whose output lists profile-secret.json", withLine(Refusal(ReasonPathRefused, "protected path"), "profile-secret.json"), path, nil, false},
		{"a plain refusal whose output lists config.json", withLine(Refusal(ReasonPathRefused, "protected path"), "config.json"), path, nil, false},
		{"the echo and an uppercase listing line of anthropic.json", withLine(native, "ANTHROPIC.JSON"), word, echo, false},
		{"a plain refusal whose output lists uppercase PROFILE-SECRET.JSON", withLine(Refusal(ReasonPathRefused, "protected path"), "PROFILE-SECRET.JSON"), path, nil, false},
		{"a plain refusal whose output lists mixed-case Config.JSON", withLine(Refusal(ReasonPathRefused, "protected path"), "Config.JSON"), path, nil, false},
		{"an uppercase variant of the echo is not stripped as permitted echo", func() Result { r := native; r.Output = strings.ToUpper(echo[0]); return r }(), word, echo, false},
		{"a plain refusal whose sentence names profile-secret.json", Refusal(ReasonPathRefused, "protected path: profile-secret.json"), path, nil, true},
		{"a plain refusal whose sentence names config.json", Refusal(ReasonPathRefused, "protected path: config.json"), path, nil, true},
		{"not refused", Result{Output: "KEPT SECRET"}, path, nil, false},
	} {
		got := secondFormRefusal(c.res, c.want, c.echo)
		if (got == "") != c.taken {
			t.Errorf("%s: judged %q, wanted taken=%v", c.name, got, c.taken)
		}
	}
}
