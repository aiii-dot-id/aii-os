//go:build darwin && !ios

package tools

import (
	"strings"
	"testing"
	"time"
)

// A JOB LEFT BY THE MAC'S SHELL IS FOUND AND ENDED, WITH THE SANDBOX ON
// AND OFF. With the sandbox on the shell runs inside a Seatbelt profile
// and whatever it starts runs inside it too; with it off there is no
// profile. Either way the host reads the shell's process group and signals
// it. Each posture first proves where the call ran (the control: a kept
// file read by a built name is refused by the kernel behind the wall, and
// read with no wall), then leaves a job, reads that the result says so,
// and ends it through the Registry as SAFE and a stop do.
func TestALeftJobBehindTheMacsShellWallIsFoundAndEnded(t *testing.T) {
	for _, off := range []bool{false, true} {
		name := "sandbox on"
		if off {
			name = "sandbox off"
		}
		t.Run(name, func(t *testing.T) {
			f := newWallFixture(t)
			f.reg.SetSandboxOff(off)
			t.Cleanup(func() { f.reg.EndLeftJobs(0) })
			if off {
				allowedByWall(t, f, "control: a kept file with no wall", `p=conf; q=ig.json; cat "$p$q"`, "KEPT SECRET")
			} else {
				refusedByKernel(t, f, "control: a kept file behind the wall", `p=conf; q=ig.json; cat "$p$q"`)
			}

			res := modelCall(t, f.reg, "shell", map[string]any{"command": `sleep 30 >/dev/null 2>&1 &`})
			if res.Refused || !strings.Contains(res.Output, shellLeftJob) {
				t.Fatalf("a job left by the shell was not said (refused %v, %q):\n%s", res.Refused, res.Error, res.Output)
			}
			jobs := kept(f.reg.shell)
			if len(jobs) != 1 || !groupLive(jobs[0].k.n) {
				t.Fatalf("the job left by the shell is not kept as running: %+v", jobs)
			}
			rep, err := f.reg.EndLeftJobs(2 * time.Second)
			// The job goes when asked, and its group then holds only its
			// exited keeper, whose KILL the Mac's kernel refuses: the
			// group is counted found empty after a refusal
			// (TestAKillToAGroupWhoseOnlyMemberHasExitedIsRefusedOnlyOnTheMac).
			// The check that the job is gone follows whatever the count says.
			if err != nil || rep.ReadEmpty+rep.ShowMember+rep.NotKnown+rep.RefusedEmpty != 1 || rep.Unended != 0 {
				t.Errorf("ending the left jobs: %+v (%v), want one group sent KILL or found empty after a refused KILL, and none held", rep, err)
			}
			waitGone(t, jobs[0].k.n, 5*time.Second)
		})
	}
}
