//go:build unix

package main

import (
	"strings"
	"testing"
)

func TestTheWorkerTakesOnlyTheIdsItWasGivenRealAndEffective(t *testing.T) {
	want := idsString(65534, 65534, []int{65534})
	for _, c := range []struct {
		name string
		ids  procIDs
		ok   bool
		says string
	}{
		{"real and effective as given", procIDs{65534, 65534, 65534, 65534, []int{65534}}, true, ""},
		{"effective uid still root", procIDs{65534, 0, 65534, 65534, []int{65534}}, false, "with effective uid 0 and gid 65534"},
		{"effective gid still root", procIDs{65534, 65534, 65534, 0, []int{65534}}, false, "with effective uid 65534 and gid 0"},
		{"real uid still root", procIDs{0, 0, 65534, 65534, []int{65534}}, false, "0:65534:65534 (want "},
		{"another group kept", procIDs{65534, 65534, 65534, 65534, []int{65534, 4}}, false, "65534:65534:4,65534 (want "},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := checkIDs(want, c.ids)
			if c.ok {
				if err != nil {
					t.Fatalf("the ids given were refused: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Fatalf("checkIDs gave %v, want a refusal saying %q", err, c.says)
			}
		})
	}
}
