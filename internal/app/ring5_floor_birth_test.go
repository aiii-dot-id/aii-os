package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/dashboard"
	"github.com/aiii-dot-id/aii-os/internal/genesis"
)

// A BIRTH REFUSED BECAUSE THIS AII OS IS OLDER THAN RING 5 ASKS FOR SAYS SO
// . The Ring 5 server answered and was
// verified: asking whether it is reachable would send the operator to the
// network when the program is what has to change. Any other failure still
// asks that question.
func TestABirthRefusedForAnOlderRuntimeSaysWhichVersionRing5AsksFor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fetched error
		want    []string
		not     string
	}{
		{"older runtime", fmt.Errorf("Ring 5 manifest invalid: %w", &genesis.RuntimeTooOld{Min: "0.3.0", Running: "0.2.2"}),
			[]string{"Ring 5 asks for AII OS 0.3.0 or later, and this is 0.2.2: update AII OS"}, "reachable"},
		{"no answer", errors.New("firewall server error: connection refused"), []string{"reachable?"}, "update AII OS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := birthApp(t, providerEntry{Name: "Local", APIType: "openai", URL: "http://127.0.0.1:1/v1", DefaultModel: "m", Default: true})
			// What the founding fetch leaves when FetchRing5 returned tc.fetched (ceremony.go).
			a.ring5Content, a.ring5Why = "", foundingWhy(tc.fetched)
			_, err := a.handleGenesis(context.Background(), &dashboard.GenesisRequest{Provider: "Local"})
			if err == nil {
				t.Fatal("a birth with no verified Ring 5 was not refused")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("the refusal %q does not say %q", err, w)
				}
			}
			if strings.Contains(err.Error(), tc.not) {
				t.Errorf("the refusal %q says %q", err, tc.not)
			}
		})
	}
}
