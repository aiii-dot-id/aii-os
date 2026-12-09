package supervisor

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/helpertest"
)

func runSubprocess(ctx context.Context, program string, args, env []string) helpertest.RunResult {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	res := helpertest.RunResult{Output: string(out), TimedOut: ctx.Err() != nil}
	if ee, ok := err.(*exec.ExitError); ok {
		res.ExitCode = ee.ExitCode()
	} else if err != nil {
		res.RunErr = err
	}
	return res
}

func TestPrebuiltSupervisorHelpersFailClosedWithoutGo(t *testing.T) {
	if helpertest.HandleProbe(t, map[string]string{"fakechild": fakechildBin}) {
		return
	}
	helpertest.VerifyPrebuiltTestMain(t, helpertest.TestMainSpec{
		TestName:     "TestPrebuiltSupervisorHelpersFailClosedWithoutGo",
		Helpers:      []string{"fakechild"},
		RemoveHelper: "fakechild",
		TamperHelper: "fakechild",
		StripEnvKeys: []string{treeHostEnv},
		Run:          runSubprocess,
	})
}
