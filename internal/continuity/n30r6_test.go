package continuity

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestN30R6TheReasonIsTheRefusalsTextWithoutItsFirstFourWords(t *testing.T) {
	const first = "no private snapshot workspace: "
	for _, err := range []error{
		&redirectedDataDir{name: "/home/x/data", leads: "/elsewhere/data"},
		&driveNamedDataDir{name: `Z:\data`, own: `C:\x\data`},
		fmt.Errorf("a refusal that begins with words of its own: %w", ErrDataDirRedirected),
	} {
		got, want := RedirectedReason(err), strings.TrimPrefix(err.Error(), first)
		if got != want {
			t.Errorf("N30 r6: THE REASON IS NOT THE REFUSAL'S WORDS; %T:\n got %q\nwant %q", err, got, want)
		}
		if !errors.Is(err, ErrDataDirRedirected) {
			t.Errorf("N30 r6: %T no longer answers ErrDataDirRedirected", err)
		}
	}
}
