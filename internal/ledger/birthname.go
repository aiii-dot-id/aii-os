package ledger

import (
	"bytes"
	"encoding/json"
	"strings"
)

const historicalNoName = "Unnamed"

func BirthName(name string) string {
	if n := strings.TrimSpace(name); n != historicalNoName {
		return n
	}
	return ""
}

func BirthNameOf(payload []byte) (name string, read bool) {
	var members map[string]json.RawMessage
	if json.Unmarshal(payload, &members) != nil || members == nil {
		return "", false
	}
	raw, ok := members["name"]
	if !ok {
		return "", true
	}
	var n string
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) || json.Unmarshal(raw, &n) != nil {
		return "", false
	}
	return BirthName(n), true
}
