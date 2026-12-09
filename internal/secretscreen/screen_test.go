package secretscreen

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func canon(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	out, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func decode(t *testing.T, raw []byte, v any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}

// noTrace fails when any of the secret's text is in s. A secret's every 8-character stretch is
// looked for, so no part of it is in what the screen says.
func noTrace(t *testing.T, where, s, secret string) {
	t.Helper()
	for i := 0; i+8 <= len(secret); i++ {
		if strings.Contains(s, secret[i:i+8]) {
			t.Errorf("%s carries part of the secret (%q): %q", where, secret[i:i+8], s)
			return
		}
	}
}

// A PAYLOAD WITH NO MATCH is the same bytes, not decoded and written again.
func TestAPayloadWithNoMatchIsTheSameBytes(t *testing.T) {
	raw := canon(t, map[string]any{"content": "an ordinary note", "id": "note-1", "model_id": "claude-opus-5-5"})
	out, hits, err := Screen(ledger.EventExperienceCreate, raw, Held("Qwertyuiopasdfghjklzxcvbnm"))
	if err != nil || hits != nil {
		t.Fatalf("screen: %v %+v", err, hits)
	}
	if &out[0] != &raw[0] || !bytes.Equal(out, raw) {
		t.Fatal("a payload with no match was rewritten")
	}
}

// ONLY THE MATCH CHANGES (revision 7 item 1): a payload with one hit, every other member a number
// (the largest int64, a long-mantissa float, a negative exponent), a nested array, an escaped
// string and a nested object, comes out canonical and equal to the input in every member but the
// replaced one.
func TestOnlyTheMatchChanges(t *testing.T) {
	key := "sk-ant-api03-" + rep("K9x", 10)
	raw := []byte(`{"a":9223372036854775807,"b":0.10000000000000000555,"c":0.0000001,"content":"x ` + key + ` y","d":[1,[2,{"e":"é\"\\\n"}],null,true],"f":{"g":-0.5}}`)
	in, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, hits, err := Screen(ledger.EventExperienceCreate, in, HeldSet{})
	if err != nil {
		t.Fatal(err)
	}
	if again, err := canonicaljson.CanonicalizeV1(out); err != nil || !bytes.Equal(again, out) {
		t.Fatalf("the screened payload is not canonical: %v\n%s\n%s", err, out, again)
	}
	want := bytes.Replace(in, []byte(key), []byte(Marker(KindAPIKey)), 1)
	if !bytes.Equal(out, want) {
		t.Fatalf("screened:\n%s\nwant:\n%s", out, want)
	}
	if len(hits) != 1 || hits[0] != (Hit{Field: "content", Kind: KindAPIKey}) {
		t.Fatalf("hits %+v", hits)
	}
}

// A MEMBER'S NAME IS SCREENED (revision 5 item 6): a key that is a secret is replaced; two that
// would be one marker are numbered; the report names the place, never the name; and a number
// beside it is byte-equal.
func TestAMembersNameIsScreened(t *testing.T) {
	k1 := "sk-ant-api03-" + rep("N4m", 10)
	k2 := "sk-ant-api03-" + rep("M3n", 10)
	raw := []byte(`{"cites":{"` + k1 + `":1,"` + k2 + `":2,"plain":18446744073709551615},"id":"note-1"}`)
	in, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, hits, err := Screen(ledger.EventExperienceCreate, in, HeldSet{})
	if err != nil {
		t.Fatal(err)
	}
	m := Marker(KindAPIKey)
	want := `{"cites":{"` + m + `":2,"` + m + `#2":1,"plain":18446744073709551615},"id":"note-1"}`
	if k1 < k2 {
		want = `{"cites":{"` + m + `":1,"` + m + `#2":2,"plain":18446744073709551615},"id":"note-1"}`
	}
	if string(out) != want {
		t.Fatalf("screened:\n%s\nwant:\n%s", out, want)
	}
	if len(hits) != 2 {
		t.Fatalf("hits %+v", hits)
	}
	for _, h := range hits {
		if !strings.HasPrefix(h.Field, "the name of cites.#") {
			t.Errorf("a key's report names %q", h.Field)
		}
		for _, k := range []string{k1, k2} {
			noTrace(t, "the report", h.Field+Sentence(h), k)
		}
	}
}

// A REPORT NAMES A DECLARED MEMBER BY ITS NAME and any other by its place, so it never carries a
// name the payload chose.
func TestAReportNamesAPlaceNeverAChosenName(t *testing.T) {
	key := "AKIA" + rep("Q7", 8)
	raw := canon(t, map[string]any{
		"content":     key,
		"origin_refs": []any{map[string]any{"kind": "turn", "id": key}},
		"zz-chosen":   map[string]any{"inner-name": key},
		"list":        []any{"a", key},
	})
	_, hits, err := Screen(ledger.EventBeliefUpsert, raw, HeldSet{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, h := range hits {
		got = append(got, h.Field)
	}
	// canonical order: content, list, origin_refs, zz-chosen; content and origin_refs are
	// belief.upsert's own.
	want := []string{"content", "#1[1]", "origin_refs[0].id", "#3.#0"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("fields %q, want %q", got, want)
	}
	for _, f := range got {
		if strings.Contains(f, "chosen") || strings.Contains(f, "inner") || strings.Contains(f, "list") {
			t.Errorf("a report names a chosen name: %q", f)
		}
	}
}

// THE SENTENCE is the one ruled, with the article the kind takes.
func TestTheSentenceIsTheOneRuled(t *testing.T) {
	for _, c := range []struct {
		h    Hit
		want string
	}{
		{Hit{"content", KindAPIKey}, "Removed before it was signed: an api key in content. The record shows the marker in its place."},
		{Hit{"operator_approval_excerpt", KindCard}, "Removed before it was signed: a card number in operator_approval_excerpt. The record shows the marker in its place."},
		{Hit{"the name of #2", KindHeld}, "Removed before it was signed: a held secret in the name of #2. The record shows the marker in its place."},
	} {
		if got := Sentence(c.h); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}

// A CARD NUMBER WRITTEN AS A NUMBER is replaced by the marker, a text; other numbers are not.
func TestACardNumberWrittenAsANumberIsReplaced(t *testing.T) {
	raw := []byte(`{"confidence":4111111111111111,"id":"b-1","ring":1763520000000}`)
	out, hits, err := Screen(ledger.EventBeliefUpsert, raw, HeldSet{})
	if err != nil {
		t.Fatal(err)
	}
	want := `{"confidence":"` + Marker(KindCard) + `","id":"b-1","ring":1763520000000}`
	if string(out) != want || len(hits) != 1 || hits[0].Field != "confidence" {
		t.Fatalf("%s %+v", out, hits)
	}
}

// MODEL_ID REFUSES (revision 6 item 2, revision 8 item 3): a shape, a held value that is the
// whole of it of any length or alphabet, or a held value of minHeldAnywhere or more inside it;
// and an ordinary model survives byte-equal with that held value still in the set.
func TestTheModelStampRefuses(t *testing.T) {
	shapeless := "QwErTyUiOpAsDfGhJkLzXcVbNmQwErTy" // 32 letters, no shape
	short := "abc"
	held := Held(shapeless, short)
	for _, c := range []struct {
		how   string
		model string
		kind  Kind
	}{
		{"an api key's shape", "sk-ant-api03-" + rep("M0d", 10), KindAPIKey},
		{"a held value with no shape, the whole of it", shapeless, KindHeld},
		{"a short held value, the whole of it", short, KindHeld},
		{"a held value inside a longer model string", "provider/" + shapeless + "/v1", KindHeld},
	} {
		raw := canon(t, map[string]any{"content": "a note", "id": "note-1", "model_id": c.model})
		out, hits, err := Screen(ledger.EventExperienceCreate, raw, held)
		var refused *RefusedError
		if !errors.As(err, &refused) || !errors.Is(err, ErrRefused) || out != nil || hits != nil {
			t.Fatalf("%s: not refused: %v %s %+v", c.how, err, out, hits)
		}
		if refused.Field != "model_id" || refused.Kind != c.kind {
			t.Errorf("%s: refused as %+v", c.how, refused)
		}
		noTrace(t, c.how+": the refusal", err.Error(), c.model)
	}
	for _, model := range []string{"claude-opus-5-5", "anthropic/claude-opus-5-5-20261101", "abcd"} {
		raw := canon(t, map[string]any{"content": "a note", "id": "note-1", "model_id": model})
		out, hits, err := Screen(ledger.EventExperienceCreate, raw, held)
		if err != nil || hits != nil || !bytes.Equal(out, raw) {
			t.Errorf("an ordinary model %q: %v %+v", model, err, hits)
		}
	}
}

// WHAT A SIGNATURE ALREADY COVERS REFUSES, its machine values are exempt, and the exemption is the
// event type's, not a name's (revision 6 item 3).
func TestAttestedFieldsRefuseAndMachineValuesAreExempt(t *testing.T) {
	key := "AKIA" + rep("W1", 8)
	receipt := func(field string) map[string]any {
		r := map[string]any{
			"identity_id": "id-1", "previous_witnessed_ledger_ordinal": 3, "previous_witnessed_ledger_hash": "sha256:" + rep("ab", 32),
			"ledger_ordinal": 4, "ledger_hash": "sha256:" + rep("cd", 32), "witnessed_at": "2026-11-19T03:12:09Z",
			"witness_key_id": "wk-1", "witness_sig_b64": rep("Zm9v", 22),
		}
		if field != "" {
			r[field] = key
		}
		return map[string]any{"receipt": r, "model_id": "claude-opus-5-5"}
	}
	clean := canon(t, receipt(""))
	if out, hits, err := Screen(ledger.EventSystemWitnessed, clean, HeldSet{}); err != nil || hits != nil || !bytes.Equal(out, clean) {
		t.Fatalf("a clean receipt: %v %+v", err, hits)
	}
	for _, f := range []string{"witnessed_at", "identity_id"} {
		_, _, err := Screen(ledger.EventSystemWitnessed, canon(t, receipt(f)), HeldSet{})
		var refused *RefusedError
		if !errors.As(err, &refused) || refused.Field != "receipt."+f {
			t.Errorf("a shape in the receipt's %s: %v", f, err)
		}
	}
	for _, f := range []string{"witness_sig_b64", "ledger_hash", "witness_key_id", "previous_witnessed_ledger_hash"} {
		raw := canon(t, receipt(f))
		if out, hits, err := Screen(ledger.EventSystemWitnessed, raw, HeldSet{}); err != nil || hits != nil || !bytes.Equal(out, raw) {
			t.Errorf("the receipt's machine value %s was screened: %v %+v", f, err, hits)
		}
	}
	// The same names on an ordinary type are screened and marked.
	raw := canon(t, map[string]any{"id": "note-1", "witness_sig_b64": key, "public_key": key, "ledger_hash": key, "signature": key})
	out, hits, err := Screen(ledger.EventExperienceCreate, raw, HeldSet{})
	if err != nil || len(hits) != 4 || bytes.Contains(out, []byte(key)) {
		t.Fatalf("machine names on an ordinary type: %v %+v %s", err, hits, out)
	}

	birth := func(field string) map[string]any {
		b := map[string]any{
			"name": "Mira", "ring0_content": "the constitution", "ring0_provenance": "platform", "ring0_bundle_b64": rep("QUJD", 30),
			"ring0_bundle_payload_sha": rep("ef", 32), "ring0_identity_sig": rep("c2ln", 22), "ring0_sig_alg": "ed25519",
			"public_key": rep("cHVi", 11), "public_key_alg": "ed25519", "fingerprint": rep("0f", 16),
		}
		if field != "" {
			b[field] = key
		}
		return b
	}
	for _, f := range []string{"ring0_content", "ring0_provenance", "ring0_bundle_b64"} {
		_, _, err := Screen(ledger.EventRing0Genesis, canon(t, birth(f)), HeldSet{})
		if !errors.Is(err, ErrRefused) {
			t.Errorf("a shape in the birth's %s: %v", f, err)
		}
	}
	for _, f := range []string{"ring0_identity_sig", "public_key", "fingerprint", "ring0_bundle_payload_sha"} {
		raw := canon(t, birth(f))
		if out, _, err := Screen(ledger.EventRing0Genesis, raw, HeldSet{}); err != nil || !bytes.Equal(out, raw) {
			t.Errorf("the birth's machine value %s was screened: %v", f, err)
		}
	}
	out, hits, err = Screen(ledger.EventRing0Genesis, canon(t, birth("name")), HeldSet{})
	if err != nil || len(hits) != 1 || hits[0].Field != "name" || bytes.Contains(out, []byte(key)) {
		t.Errorf("the birth's name is screened as text: %v %+v", err, hits)
	}
}

// THE INPUT MUST BE ONE JSON VALUE: anything after it is refused, never signed.
func TestTheInputMustBeOneValue(t *testing.T) {
	if _, _, err := Screen(ledger.EventExperienceCreate, []byte(`{"id":"a"} {"id":"b"}`), HeldSet{}); err == nil {
		t.Fatal("two values were screened as one")
	}
}

// A REPLACED NAME NEVER TAKES A NAME THAT STAYS: a payload that already holds
// marker-like names, beside two names that are secrets, keeps every unaffected member as it was,
// and each replaced name takes the first free number.
func TestAReplacedNameNeverTakesANameThatStays(t *testing.T) {
	m := Marker(KindAPIKey)
	k1 := "sk-ant-api03-" + rep("Rn1", 10)
	k2 := "sk-ant-api03-" + rep("Rn2", 10)
	raw := []byte(`{"raw":{"` + m + `":"kept","` + m + `#2":"kept too","` + k1 + `":"one","` + k2 + `":"two","plain":1}}`)
	in, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, hits, err := Screen(ledger.EventExperienceCreate, in, HeldSet{})
	if err != nil {
		t.Fatalf("a valid payload was refused: %v", err)
	}
	var got struct{ Raw map[string]any }
	decode(t, out, &got)
	want := map[string]any{m: "kept", m + "#2": "kept too", m + "#3": "one", m + "#4": "two", "plain": json.Number("1")}
	if len(got.Raw) != len(want) || len(hits) != 2 {
		t.Fatalf("screened %s, hits %+v", out, hits)
	}
	for k, v := range want {
		if got.Raw[k] != v {
			t.Errorf("%q: %v, want %v (%s)", k, got.Raw[k], v, out)
		}
	}
}
