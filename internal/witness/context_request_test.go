package witness

import (
	"encoding/json"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/canonicaljson"
)

func TestTheRequestThisVersionSignsIsTheVectorsByteForByte(t *testing.T) {
	v := readContextVectors(t)
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var req WitnessRequest
			if err := json.Unmarshal([]byte(c.RequestJSON), &req); err != nil {
				t.Fatal(err)
			}
			keyCanonical, err := canonicaljson.CanonicalizeV1(req.IdentityPublicKey)
			if err != nil {
				t.Fatal(err)
			}
			input, err := RequestSignatureInputWithContext(req, keyCanonical)
			if err != nil {
				t.Fatal(err)
			}
			if string(input) != c.RequestSignatureInput {
				t.Fatalf("the signed input:\ngot  %q\nwant %q", input, c.RequestSignatureInput)
			}
			body, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			if string(body) != c.RequestJSON {
				t.Fatalf("the body:\ngot  %s\nwant %s", body, c.RequestJSON)
			}
		})
	}
}

func TestAContextThatDoesNotDigestIsNotSigned(t *testing.T) {
	req := WitnessRequest{IdentityID: "did:x", LedgerOrdinal: 1, LedgerHash: "00", Context: json.RawMessage(`{"v":1,`)}
	if input, err := RequestSignatureInputWithContext(req, []byte(`{}`)); err == nil {
		t.Fatalf("a context that is not JSON was signed: %q", input)
	}
}

func TestTheWitnessStatusIsReadToItsBounds(t *testing.T) {
	read := func(raw string) *WitnessStatus {
		t.Helper()
		var st WitnessStatus
		if err := json.Unmarshal([]byte(raw), &st); err != nil {
			t.Fatal(err)
		}
		return &st
	}
	if st := read(`{"min_periodic_cadence":100}`); st.Speaks(FeatureContextV1) {
		t.Fatal("a status that names no feature speaks context_v1")
	}
	if st := read(`{"protocol_features":["context_v1"]}`); !st.Speaks(FeatureContextV1) {
		t.Fatal("a status that names context_v1 does not speak it")
	}
	for raw, want := range map[string]int64{
		`131072`: 131072, `1`: 1, `1048576`: 1048576,
		``: 0, `null`: 0, `0`: 0, `-1`: 0, `1048577`: 0, `131072.5`: 0, `"131072"`: 0, `1e5`: 0, `9223372036854775808`: 0,
	} {
		doc := `{}`
		if raw != "" {
			doc = `{"max_request_body_bytes":` + raw + `}`
		}
		n, ok := read(doc).RequestLimit()
		if (want == 0) == ok || n != want {
			t.Fatalf("max_request_body_bytes %s: %d %v, want %d", raw, n, ok, want)
		}
	}
	var none *WitnessStatus
	if none.Speaks(FeatureContextV1) {
		t.Fatal("no status speaks context_v1")
	}
	if _, ok := none.RequestLimit(); ok {
		t.Fatal("no status has a limit")
	}
}
