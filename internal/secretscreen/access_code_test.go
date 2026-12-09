package secretscreen

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

func digestForCode(norm string) ([sha256.Size]byte, int) {
	return sha256.Sum256([]byte(norm)), utf8.RuneCountInString(norm)
}

func TestAccessCodeDigestScreensStringsAndKeysWithoutPlaintext(t *testing.T) {

	genHash, genLen := digestForCode("23456789ABCD")
	set := Held().WithAccessCodeDigest(genHash, genLen)

	for _, tc := range []struct {
		name    string
		content string
		want    string
	}{
		{"grouped", "code: 2345-6789-ABCD.", "code: [secret removed: held secret]."},
		{"ungrouped", "code: 23456789ABCD.", "code: [secret removed: held secret]."},
		{"lowercase_and_spaces", "code: 2345 6789 abcd.", "code: [secret removed: held secret]."},
		{"url_fragment", "https://abc.id.example.test/auth/link#2345-6789-ABCD", "https://abc.id.example.test/auth/link#[secret removed: held secret]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(map[string]any{"id": "e1", "content": tc.content, "model_id": "m"})
			canon, err := canonicaljson.CanonicalizeV1(raw)
			if err != nil {
				t.Fatal(err)
			}
			out, hits, err := Screen(ledger.EventExperienceCreate, canon, set)
			if err != nil {
				t.Fatalf("Screen: %v", err)
			}
			if len(hits) != 1 || hits[0] != (Hit{Field: "content", Kind: KindHeld}) {
				t.Fatalf("hits = %+v, want [{content held secret}]", hits)
			}
			var got map[string]any
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			if got["content"] != tc.want {
				t.Fatalf("content = %q, want %q", got["content"], tc.want)
			}
		})
	}

	ownHash, ownLen := digestForCode("MY0WN11C0DE2026")
	ownSet := Held().WithAccessCodeDigest(ownHash, ownLen)
	raw, _ := json.Marshal(map[string]any{
		"id":      "e2",
		"content": "typed as my-own-il code 2026 here",
		"raw":     map[string]any{"my own il-code-2026": "val"},
	})
	canon, err := canonicaljson.CanonicalizeV1(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, hits, err := Screen(ledger.EventExperienceCreate, canon, ownSet)
	if err != nil {
		t.Fatalf("Screen operator code: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("hits = %+v, want 2 (value + object key)", hits)
	}
	if strings.Contains(string(out), "my-own-il") || strings.Contains(string(out), "my own il") {
		t.Fatalf("operator-chosen code leaked in screened JSON: %s", out)
	}
}

func TestAccessCodeDigestScreensAndRefusesJSONNumbersPreservingUnrelated(t *testing.T) {

	for _, code := range []string{"123456789012", "123456789012345"} {
		t.Run("digits_"+code, func(t *testing.T) {
			h, n := digestForCode(code)
			set := Held().WithAccessCodeDigest(h, n)

			payload := []byte(`{"content":"ok","id":"e_num","model_id":"clean-model","raw":{"match":` + code + `,"neg":-42,"ratio":3.14,"sibling":123456789013},"source_turn":42}`)
			canon, err := canonicaljson.CanonicalizeV1(payload)
			if err != nil {
				t.Fatal(err)
			}
			out, hits, err := Screen(ledger.EventExperienceCreate, canon, set)
			if err != nil {
				t.Fatalf("Screen numeric match: %v", err)
			}
			if len(hits) != 1 || hits[0].Kind != KindHeld {
				t.Fatalf("hits = %+v, want 1 KindHeld hit", hits)
			}
			if strings.Contains(string(out), code) {
				t.Fatalf("digit-only code %s remained in screened JSON: %s", code, out)
			}
			if !strings.Contains(string(out), `"match":"[secret removed: held secret]"`) {
				t.Fatalf("matched numeric field not replaced with marker: %s", out)
			}
			for _, want := range []string{`"source_turn":42`, `"sibling":123456789013`, `"neg":-42`, `"ratio":3.14`} {
				if !strings.Contains(string(out), want) {
					t.Errorf("unrelated number %s altered in %s", want, out)
				}
			}

			clean := []byte(`{"content":"ok","id":"e_clean","model_id":"clean-model","source_turn":123456789013}`)
			cleanCanon, err := canonicaljson.CanonicalizeV1(clean)
			if err != nil {
				t.Fatal(err)
			}
			cleanOut, cleanHits, err := Screen(ledger.EventExperienceCreate, cleanCanon, set)
			if err != nil || len(cleanHits) != 0 {
				t.Fatalf("clean unrelated number payload: hits=%+v err=%v", cleanHits, err)
			}
			if string(cleanOut) != string(cleanCanon) {
				t.Fatalf("clean payload altered: got %s, want %s", cleanOut, cleanCanon)
			}

			refusePayload := []byte(`{"content":"ok","id":"e_ref","model_id":` + code + `}`)
			refuseCanon, err := canonicaljson.CanonicalizeV1(refusePayload)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = Screen(ledger.EventExperienceCreate, refuseCanon, set)
			var refused *RefusedError
			if !errors.As(err, &refused) || !errors.Is(err, ErrRefused) || refused.Field != "model_id" || refused.Kind != KindHeld {
				t.Fatalf("refuses-policy numeric model_id = %v; want *RefusedError{model_id, held secret}", err)
			}

			removed, kept, err := Find(ledger.EventExperienceCreate, refuseCanon, set)
			if err != nil || len(removed) != 0 || len(kept) != 1 || kept[0] != (Hit{Field: "model_id", Kind: KindHeld}) {
				t.Fatalf("Find on numeric refuses-policy field: removed=%+v kept=%+v err=%v", removed, kept, err)
			}
		})
	}
}

func TestAccessCodeDigestBoundedAllocsAndCoalescing(t *testing.T) {

	hPer, nPer := digestForCode("AAAAAAAAAAAA")
	wPer := walker{accessCode: Held().WithAccessCodeDigest(hPer, nPer).accessCode}
	spans := wPer.findAccessCodeSpans("x AAAAAAAAAAAAAAA y")
	if len(spans) != 1 || spans[0] != (span{i: 2, j: 17, kind: KindHeld}) {
		t.Fatalf("overlapping spans = %+v, want single coalesced span [2,17)", spans)
	}
	canon, err := canonicaljson.CanonicalizeV1([]byte(`{"content":"x AAAAAAAAAAAAAAA y","id":"e_ov"}`))
	if err != nil {
		t.Fatal(err)
	}
	out, hits, err := Screen(ledger.EventExperienceCreate, canon, Held().WithAccessCodeDigest(hPer, nPer))
	if err != nil || len(hits) != 1 || !strings.Contains(string(out), `"content":"x [secret removed: held secret] y"`) {
		t.Fatalf("coalesced screen: out=%s hits=%+v err=%v", out, hits, err)
	}

	h, n := digestForCode("23456789ABCD")
	w := walker{accessCode: Held().WithAccessCodeDigest(h, n).accessCode}
	shortText := strings.Repeat("ordinary prose without secret ", 9)
	longText := strings.Repeat("ordinary prose without secret ", 2200)

	benchBytes := func(s string) (int64, int64) {
		res := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if got := w.findAccessCodeSpans(s); len(got) != 0 {
					b.Fatalf("unexpected match in ordinary text: %+v", got)
				}
			}
		})
		return res.AllocsPerOp(), res.AllocedBytesPerOp()
	}

	shortAllocs, shortBytes := benchBytes(shortText)
	longAllocs, longBytes := benchBytes(longText)
	if longBytes > 8192 {
		t.Fatalf("66 KiB scan allocated %d B/op (%d allocs/op), want <= 8192 B/op (O(normRunes))", longBytes, longAllocs)
	}
	if longBytes > shortBytes*2+1024 {
		t.Fatalf("allocation scaled with input length: short=%d B/op (%d allocs), long=%d B/op (%d allocs)", shortBytes, shortAllocs, longBytes, longAllocs)
	}
}
