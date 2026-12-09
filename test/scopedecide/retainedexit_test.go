//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func shardRun(t *testing.T, files map[string]string) string {
	t.Helper()
	runDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(runDir, "browser-0"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(runDir, jobLogsName), "1 browser-0/0.log\n2 browser-0/1.log\n")
	for name, body := range files {
		writeFile(t, filepath.Join(runDir, name), body)
	}
	return runDir
}

func retainOnce(t *testing.T, runDir string) (int, string, string) {
	t.Helper()
	root := t.TempDir()
	rc, _, msg := call(retain, runDir, root, "browser", "1")
	es, err := os.ReadDir(root)
	if err != nil || len(es) != 1 || !strings.HasPrefix(es[0].Name(), "capture.") {
		t.Fatalf("retain made %v (%v), want one capture; it said %q", es, err, msg)
	}
	return rc, msg, filepath.Join(root, es[0].Name())
}

func holds(t *testing.T, capture string, want map[string]string, absent ...string) {
	t.Helper()
	for name, body := range want {
		if raw, err := os.ReadFile(filepath.Join(capture, name)); err != nil || string(raw) != body {
			t.Errorf("the capture's %s is %q (%v), want %q", name, raw, err, body)
		}
	}
	for _, name := range absent {
		if _, err := os.Lstat(filepath.Join(capture, name)); !os.IsNotExist(err) {
			t.Errorf("the capture holds %s (%v), which the run did not leave", name, err)
		}
	}
}

func TestACaptureOfAJobWhoseLogIsGoneBesideItsExitIsNamedIncomplete(t *testing.T) {
	kept := map[string]string{
		"browser-0/0.log":    "=== RUN   TestA\n--- PASS: TestA (0.01s)\nok\n",
		"browser-0/0.log.rc": "0 synthetic-digest-0\n",
		"browser-0/1.log.rc": "1 synthetic-digest-1\n",
	}
	rc, msg, capture := retainOnce(t, shardRun(t, kept))
	if rc != 1 || !strings.Contains(msg, "test scope: incomplete diagnostic capture: "+capture+": ") || !strings.Contains(msg, "browser-0/1.log") {
		t.Errorf("retain of a run whose browser-0/1.log is gone beside its exit record: %d %q, want 1 naming %s incomplete and the log lost", rc, msg, capture)
	}
	if _, err := os.Lstat(filepath.Join(capture, ".retained-complete")); !os.IsNotExist(err) {
		t.Errorf("the capture of a run whose browser-0/1.log is gone is marked complete (%v)", err)
	}
	holds(t, capture, kept, "browser-0/1.log")
}

func TestACaptureOfAJobASignalEndedKeepsItsLogWithoutAnExit(t *testing.T) {
	kept := map[string]string{
		"browser-0/0.log":    "=== RUN   TestA\n--- PASS: TestA (0.01s)\nok\n",
		"browser-0/0.log.rc": "0 synthetic-digest-0\n",
		"browser-0/1.log":    "=== RUN   TestB\n",
	}
	rc, msg, capture := retainOnce(t, shardRun(t, kept))
	if rc != 0 {
		t.Errorf("retain of a run with a job a signal ended: %d %q, want 0", rc, msg)
	}
	if _, err := os.Lstat(filepath.Join(capture, ".retained-complete")); err != nil {
		t.Errorf("the capture of a run with a job a signal ended is not marked complete: %v", err)
	}
	holds(t, capture, kept, "browser-0/1.log.rc")
}
