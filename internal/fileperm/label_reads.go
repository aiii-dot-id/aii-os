package fileperm

import "strings"

func DeniesLowRead(sddl string) bool {
	rest, ok := strings.CutPrefix(sddl, "S:")
	if !ok {
		return false
	}
	for strings.HasPrefix(rest, "(") {
		end := strings.IndexByte(rest, ')')
		if end < 0 {
			return false
		}
		f := strings.Split(rest[1:end], ";")
		rest = rest[end+1:]
		if len(f) != 6 || f[0] != "ML" {
			continue
		}

		if hasWord(f[1], "IO") || !hasWord(f[2], "NR") {
			return false
		}
		return f[5] == "ME" || f[5] == "HI" || f[5] == "SI"
	}
	return false
}

func hasWord(words, word string) bool {
	for i := 0; i+2 <= len(words); i += 2 {
		if words[i:i+2] == word {
			return true
		}
	}
	return false
}
