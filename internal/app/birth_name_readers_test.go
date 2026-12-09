package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/crypto"
	"github.com/aiii-dot-id/aii-os/internal/install"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
	"github.com/aiii-dot-id/aii-os/internal/store"
)

// EVERY READER OF A BIRTH'S NAME READS THE SAME PAYLOAD THE SAME WAY:
// the boot (birthNameOf), the store's mirror (Store.IdentityName) and the slot list
// (install.BornAt), each given one signed birth record holding the same name member. An absent
// member and a blank one are known empty names, as is the historical word; a member that is null
// or not a string is not read anywhere: the boot says unread, the mirror says not read, and the
// slot list could not tell, never "born, no name".
func TestEveryReaderOfABirthsNameReadsItTheSameWay(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		how     string
		payload string
		name    string
		read    bool
	}{
		{"a name", `{"name":"TestIdentity"}`, "TestIdentity", true},
		{"the historical word", `{"name":"Unnamed"}`, "", true},
		{"a blank name", `{"name":"  "}`, "", true},
		{"no name member", `{"fingerprint":"0f0f"}`, "", true},
		{"a null name member", `{"name":null}`, "", false},
		{"a number for a name", `{"name":7}`, "", false},
		{"an object for a name", `{"name":{"first":"TestIdentity"}}`, "", false},
	} {
		t.Run(c.how, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "ledger.jsonl")
			lg, err := ledger.New(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := lg.Append(ledger.EventRing0Genesis, 0, json.RawMessage(c.payload), kp); err != nil {
				t.Fatalf("rig: %v", err)
			}
			lg.Close()
			events, err := ledger.ReadAll(path)
			if err != nil || len(events) != 1 {
				t.Fatalf("rig: %v", err)
			}

			if name, read := ledger.BirthNameOf(events[0].Payload); name != c.name || read != c.read {
				t.Errorf("ledger.BirthNameOf: %q, %v; want %q, %v", name, read, c.name, c.read)
			}
			if got := birthNameOf(events[0].Payload); got != (birthRead{name: c.name, read: c.read}) {
				t.Errorf("the boot: %+v; want {%q %v}", got, c.name, c.read)
			}

			st, err := store.NewForTest(filepath.Join(dir, "aii.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if err := st.Materialize(&events[0]); err != nil {
				t.Fatalf("rig: the mirror refused the birth: %v", err)
			}
			if name, ok := st.IdentityName(); name != c.name || ok != c.read {
				t.Errorf("the mirror: %q, %v; want %q, %v", name, ok, c.name, c.read)
			}

			slot, err := install.Create(t.TempDir(), 0)
			if err != nil {
				t.Fatal(err)
			}
			b := install.BornAt(slot, path)
			want := install.BornNoName
			switch {
			case !c.read:
				want = install.CouldNotTell
			case c.name != "":
				want = install.BornNamed
			}
			if b.State != want || b.Name != c.name {
				t.Errorf("the slot list: %+v (%q); want state %v, name %q", b, b.Says(), want, c.name)
			}
		})
	}
}
