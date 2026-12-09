//go:build darwin && !ios

package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/aiii-dot-id/aii-os/internal/logsink"
)

func TestDarwinTheOperatorsLogSaysOnceWhyAStoreThatCannotBeUsedRefusesTheShell(t *testing.T) {
	base := t.TempDir()
	loop := filepath.Join(base, "a-link-to-itself")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	toRoot := filepath.Join(base, "a-link-to-the-root")
	if err := os.Symlink("/", toRoot); err != nil {
		t.Fatal(err)
	}
	const relative = "relative-n22-decoy/store"
	for _, c := range []struct {
		name, store string
		kind        storeCause
		text        string
	}{
		{"no absolute path", relative, storeNotAbsolute, fmt.Sprintf("invalid operator credential location %q", relative)},
		{"a link to itself", loop, storeNotIdentified, fmt.Sprintf("cannot identify the operator credential location %q: too many links", loop)},
		{"resolves to the root", toRoot, storeNotIdentified, fmt.Sprintf("cannot identify the operator credential location %q", toRoot)},
	} {
		t.Run(c.name, func(t *testing.T) {
			storesToldFresh(t)
			log := logsink.CaptureForTest(t)
			for call := 1; call <= 2; call++ {
				_, _, err := behindWallWithStores(t.TempDir(), shellWall{boundary: true}, "/bin/sh", []string{"-c", "true"}, []string{c.store}, nil)
				if err == nil {
					t.Fatalf("call %d: the wall must refuse", call)
				}
				if err.Error() != c.text {
					t.Errorf("call %d: what the identity is told must stay, byte for byte\n got: %s\nwant: %s", call, err.Error(), c.text)
				}
				var cause *storeRefusal
				if !errors.As(err, &cause) {
					t.Errorf("call %d: the cause must be carried as a kind (%s): it is a %T", call, c.kind, err)
				} else if cause.cause != c.kind || cause.data != c.store {
					t.Errorf("call %d: the cause must be the kind %q about %q: it is %q about %q", call, c.kind, c.store, cause.cause, cause.data)
				}
			}
			want := storeRefusalSaid + c.text
			n := logged(log, want)
			t.Logf("ROW %s | the operator's log after two refusals holds the line %d time(s) | %s", c.name, n, want)
			if n != 1 {
				t.Errorf("N22 r3 (2): after two refusals the operator's log must hold the cause once, and holds it %d times: %q\n%s", n, want, log.String())
			}
		})
	}
}
