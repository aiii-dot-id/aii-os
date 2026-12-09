package app

import (
	"encoding/json"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"testing"
)

// WHAT A BOOT READ OF ITS BIRTH ENTRY'S NAME, from
// the payload of the birth its verifying walk kept: a member absent, blank or the historical word
// is a known empty name; a name is that name; a member that is null or not a string, or a payload
// that is not an object, is not understood. Unknown is never "holds no name".
func TestABirthEntrysNameIsReadOrNotKnown(t *testing.T) {
	for _, c := range []struct {
		how     string
		payload string
		want    birthRead
	}{
		{"no name member", `{"ring0_content":"x"}`, birthRead{read: true}},
		{"a blank name", `{"name":"","ring0_content":"x"}`, birthRead{read: true}},
		{"the historical word", `{"name":"Unnamed","ring0_content":"x"}`, birthRead{read: true}},
		{"a name", `{"name":"Mira","ring0_content":"x"}`, birthRead{name: "Mira", read: true}},
		{"a name that is null", `{"name":null,"ring0_content":"x"}`, birthRead{}},
		{"a name that is not a string", `{"name":5,"ring0_content":"x"}`, birthRead{}},
		{"a payload that is not an object", `"Mira"`, birthRead{}},
		{"a payload that is null", `null`, birthRead{}},
		{"an empty object", `{}`, birthRead{read: true}},
	} {
		if got := birthNameOf(json.RawMessage(c.payload)); got != c.want {
			t.Errorf("%s: read %+v, want %+v", c.how, got, c.want)
		}
	}
}

func birthNameOf(payload json.RawMessage) birthRead {
	name, read := ledger.BirthNameOf(payload)
	return birthRead{name: name, read: read}
}
