package test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestGateIsolatesTmpRootAndAuditsVCSMarkers proves isolated gate tmp root and VCS marker auditing:
// 1. By default each gate run creates a short (<= 28 bytes, covering both
// /var/tmp/aiig.XXXXXX and /private/var/tmp/aiig.XXXXXX), world-traversable
// (0755) per-run TMPDIR under /var/tmp (or an unbounded AII_GATE_TMP_PARENT
// override in scratch controls), passes it to stage children (shown at a
// substitute build), and removes only that folder on exit.
// 2. At precheck, and again on any "error obtaining VCS status" stage failure,
// the gate records /tmp/.git and every ancestor.git marker of its TMPDIR
// with existence, owner, mode and times in vcs-markers.log (sealed in
// SHA256SUMS), refuses precheck cleanly if any ancestor marker stands above
// its temporary root or if vcs-markers.log cannot be written, and surfaces
// post-failure snapshot write errors.
func TestGateIsolatesTmpRootAndAuditsVCSMarkers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test/gate.sh is a POSIX shell script")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	root := repoRoot(t)
	if err := exec.Command("git", "-C", root, "rev-parse", "--git-dir").Run(); err != nil {
		t.Skip("extracted source archive without git repository")
	}
	realVarTmp, err := filepath.EvalSymlinks("/var/tmp")
	if err != nil {
		t.Skipf("/var/tmp unavailable: %v", err)
	}

	resolvedTempDir := func(t *testing.T) string {
		t.Helper()
		d := t.TempDir()
		phys, err := filepath.EvalSymlinks(d)
		if err != nil {
			t.Fatal(err)
		}
		return phys
	}

	verifySums := func(t *testing.T, evidence string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", "if command -v sha256sum >/dev/null 2>&1; then sha256sum -c SHA256SUMS; else shasum -a 256 -c SHA256SUMS; fi")
		cmd.Dir = evidence
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("SHA256SUMS verification failed: %v\n%s", err, out)
		}
	}

	t.Run("precheck_refuses_planted_ancestor_marker_cleanly_and_records_owner_mode_times", func(t *testing.T) {
		scratch := resolvedTempDir(t)
		parent := filepath.Join(scratch, "parent")
		tmpParent := filepath.Join(parent, "tmproot")
		if err := os.MkdirAll(tmpParent, 0o755); err != nil {
			t.Fatal(err)
		}
		planted := filepath.Join(parent, ".git")
		if err := os.Mkdir(planted, 0o755); err != nil {
			t.Fatal(err)
		}

		evidence := t.TempDir()
		cmd := gateCommand(t, context.Background(), root, tmpParent, cleanEnv(
			"GATE_ONLY=selftest",
			"EVIDENCE_DIR="+evidence,
		))
		outBytes, err := cmd.CombinedOutput()
		out := string(outBytes)
		if err == nil {
			t.Errorf("gate precheck succeeded despite planted ancestor marker %s:\n%s", planted, out)
		}
		if strings.Contains(out, "not found") {
			t.Errorf("precheck refusal emitted shell 'not found' diagnostic:\n%s", out)
		}
		if !strings.Contains(out, "precheck refused: ancestor VCS marker "+planted) {
			t.Errorf("precheck refusal did not name planted marker %s:\n%s", planted, out)
		}
		markersRaw, merr := os.ReadFile(filepath.Join(evidence, "vcs-markers.log"))
		if merr != nil {
			t.Fatalf("missing vcs-markers.log in evidence: %v\noutput:\n%s", merr, out)
		}
		markers := string(markersRaw)
		if !strings.Contains(markers, "when=precheck path=/tmp/.git state=") {
			t.Errorf("vcs-markers.log missing /tmp/.git precheck entry:\n%s", markers)
		}
		wantPlanted := "when=precheck path=" + planted + " state=present owner="
		if !strings.Contains(markers, wantPlanted) || !strings.Contains(markers, " mode=") || !strings.Contains(markers, " mtime=") || !strings.Contains(markers, " ctime=") {
			t.Errorf("vcs-markers.log missing owner/mode/times for planted marker %s:\n%s", planted, markers)
		}
		verifySums(t, evidence)
		entries, err := os.ReadDir(tmpParent)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Errorf("per-run temporary folder leaked in %s: %v", tmpParent, entries)
		}
	})

	t.Run("precheck_refuses_when_vcs_markers_audit_cannot_be_written", func(t *testing.T) {
		tmpParent := filepath.Join(resolvedTempDir(t), "tmproot")
		if err := os.MkdirAll(tmpParent, 0o755); err != nil {
			t.Fatal(err)
		}
		evidence := t.TempDir()
		fakeGo := filepath.Join(t.TempDir(), "go")
		// gate.sh invokes "$GO version" after verifying EVIDENCE_DIR is empty
		// and before running the VCS marker precheck; placing a directory at
		// EVIDENCE_DIR/vcs-markers.log makes every append fail even as root.
		driver := "#!/bin/sh\n" +
			"if [ \"$*\" = version ]; then\n" +
			"  mkdir -p \"" + filepath.Join(evidence, "vcs-markers.log") + "\"\n" +
			"  echo 'go version audit-write-fault'\n" +
			"  exit 0\n" +
			"fi\n" +
			"exit 0\n"
		if err := os.WriteFile(fakeGo, []byte(driver), 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := gateCommand(t, context.Background(), root, tmpParent, cleanEnv(
			"GATE_ONLY=selftest",
			"EVIDENCE_DIR="+evidence,
			"AII_GO="+fakeGo,
		))
		outBytes, err := cmd.CombinedOutput()
		out := string(outBytes)
		if err == nil || strings.Contains(out, "GATE_RESULT_PASS") {
			t.Errorf("gate passed despite vcs-markers.log write failure:\n%s", out)
		}
		if !strings.Contains(out, "could not write") {
			t.Errorf("expected write-failure diagnostic on output:\n%s", out)
		}
	})

	t.Run("per_run_var_tmp_root_carried_to_children_and_cleaned_up", func(t *testing.T) {
		if _, err := os.Stat(filepath.Join(realVarTmp, ".git")); err == nil {
			t.Skip("/var/tmp/.git exists on host")
		}
		state := t.TempDir()
		fakeGo := filepath.Join(state, "go")
		driver := "#!/bin/sh\n" +
			"if [ \"$*\" = version ]; then echo 'go version vcs-isolation-fixture'; exit 0; fi\n" +
			"if [ \"$1\" = build ]; then\n" +
			"  printf '%s' \"$TMPDIR\" > \"" + state + "/child_tmpdir\"\n" +
			"  ls -ld \"$TMPDIR\" > \"" + state + "/child_tmpdir_ls\"\n" +
			"  : > \"$TMPDIR/inside-gate-tmp\"\n" +
			"  exit 0\n" +
			"fi\n" +
			"exit 0\n"
		if err := os.WriteFile(fakeGo, []byte(driver), 0o700); err != nil {
			t.Fatal(err)
		}

		callerTmp := t.TempDir()
		keepSibling := filepath.Join(realVarTmp, "aiig-keep-"+filepath.Base(state))
		if err := os.Mkdir(keepSibling, 0o700); err != nil {
			t.Skipf("cannot create sibling under %s: %v", realVarTmp, err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(keepSibling) })

		evidence := t.TempDir()
		// THE GATE'S DEFAULT PARENT, ON PURPOSE: this launch is the test of the default itself. Its stage
		// (build) hands nothing over, and the case requires the gate's root under /var/tmp gone at its exit.
		cmd := gateCommandDefaultParent(t, context.Background(), root, cleanEnv(
			"GATE_ONLY=build",
			"EVIDENCE_DIR="+evidence,
			"AII_GO="+fakeGo,
			"TMPDIR="+callerTmp,
		))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("gate build stage failed: %v\n%s", err, out)
		}
		gotTmpBytes, err := os.ReadFile(filepath.Join(state, "child_tmpdir"))
		if err != nil {
			t.Fatalf("child did not record TMPDIR: %v", err)
		}
		gotTmp := string(gotTmpBytes)
		wantPrefix := realVarTmp + "/aiig."
		if !strings.HasPrefix(gotTmp, wantPrefix) {
			t.Errorf("child TMPDIR = %q, want prefix %q (inherited caller TMPDIR %q?)", gotTmp, wantPrefix, callerTmp)
		}
		if len(gotTmp) > 28 {
			t.Errorf("default child TMPDIR %q is %d bytes (>28), exceeding default short socket bound", gotTmp, len(gotTmp))
		}
		lsOut, _ := os.ReadFile(filepath.Join(state, "child_tmpdir_ls"))
		if !strings.HasPrefix(string(lsOut), "drwxr-xr-x") {
			t.Errorf("child TMPDIR mode is not 0755 (needed for nobody traversal): %s", lsOut)
		}
		if _, err := os.Stat(gotTmp); !os.IsNotExist(err) {
			t.Errorf("per-run TMPDIR %q survived gate exit: %v", gotTmp, err)
		}
		if _, err := os.Stat(keepSibling); err != nil {
			t.Errorf("unrelated sibling %q under /var/tmp was removed: %v", keepSibling, err)
		}
		markersRaw, err := os.ReadFile(filepath.Join(evidence, "vcs-markers.log"))
		if err != nil {
			t.Fatalf("missing vcs-markers.log in PASS evidence: %v", err)
		}
		if !strings.Contains(string(markersRaw), "when=precheck path=/tmp/.git state=") {
			t.Errorf("vcs-markers.log missing /tmp/.git precheck entry:\n%s", markersRaw)
		}
		verifySums(t, evidence)
	})

	t.Run("vcs_status_stage_failure_records_snapshot_and_surfaces_write_error", func(t *testing.T) {
		tmpParent := filepath.Join(resolvedTempDir(t), "case")
		if err := os.MkdirAll(tmpParent, 0o755); err != nil {
			t.Fatal(err)
		}
		lateMarker := filepath.Join(tmpParent, ".git")
		fakeGo := filepath.Join(t.TempDir(), "go")
		driver := "#!/bin/sh\n" +
			"if [ \"$*\" = version ]; then echo 'go version vcs-fail-fixture'; exit 0; fi\n" +
			"if [ \"$1\" = build ]; then\n" +
			"  mkdir -p \"" + lateMarker + "\"\n" +
			"  if [ \"${FAULT_SNAPSHOT_WRITE:-}\" = 1 ]; then\n" +
			"    rm -f \"$EVIDENCE_DIR/vcs-markers.log\"\n" +
			"    mkdir \"$EVIDENCE_DIR/vcs-markers.log\"\n" +
			"  fi\n" +
			"  echo '# cd /tmp; git status --porcelain' >&2\n" +
			"  echo 'error obtaining VCS status: exit status 128' >&2\n" +
			"  exit 1\n" +
			"fi\n" +
			"exit 0\n"
		if err := os.WriteFile(fakeGo, []byte(driver), 0o700); err != nil {
			t.Fatal(err)
		}

		// Case 1: valid post-failure snapshot recorded and sealed.
		evidence := t.TempDir()
		cmd := gateCommand(t, context.Background(), root, tmpParent, cleanEnv(
			"GATE_ONLY=build",
			"EVIDENCE_DIR="+evidence,
			"AII_GO="+fakeGo,
		))
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected build stage failure, got pass:\n%s", out)
		}
		markersRaw, merr := os.ReadFile(filepath.Join(evidence, "vcs-markers.log"))
		if merr != nil {
			t.Fatalf("missing vcs-markers.log on VCS failure: %v", merr)
		}
		markers := string(markersRaw)
		if !strings.Contains(markers, "when=precheck path="+lateMarker+" state=absent") {
			t.Errorf("expected precheck state=absent for %s:\n%s", lateMarker, markers)
		}
		if !strings.Contains(markers, "when=vcs-failure:build path="+lateMarker+" state=present owner=") {
			t.Errorf("expected vcs-failure:build state=present with owner/mode/times for %s:\n%s", lateMarker, markers)
		}
		verifySums(t, evidence)

		// Case 2: post-failure snapshot write failure is surfaced on output.
		_ = os.RemoveAll(lateMarker)
		evidenceFault := t.TempDir()
		cmdFault := gateCommand(t, context.Background(), root, tmpParent, cleanEnv(
			"GATE_ONLY=build",
			"EVIDENCE_DIR="+evidenceFault,
			"AII_GO="+fakeGo,
			"FAULT_SNAPSHOT_WRITE=1",
		))
		outFault, errFault := cmdFault.CombinedOutput()
		if errFault == nil {
			t.Fatalf("expected build stage failure under snapshot fault:\n%s", outFault)
		}
		if !strings.Contains(string(outFault), "post-failure VCS marker snapshot could not be written") {
			t.Errorf("snapshot write failure went unsaid:\n%s", outFault)
		}
	})

	t.Run("suite_failure_preserves_kept_log_outside_disposable_run_dir", func(t *testing.T) {
		tmpParent := filepath.Join(resolvedTempDir(t), "suitecase")
		if err := os.MkdirAll(tmpParent, 0o755); err != nil {
			t.Fatal(err)
		}
		fakeGo := filepath.Join(t.TempDir(), "go")
		driver := "#!/bin/sh\n" +
			"if [ \"$*\" = version ]; then echo 'go version suite-kept-fixture'; exit 0; fi\n" +
			"echo 'SUITE_LOG_SURVIVED_OUTSIDE_GREP_70135'\n" +
			"exit 1\n"
		if err := os.WriteFile(fakeGo, []byte(driver), 0o700); err != nil {
			t.Fatal(err)
		}

		cmd := gateCommand(t, context.Background(), root, tmpParent, cleanEnv(
			"GATE_ONLY=suite",
			"AII_GO="+fakeGo,
		))
		outBytes, err := cmd.CombinedOutput()
		out := string(outBytes)
		if err == nil {
			t.Fatalf("expected GATE_ONLY=suite failure, got pass:\n%s", out)
		}

		const prefix = "=== full suite log kept at: "
		const suffix = " ==="
		var keptPath string
		for _, line := range strings.Split(out, "\n") {
			if strings.HasPrefix(line, prefix) && strings.HasSuffix(line, suffix) {
				keptPath = strings.TrimSuffix(strings.TrimPrefix(line, prefix), suffix)
			}
		}
		if keptPath == "" {
			t.Fatalf("missing advertised kept suite log path in output:\n%s", out)
		}
		t.Cleanup(func() { _ = os.Remove(keptPath) })

		keptBytes, rerr := os.ReadFile(keptPath)
		if rerr != nil {
			t.Fatalf("advertised kept suite log %q disappeared on gate exit: %v\noutput:\n%s", keptPath, rerr, out)
		}
		if !strings.Contains(string(keptBytes), "SUITE_LOG_SURVIVED_OUTSIDE_GREP_70135") {
			t.Errorf("kept suite log %q missing distinctive failure line:\n%s", keptPath, keptBytes)
		}

		entries, err := os.ReadDir(tmpParent)
		if err != nil {
			t.Fatal(err)
		}
		// A failed suite keeps the per-run root, named: it is a stage that
		// can hand a folder over, and nothing is removed recursively until it
		// has ended in success. Nothing was
		// handed over here (the go is a stand-in), so the root is this test's
		// own to remove.
		var kept []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "aiig.") {
				kept = append(kept, filepath.Join(tmpParent, e.Name()))
			}
		}
		if len(kept) != 1 || !strings.Contains(out, "gate: kept "+kept[0]+": the suite stage did not end in success") {
			t.Fatalf("want the failed suite's root kept and named, got %v:\n%s", kept, out)
		}
		t.Cleanup(func() { _ = os.RemoveAll(kept[0]) })
	})
}
