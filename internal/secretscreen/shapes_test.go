package secretscreen

import (
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// The synthetic values here are built at run time, so no line of this file has a credential's
// shape for a scanner to find; none is a real credential.
func rep(c string, n int) string { return strings.Repeat(c, n) }

// screenText screens one note's content and returns it.
func screenText(t *testing.T, content string, held HeldSet) (string, []Hit) {
	t.Helper()
	raw := canon(t, map[string]any{"content": content, "id": "note-1"})
	out, hits, err := Screen(ledger.EventExperienceCreate, raw, held)
	if err != nil {
		t.Fatalf("screen: %v", err)
	}
	var got map[string]any
	decode(t, out, &got)
	return got["content"].(string), hits
}

// EACH SHAPE IS FOUND, standing alone, inside a sentence, and at
// a text's edges; and the marker names its kind.
func TestEachShapeIsFound(t *testing.T) {
	for _, c := range []struct {
		row   string
		value string
		kind  Kind
	}{
		{"anthropic key", "sk-ant-api03-" + rep("A1b2", 6), KindAPIKey},
		{"openai project key", "sk-proj-" + rep("Zz9_", 6), KindAPIKey},
		{"openai key", "sk-" + rep("a1B2", 12), KindAPIKey},
		{"google key", "AIza" + rep("Sy", 17) + "x", KindAPIKey},
		{"github token", "ghp_" + rep("aB3", 12), KindAPIKey},
		{"github oauth token", "gho_" + rep("Cd4", 12), KindAPIKey},
		{"github fine-grained token", "github_pat_" + rep("11AbC_", 5), KindAPIKey},
		{"aws access key", "AKIA" + rep("Q7", 8), KindAPIKey},
		{"aws session key", "ASIA" + rep("Z0", 8), KindAPIKey},
		{"slack token", "xoxb-" + rep("1234-", 3) + "abcdEFGH", KindAPIKey},
		{"stripe live key", "sk_" + "live_" + rep("a9", 12), KindAPIKey},
		{"stripe restricted key", "rk_" + "live_" + rep("b8", 12), KindAPIKey},
		{"private key block", "-----BEGIN " + "PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEI" + rep("x", 20) + "\n-----END PRIVATE KEY-----", KindPrivateKey},
		{"rsa private key block", "-----BEGIN RSA " + "PRIVATE KEY-----\n" + rep("QUJD", 16) + "\n-----END RSA PRIVATE KEY-----", KindPrivateKey},
		{"bearer token", "Bearer " + rep("eyJ0", 6) + ".x_y-z", KindBearer},
		{"bearer token, lower case", "bearer " + rep("Tk", 12), KindBearer},
		{"json web token", "eyJ" + rep("hbGc", 4) + ".eyJ" + rep("zdWI", 4) + "." + rep("SflK", 6), KindBearer},
		{"visa", "4111111111111111", KindCard},
		{"visa, grouped", "4111 1111 1111 1111", KindCard},
		{"visa, dashed", "4111-1111-1111-1111", KindCard},
		{"mastercard", "5555555555554444", KindCard},
		{"mastercard 2-series", "2223003122003222", KindCard},
		{"american express, grouped", "3782 822463 10005", KindCard},
		{"discover", "6011111111111117", KindCard},
		{"jcb", "3530111333300000", KindCard},
		{"diners", "30569309025904", KindCard},
		{"unionpay", "6200000000000005", KindCard},
	} {
		t.Run(c.row, func(t *testing.T) {
			for _, form := range []struct{ how, text, want string }{
				{"alone", c.value, Marker(c.kind)},
				{"in a sentence", "the value is " + c.value + " and that is all", "the value is " + Marker(c.kind) + " and that is all"},
				{"after a colon", "key:" + c.value, "key:" + Marker(c.kind)},
				{"in quotes", `"` + c.value + `".`, `"` + Marker(c.kind) + `".`},
			} {
				got, hits := screenText(t, form.text, HeldSet{})
				if got != form.want {
					t.Errorf("%s: screened to %q, want %q", form.how, got, form.want)
				}
				if len(hits) != 1 || hits[0].Kind != c.kind || hits[0].Field != "content" {
					t.Errorf("%s: hits %+v, want one %s in content", form.how, hits, c.kind)
				}
			}
		})
	}
}

// A CARD NUMBER IS FOUND WITH WHAT IS WRITTEN AFTER IT, and a longer run of digits is not cut
// into one.
func TestACardNumberIsFoundBesideOtherDigits(t *testing.T) {
	for _, c := range []struct{ text, want string }{
		{"4111 1111 1111 1111 123", Marker(KindCard) + " 123"},
		{"4111111111111111 exp 12/27 cvv 123", Marker(KindCard) + " exp 12/27 cvv 123"},
		{"order 12 4111 1111 1111 1111", "order 12 " + Marker(KindCard)},
		{"cards 4111111111111111, 5555555555554444.", "cards " + Marker(KindCard) + ", " + Marker(KindCard) + "."},
		{"41111111111111110000", "41111111111111110000"},
		{"x4111111111111111", "x4111111111111111"},
		{"4111111111111111y", "4111111111111111y"},
	} {
		if got, _ := screenText(t, c.text, HeldSet{}); got != c.want {
			t.Errorf("%q screened to %q, want %q", c.text, got, c.want)
		}
	}
}

// WHAT MUST NEVER BE CUT: the ledger is full of digests, commit ids, UUIDs, key
// fingerprints, record ids and timestamps. Each passes byte-equal, alone and in a sentence, with
// a held set that holds none of them.
func TestWhatTheLedgerIsFullOfIsNeverCut(t *testing.T) {
	held := Held("a-held-value-of-some-length")
	for _, value := range []string{
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		"0123456789012345678901234567890123456789012345678901234567890123",
		"fa7b8a08ec34d0c9a1b2c3d4e5f60718293a4b5c",
		"fa7b8a08",
		"3a8e2c868",
		"0200db577cb7",
		"123e4567-e89b-12d3-a456-426614174000",
		"12345678-1234-1234-1234-123456789012",
		"4f:3a:9c:00:11:22:33:44:55:66:77:88:99:aa:bb:cc",
		"SHA256:" + rep("AbCd", 10) + "Ef9",
		"01HZX5V8J3Q4R6S7T8V9W0XYZA",
		"note-1763520000000-4f3a",
		"1763520000000",
		"1763520000000000000",
		"2026-11-19T03:12:09.123456789Z",
		"20261119-031209Z",
		"4111111111111112",
		"4111 1111 1111 1112",
		"9223372036854775807",
		"claude-opus-5-5",
		"anthropic/claude-opus-5-5-20261101",
		"sk-short",
		"bearer token",
		"the skeleton key-----BEGIN nothing",
	} {
		for _, text := range []string{value, "see " + value + " here."} {
			got, hits := screenText(t, text, held)
			if got != text || len(hits) != 0 {
				t.Errorf("%q was cut: %q, %+v", text, got, hits)
			}
		}
	}
}

// A PRIVATE KEY BLOCK WITH NO END is removed to the text's end.
func TestAPrivateKeyBlockWithNoEndIsRemovedToTheEnd(t *testing.T) {
	text := "here: -----BEGIN EC " + "PRIVATE KEY-----\nMHcCAQEE" + rep("q", 40)
	got, hits := screenText(t, text, HeldSet{})
	if got != "here: "+Marker(KindPrivateKey) || len(hits) != 1 {
		t.Fatalf("screened to %q, %+v", got, hits)
	}
}

// A HELD VALUE is found anywhere from minHeldAnywhere characters, whatever its alphabet; a shorter
// one is not cut out of ordinary text.
func TestAHeldValueIsFoundAnywhere(t *testing.T) {
	long := "Qwertyuiopasdfghjklzxcvbnm" // no shape
	short := "hunter2xyz"                // shorter than minHeldAnywhere
	held := Held(long, short, "  ")
	got, hits := screenText(t, "a "+long+" b "+short+" c "+long, held)
	want := "a " + Marker(KindHeld) + " b " + short + " c " + Marker(KindHeld)
	if got != want || len(hits) != 2 {
		t.Fatalf("screened to %q (%+v), want %q", got, hits, want)
	}
	if held.Len() != 2 {
		t.Fatalf("a blank value was held: %d", held.Len())
	}
}
