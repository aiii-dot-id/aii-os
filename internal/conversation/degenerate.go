package conversation

import (
	"strings"
)

func degenerateEmission(s string) bool {
	r := []rune(s)
	if len(r) > degenTailRunes {
		r = r[len(r)-degenTailRunes:]
	}
	tail := string(r)

	lines := strings.Split(tail, "\n")
	lineCount := map[string]int{}
	n, top := 0, 0
	for _, ln := range lines {
		ln = strings.TrimSpace(ln)
		if len([]rune(ln)) < 8 {
			continue
		}
		n++
		lineCount[ln]++
		if lineCount[ln] > top {
			top = lineCount[ln]
		}
	}
	if n >= degenMinLines && float64(top) >= degenLineRatio*float64(n) {
		return true
	}

	sents := strings.Split(tail, ". ")
	sentCount := map[string]int{}
	sn, smax := 0, 0
	for _, sent := range sents {
		sent = strings.TrimSpace(sent)
		if rl := len([]rune(sent)); rl < 8 || rl > 120 {
			continue
		}
		sn++
		sentCount[sent]++
		if sentCount[sent] > smax {
			smax = sentCount[sent]
		}
	}
	return sn >= degenMinSentences && float64(smax) >= degenSentenceRatio*float64(sn)
}
