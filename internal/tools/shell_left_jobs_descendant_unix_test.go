//go:build !windows

package tools

import (
	"context"
	"testing"
	"time"
)

func TestADescendantBornDuringTheEndingIsKilledAfterItsParentLeaves(t *testing.T) {
	reg := NewRegistry(t.TempDir(), nil, Timeouts{})
	if reg.shell == nil {
		t.Skip("this host has no shell")
	}
	t.Cleanup(func() { reg.EndLeftJobs(0) })
	const command = `(trap '' TERM; sleep 0.2; (exec sleep 30) & sleep 0.4) >/dev/null 2>&1 &`
	res, err := reg.Execute(context.Background(), "shell", map[string]any{"command": command})
	if err != nil || res.Failed() {
		t.Fatalf("%s: %v %+v", command, err, res)
	}
	jobs := kept(reg.shell)
	if len(jobs) != 1 {
		t.Fatalf("one job was left and %d are kept", len(jobs))
	}
	rep, err := reg.EndLeftJobs(1500 * time.Millisecond)
	if err != nil || rep.ReadEmpty+rep.ShowMember+rep.NotKnown != 1 || rep.Unended != 0 {
		t.Fatalf("one group sent KILL and none held: %+v, %v", rep, err)
	}
	waitGone(t, jobs[0].k.n, 2*time.Second)
}
