package secretscreen

import (
	"regexp"
)

type shape struct {
	kind Kind

	pattern *regexp.Regexp
	find    func(s string) [][2]int

	bounded bool
}

var shapes = []shape{

	{kind: KindAPIKey, pattern: regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`sk-proj-[A-Za-z0-9_-]{20,}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`sk-[A-Za-z0-9]{32,}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`AIza[0-9A-Za-z_-]{35}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{36,}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`github_pat_[A-Za-z0-9_]{22,}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`(?:AKIA|ASIA)[0-9A-Z]{16}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`xox[abprs]-[A-Za-z0-9-]{10,}`), bounded: true},
	{kind: KindAPIKey, pattern: regexp.MustCompile(`(?:sk|rk)_live_[A-Za-z0-9]{20,}`), bounded: true},

	{kind: KindPrivateKey, pattern: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----(?:[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----|[\s\S]*)`)},

	{kind: KindBearer, pattern: regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9_.~+/=-]{20,}`), bounded: true},

	{kind: KindBearer, pattern: regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{16,}`), bounded: true},

	{kind: KindCard, find: findCards, bounded: true},
}

func findCards(s string) [][2]int {
	var found [][2]int
	for i := 0; i < len(s); {
		if !isDigit(s[i]) {
			i++
			continue
		}

		var groups [][2]int
		j := i
		for {
			k := j
			for k < len(s) && isDigit(s[k]) {
				k++
			}
			groups = append(groups, [2]int{j, k})
			if k+1 < len(s) && (s[k] == ' ' || s[k] == '-') && isDigit(s[k+1]) {
				j = k + 1
				continue
			}
			j = k
			break
		}
		found = append(found, cardsInRun(s, groups)...)
		i = j
	}
	return found
}

func cardsInRun(s string, groups [][2]int) [][2]int {
	var found [][2]int
	for a := 0; a < len(groups); {
		best := -1
		for b := a; b < len(groups); b++ {
			if b > a && !groupFits(groups[b]) {
				break
			}
			if b > a && b == a+1 && !groupFits(groups[a]) {
				break
			}
			var digits []byte
			for g := a; g <= b; g++ {
				digits = append(digits, s[groups[g][0]:groups[g][1]]...)
			}
			if len(digits) > 19 {
				break
			}
			if isCardNumber(string(digits)) {
				best = b
			}
		}
		if best < 0 {
			a++
			continue
		}
		found = append(found, [2]int{groups[a][0], groups[best][1]})
		a = best + 1
	}
	return found
}

func groupFits(g [2]int) bool { n := g[1] - g[0]; return n >= 3 && n <= 6 }

func isCardNumber(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 || !brandFits(digits) {
		return false
	}
	return luhn(digits)
}

func brandFits(d string) bool {
	n := len(d)
	prefix := func(lo, hi string) bool {
		p := d[:len(lo)]
		return p >= lo && p <= hi
	}
	switch {
	case d[0] == '4':
		return n == 13 || n == 16 || n == 19
	case prefix("51", "55"), prefix("2221", "2720"):
		return n == 16
	case prefix("34", "34"), prefix("37", "37"):
		return n == 15
	case prefix("6011", "6011"), prefix("644", "649"), prefix("65", "65"):
		return n >= 16 && n <= 19
	case prefix("3528", "3589"):
		return n >= 16 && n <= 19
	case prefix("300", "305"), prefix("36", "36"), prefix("38", "39"):
		return n >= 14 && n <= 19
	case prefix("62", "62"):
		return n >= 16 && n <= 19
	case prefix("50", "50"), prefix("56", "58"), prefix("67", "67"):
		return n >= 13 && n <= 19
	}
	return false
}

func luhn(d string) bool {
	sum, double := 0, false
	for i := len(d) - 1; i >= 0; i-- {
		v := int(d[i] - '0')
		if double {
			v *= 2
			if v > 9 {
				v -= 9
			}
		}
		sum += v
		double = !double
	}
	return sum%10 == 0
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func isWordChar(b byte) bool {
	return isDigit(b) || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

func standsAlone(s string, i, j int) bool {
	return (i == 0 || !isWordChar(s[i-1])) && (j == len(s) || !isWordChar(s[j]))
}

func (sh shape) candidates(s string) [][2]int {
	if sh.find != nil {
		return sh.find(s)
	}
	var out [][2]int
	for _, loc := range sh.pattern.FindAllStringIndex(s, -1) {
		out = append(out, [2]int{loc[0], loc[1]})
	}
	return out
}
