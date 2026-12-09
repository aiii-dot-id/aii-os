package pluginhost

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

func TestPrebuiltPluginhostHelpersFailClosedWithoutGo(t *testing.T) {
	if helpertest.HandleProbe(t, map[string]string{
		"aii-plugin-worker": workerBin,
		"fakechild":         fakechildBin,
		"aii":               aiiBin,
	}) {
		return
	}
	helpertest.VerifyPrebuiltTestMain(t, helpertest.TestMainSpec{
		TestName:     "TestPrebuiltPluginhostHelpersFailClosedWithoutGo",
		Helpers:      []string{"aii-plugin-worker", "fakechild", "aii"},
		RemoveHelper: "fakechild",
		TamperHelper: "aii",
		Run:          runSubprocess,
	})
}
