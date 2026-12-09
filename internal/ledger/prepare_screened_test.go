package ledger

import (
	"bytes"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
)

// A MEMBER NAMED TWICE IS REFUSED UNDER EVERY STAMP: the stamp
// reads the top level into a map, which keeps one of two members of one name, so the ledger's
// own refusal runs first, on the bytes as marshaled. A top-level and a nested duplicate, under the
// current model, a per-call model and no model, each refused as ErrDuplicateMember and as the
// canonical form's refusal both, its text holding no byte of the name (a synthetic api key's
// shape), and nothing appended. The bytes are raw JSON, as only raw JSON can carry them.
func TestAMemberNamedTwiceIsRefusedUnderEveryStamp(t *testing.T) {
	name := "sk-ant-api03-" + strings.Repeat("Tw1", 10)
	shaped := "AKIA" + strings.Repeat("Z9", 8)
	payloads := map[string]json.RawMessage{
		"at the top": json.RawMessage(`{"content":"a","id":"e1","` + name + `":1,"` + name + `":2}`),
		"nested":     json.RawMessage(`{"content":"a","id":"e1","raw":{"` + name + `":1,"` + name + `":2}}`),
		// Revision 7 item 1's two arms: a plain name, without and with a shaped secret elsewhere.
		"nested, a plain name":                     json.RawMessage(`{"content":"a","id":"e1","raw":{"x":1,"x":2}}`),
		"nested, a plain name, a secret elsewhere": json.RawMessage(`{"content":"` + shaped + `","id":"e1","raw":{"x":1,"x":2}}`),
	}
	for where, payload := range payloads {
		for _, stamp := range []string{"current", "per call", "none"} {
			dir := t.TempDir()
			l, err := New(filepath.Join(dir, "ledger.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			var prepErr error
			switch stamp {
			case "current":
				l.SetModelID("claude-opus-5-5")
				_, prepErr = l.PreparePayload(payload)
			case "per call":
				_, prepErr = l.PreparePayloadWithModel(payload, "claude-opus-5-5")
			case "none":
				_, prepErr = l.PreparePayload(payload)
			}
			_, appendErr := l.Append(EventExperienceCreate, 3, payload, testKeyPair(t))
			for _, err := range []error{prepErr, appendErr} {
				if !errors.Is(err, canonicaljson.ErrDuplicateMember) || !errors.Is(err, canonicaljson.ErrCanonicalJSONInvalid) {
					t.Errorf("%s, stamp %s: %v", where, stamp, err)
					continue
				}
				if strings.Contains(err.Error(), "Tw1") || strings.Contains(err.Error(), "sk-") {
					t.Errorf("%s, stamp %s: the refusal names the member: %v", where, stamp, err)
				}
			}
			if l.LastSeq() != 0 {
				t.Errorf("%s, stamp %s: appended", where, stamp)
			}
			l.Close()
		}
	}
}

// INVALID UTF-8 IS REFUSED BEFORE ANY SCREEN, carried as raw JSON in a nested member and in a
// member's name: as a Go string, Marshal would repair it first (revision 8 item 1).
func TestInvalidUTF8IsRefusedAsRawJSON(t *testing.T) {
	l, err := New(filepath.Join(t.TempDir(), "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	called := false
	screen := func(EventType, []byte) ([]byte, error) { called = true; return nil, errors.New("not reached") }
	for _, raw := range []string{
		"{\"content\":\"a\",\"raw\":{\"x\":\"\xff\xfe\"}}",
		"{\"content\":\"a\",\"raw\":{\"\xff\":1}}",
		"{\"content\":\"AKIA" + strings.Repeat("Z9", 8) + "\",\"raw\":{\"x\":\"\xff\xfe\"}}",
	} {
		_, err := l.PreparePayloadScreened(EventExperienceCreate, json.RawMessage(raw), "claude-opus-5-5", screen)
		if !errors.Is(err, canonicaljson.ErrCanonicalJSONInvalid) {
			t.Errorf("%q: %v", raw, err)
		}
	}
	if called {
		t.Error("the screen saw bytes the ledger refuses")
	}
	// Beside it: the same bytes as a Go string are repaired by Marshal, so they are no control.
	repaired, err := json.Marshal(map[string]any{"x": "\xff\xfe"})
	if err != nil || bytes.Contains(repaired, []byte("\xff")) {
		t.Fatalf("Marshal kept invalid UTF-8: %q %v", repaired, err)
	}
}

// THE SCREEN SEES THE STAMPED BYTES, AND WHAT IT RETURNS IS WHAT IS PREPARED (revision 6 item 1):
// the model stamp is in the bytes it is given, under the current model and a per-call one; a
// changed payload is canonical; an unchanged one is the bytes prepared without a screen; a
// refusal is the call's; and no screen at all prepares nothing.
func TestThePreparedPayloadIsTheScreened(t *testing.T) {
	l, err := New(filepath.Join(t.TempDir(), "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	l.SetModelID("current-model")
	payload := map[string]any{"content": "a <b> & c", "id": "e1"}

	var seen []byte
	same := func(_ EventType, b []byte) ([]byte, error) { seen = append([]byte(nil), b...); return b, nil }
	for _, c := range []struct{ model, want string }{{"", "current-model"}, {"per-call-model", "per-call-model"}} {
		got, err := l.PreparePayloadScreened(EventExperienceCreate, payload, c.model, same)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := l.PreparePayloadWithModel(payload, c.want)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got.Bytes(), plain.Bytes()) || !bytes.Equal(seen, plain.Bytes()) {
			t.Errorf("model %q: the screen saw %s; prepared %s; want %s", c.model, seen, got.Bytes(), plain.Bytes())
		}
		if !bytes.Contains(seen, []byte(`"model_id":"`+c.want+`"`)) {
			t.Errorf("the screen was not given the stamp: %s", seen)
		}
	}

	changed := func(_ EventType, b []byte) ([]byte, error) {
		return []byte(`{"model_id":"current-model","id":"e1","content":"[secret removed: api key]"}`), nil
	}
	got, err := l.PreparePayloadScreened(EventExperienceCreate, payload, "", changed)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"content":"[secret removed: api key]","id":"e1","model_id":"current-model"}`; string(got.Bytes()) != want {
		t.Errorf("prepared %s, want %s", got.Bytes(), want)
	}

	refusal := errors.New("refused by the screen")
	if _, err := l.PreparePayloadScreened(EventExperienceCreate, payload, "", func(EventType, []byte) ([]byte, error) { return nil, refusal }); !errors.Is(err, refusal) {
		t.Errorf("the screen's refusal: %v", err)
	}
	if _, err := l.PreparePayloadScreened(EventExperienceCreate, payload, "", nil); err == nil {
		t.Error("a payload was prepared with no screen")
	}
}
