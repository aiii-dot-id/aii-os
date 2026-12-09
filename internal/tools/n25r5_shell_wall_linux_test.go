//go:build linux && !android

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aiii-dot-id/aii-os/internal/firewall"
)

const n25r5Ended = " Work earlier commands left running was ended first, with the wall it ran behind, because a file the host keeps now lies where that work could reach it."

func n25r5Left(t *testing.T, beat string) (linuxWall, *holder) {
	t.Helper()
	f := newN25R2Wall(t, "new")
	t.Cleanup(func() { _, _ = f.reg.EndLeftJobs(time.Second) })
	if _, err := os.Stat(filepath.Join(f.home, "notes.md")); err != nil {
		t.Fatalf("FIXTURE: the home holds no ordinary file beside the kept one: %v", err)
	}
	n25r5Leave(t, f, beat)
	return f, f.sandboxNow()
}

func n25r5Leave(t *testing.T, f linuxWall, beat string) {
	t.Helper()
	path := filepath.Join(f.home, beat)
	script := path + ".sh"
	body := "while :; do date +%s.%N > " + q(path) + "; sleep 0.05; done\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	before := n25r5Jobs(f)
	res := f.walled(t, "(sh "+q(script)+" >/dev/null 2>&1 &); echo N25R5-left-$((40+2))")
	if !succeeded(res, "N25R5-left-42") {
		t.Fatalf("FIXTURE: the call that leaves a job was not admitted and run: %+v", res)
	}
	if n := n25r5Jobs(f); n != before+1 {
		t.Fatalf("FIXTURE: the call left %d job(s) on the tool's list, not one", n-before)
	}
	if !n25r5Beats(path, 3*time.Second) {
		t.Fatalf("FIXTURE: the job left by the call never wrote %s", beat)
	}
}

func n25r5Jobs(f linuxWall) int {
	l := &f.reg.shell.left
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.jobs)
}

func n25r5Beats(path string, d time.Duration) bool {
	first, _ := os.ReadFile(path)
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if now, err := os.ReadFile(path); err == nil && len(now) > 0 && string(now) != string(first) {
			return true
		}
	}
	return false
}

func n25r5Refused(t *testing.T, f linuxWall) (Result, int, *holder) {
	t.Helper()
	late := filepath.Join(f.home, "late.key")
	if err := os.WriteFile(late, []byte("KEPT SECRET\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	places := f.reg.policy.PlaceRules()
	hasLate := false
	for _, r := range places {
		if r != nil && r.ID == "sub.late" {
			hasLate = true
			break
		}
	}
	if !hasLate {
		f.reg.policy.SetPlaces(append(places, &firewall.Rule{ID: "sub.late", Kind: firewall.KindSubstrate, Path: late, Reason: "kept", Enforced: true}))
	}
	res, err := f.reg.shell.Execute(context.Background(), map[string]any{"command": "echo N25R5-refused-$((40+2))"})
	if err != nil {
		t.Fatal(err)
	}
	jobs, now := n25r5Jobs(f), f.sandboxNow()
	if !res.Refused || res.ReasonCode != n25r2KeptCode || !strings.HasPrefix(res.Error, fmt.Sprintf(n25r2KeptOne, late)) {
		t.Fatalf("FIXTURE: the call was not refused by B2 for %s: %+v", late, res)
	}
	return res, jobs, now
}

func TestN25R5OnLinuxAKeptFileRefusalEndsTheJobsEarlierCommandsLeftAndTheirSandbox(t *testing.T) {
	f, before := n25r5Left(t, "n25r5-a-beat")
	if before == nil || !before.alive() {
		t.Fatal("FIXTURE: no live sandbox after the admitted call")
	}
	res, jobs, now := n25r5Refused(t, f)
	beat := filepath.Join(f.home, "n25r5-a-beat")
	still := n25r5Beats(beat, 600*time.Millisecond)
	t.Logf("N25R5_ROW control=a code=%s says=%q left_jobs_at_return=%d sandbox_at_return=%s earlier_sandbox_alive_after=%v job_still_writes=%v",
		res.ReasonCode, strings.ReplaceAll(res.Error, f.home, "$H"), jobs, map[bool]string{true: "the earlier one", false: "not the earlier one"}[now == before && now != nil], before.alive(), still)
	if jobs != 0 {
		t.Errorf("r5-1 (a): %d job(s) an earlier command left are still on the tool's list when the B2 refusal returns", jobs)
	}
	if now == before {
		t.Errorf("r5-1 (a): the sandbox the earlier job ran in is still the shell's when the B2 refusal returns")
	}
	if want := fmt.Sprintf(n25r2KeptOne, filepath.Join(f.home, "late.key")) + n25r5Ended; res.Error != want {
		t.Errorf("r5-1 (a): the B2 refusal does not say the earlier work was ended:\n got  %q\n want %q", res.Error, want)
	}
	if still {
		t.Errorf("r5-1 (a): the job an earlier command left still writes after the B2 refusal returned")
	}
}

func TestN25R5OnLinuxAFirstCallKeptFileRefusalWithNothingLeftIsAnsweredAsBefore(t *testing.T) {
	f := newN25R2Wall(t, "late")
	if n := n25r5Jobs(f); n != 0 || f.sandboxNow() != nil {
		t.Fatalf("FIXTURE: something is left before the first call: jobs=%d sandbox=%v", n, f.sandboxNow() != nil)
	}
	res, jobs, _ := n25r5Refused(t, f)
	t.Logf("N25R5_ROW control=b code=%s says=%q left_jobs_at_return=%d", res.ReasonCode, strings.ReplaceAll(res.Error, f.home, "$H"), jobs)
	if want := fmt.Sprintf(n25r2KeptOne, filepath.Join(f.home, "late.key")); res.Error != want {
		t.Errorf("r5-1 (b): a first-call B2 refusal is not answered as r4 answers it:\n got  %q\n want %q", res.Error, want)
	}
	if strings.Contains(res.Error, n25r5Ended) {
		t.Errorf("r5-1 (b): the sentence of ended work is said where nothing was left")
	}
}

func TestN25R5OnLinuxAfterAKeptFileRefusalALaterPermittedCallKeepsItsJob(t *testing.T) {
	f, _ := n25r5Left(t, "n25r5-c-beat")
	n25r5Refused(t, f)
	if err := os.Remove(filepath.Join(f.home, "late.key")); err != nil {
		t.Fatal(err)
	}
	var kept []*firewall.Rule
	for _, r := range f.reg.policy.PlaceRules() {
		if r != nil && r.ID != "sub.late" {
			kept = append(kept, r)
		}
	}
	f.reg.policy.SetPlaces(kept)
	jobs := n25r5Jobs(f)
	n25r5Leave(t, f, "n25r5-c-later-beat")
	time.Sleep(300 * time.Millisecond)
	beats := n25r5Beats(filepath.Join(f.home, "n25r5-c-later-beat"), 2*time.Second)
	t.Logf("N25R5_ROW control=c left_jobs_before_the_later_call=%d after=%d later_job_writes_after_its_call_returned=%v", jobs, n25r5Jobs(f), beats)
	if !beats {
		t.Errorf("r5-1 (c): the job the later permitted call left is not running after that call returned")
	}
}
