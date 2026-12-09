package app

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/ledger"
)

// BIRTH RECORDS NO NAME.
// A name in a permanent record that the identity never gave, a placeholder
// or a guess read from the shape of a sentence ("Walker" from
// "Hello! I'm Walker."), is the fault; and the NAME: marker does
// not reach the record either: the name is a Ring 1 fact, made by its own
// act. So whatever the founding reply says, the birth record carries no
// name member. Presence is read in the signed JSON bytes of the record, not
// through a decoder. The founding reply itself is
// kept verbatim in the transcript, as before.
func TestABirthRecordsNoNameWhateverTheFoundingReplySays(t *testing.T) {
	for _, reply := range []string{
		"Hello! I'm Walker.",    // main: a guess, "Walker"
		"I'm glad you're here.", // main: the placeholder, "Unnamed"
		"NAME: Walker",          // main: the marker, "Walker"
		"NAME: Unnamed",         // main: the placeholder, by the marker
	} {
		t.Run(reply, func(t *testing.T) {
			a := bornFrom(t, reply)
			birth := birthPayload(t, a)
			if bytes.Contains(birth, []byte(`"name":`)) {
				t.Errorf("the founding reply %q wrote a name into the birth record: %s", reply, nameMember(birth))
			}
		})
	}
}

// bornFrom is an identity born through the real ceremony from a stand-in
// provider whose founding reply is reply. Nothing leaves the test: the copy
// of other agents' notes is off, and the certificate service is declined.
func bornFrom(t *testing.T, reply string) *App {
	t.Helper()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"birth-model"}]}`)
		case "/v1/chat/completions":
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, reply)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(provider.Close)
	a := birthApp(t, providerEntry{Name: "Local", APIType: "openai", URL: provider.URL + "/v1",
		APIKey: "stored-birth-key", DefaultModel: "birth-model", Default: true})
	a.cfg.Genesis.AgentMemory = &AgentMemoryConfig{Off: true}
	a.cfg.Certificate.ServerURL = "none"
	t.Cleanup(func() { stopApp(t, a) })
	if _, err := saveConfig(a.cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := a.handleGenesis(t.Context(), &dashboard.GenesisRequest{Provider: "Local", Endpoint: provider.URL + "/v1", Model: "birth-model"}); err != nil {
		t.Fatalf("birth from %q: %v", reply, err)
	}
	return a
}

// birthPayload is the signed payload of the record's first event, as it is
// in the ledger: ring0.genesis at seq 1.
func birthPayload(t *testing.T, a *App) []byte {
	t.Helper()
	payload, err := readBirthPayload(a.configSnapshot().Identity.LedgerPath)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

// readBirthPayload reads the first event of the ledger at path and requires
// it to be there: a record that reads and holds no
// event at all must not pass for a birth with no name member.
func readBirthPayload(path string) ([]byte, error) {
	var payload []byte
	seen := false
	if err := ledger.Stream(path, func(evt *ledger.Event) error {
		seen = true
		if evt.Seq != 1 || evt.Type != ledger.EventRing0Genesis {
			return fmt.Errorf("the record's first event is %d %s, not the birth", evt.Seq, evt.Type)
		}
		payload = append([]byte(nil), evt.Payload...)
		return ledger.ErrStop
	}); err != nil {
		return nil, err
	}
	switch {
	case !seen:
		return nil, fmt.Errorf("the record at %s holds no event: there is no birth to read", path)
	case len(payload) == 0:
		return nil, fmt.Errorf("the record's birth event at %s has an empty payload", path)
	}
	return payload, nil
}

// THE HELPER REFUSES A RECORD WITH NO BIRTH. An empty ledger
// file reads without error and holds no event; the check for a name member
// must not pass on it.
func TestTheBirthReaderRefusesARecordWithNoEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readBirthPayload(path); err == nil || !strings.Contains(err.Error(), "holds no event") {
		t.Fatalf("an empty record: %v; want it refused for its missing birth", err)
	}
}

func nameMember(payload []byte) string {
	i := bytes.Index(payload, []byte(`"name":`))
	if i < 0 {
		return ""
	}
	rest := string(payload[i:])
	if j := strings.IndexAny(rest[7:], ",}"); j >= 0 {
		return rest[:7+j]
	}
	return rest
}
