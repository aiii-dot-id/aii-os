//go:build unix

package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

const (
	genesisSentinel   = "synthetic genesis sentinel: no token is held here\n"
	unrelatedSentinel = "synthetic unrelated sentinel: no shard wrote this\n"
)

func plantGenesis(t *testing.T, runDir string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(runDir, "genesis"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(runDir, "genesis", "genesis-live-v1.json"), genesisSentinel)
}

func browserRunDir(t *testing.T, rc string) (string, map[string]string) {
	t.Helper()
	runDir := t.TempDir()
	for _, d := range []string{"browser-0", "stray-plan"} {
		if err := os.Mkdir(filepath.Join(runDir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var evidence map[string]string
	register := "1 browser-0/listed.list.out\n"
	if rc == "0" {
		evidence = map[string]string{
			"browser-0/listed.list.out":    "TestA\nTestB\nok  \tfixture/internal/app\t0.01s\n",
			"browser-0/listed.list.out.rc": "0 synthetic-digest-list\n",
			"browser-0/0.log":              "=== RUN   TestA\n--- PASS: TestA (0.01s)\nok\n",
			"browser-0/0.log.rc":           "0 synthetic-digest-0\n",
			"browser-0/1.log":              "=== RUN   TestB\n--- PASS: TestB (0.01s)\nok\n",
			"browser-0/1.log.rc":           "0 synthetic-digest-1\n",
			"browser-jobs":                 "101\n" + runDir + "/browser-0/0.log\n",
			"browser-logs":                 runDir + "/browser-0/0.log\n" + runDir + "/browser-0/1.log\n",
		}
		register += "2 browser-0/0.log\n3 browser-0/1.log\n"
	} else {
		evidence = map[string]string{
			"browser-0/listed.list.out":    "# fixture/internal/app\nsynthetic.go:1:1: expected 'package', found 'EOF'\nFAIL\tfixture/internal/app [setup failed]\n",
			"browser-0/listed.list.out.rc": rc + " synthetic-digest-list\n",
			"browser-jobs":                 "",
		}
	}
	for name, body := range evidence {
		writeFile(t, filepath.Join(runDir, name), body)
	}
	writeFile(t, filepath.Join(runDir, jobLogsName), register)
	plantGenesis(t, runDir)
	writeFile(t, filepath.Join(runDir, "unrelated.log"), unrelatedSentinel)
	writeFile(t, filepath.Join(runDir, "stray-plan", "stray.log"), unrelatedSentinel)
	writeFile(t, filepath.Join(runDir, "unrelated-sentinel.txt"), unrelatedSentinel)
	return runDir, evidence
}

func TestARetainedCaptureHoldsOnlyTheRunsNamedShardEvidence(t *testing.T) {
	for _, c := range []struct{ outcome, rc string }{{"passed", "0"}, {"failed", "1"}} {
		t.Run("a run that "+c.outcome, func(t *testing.T) {
			runDir, evidence := browserRunDir(t, c.rc)
			root := t.TempDir()
			if rc, _, msg := call(retain, runDir, root, "browser", c.rc); rc != 0 {
				t.Fatalf("retain after a run that %s: %d %q, want 0", c.outcome, rc, msg)
			}
			es, err := os.ReadDir(root)
			if err != nil || len(es) != 1 || !strings.HasPrefix(es[0].Name(), "capture.") {
				t.Fatalf("retain made %v (%v), want one capture", es, err)
			}
			capture := filepath.Join(root, es[0].Name())
			if _, err := os.Lstat(filepath.Join(capture, ".retained-complete")); err != nil {
				t.Fatalf("the capture of a run that %s is not marked complete: %v", c.outcome, err)
			}

			var copied []string
			leaked := map[string]bool{}
			walkErr := filepath.WalkDir(capture, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				rel, err := filepath.Rel(capture, p)
				if err != nil {
					return err
				}
				if rel == "genesis" || strings.HasPrefix(rel, "genesis/") {
					leaked[rel] = true
				}
				if !d.Type().IsRegular() {
					return nil
				}
				raw, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				if bytes.Contains(raw, []byte(genesisSentinel)) || bytes.Contains(raw, []byte(unrelatedSentinel)) {
					leaked[rel] = true
				}
				if _, err := os.Lstat(filepath.Join(runDir, rel)); err == nil {
					copied = append(copied, rel)
				}
				return nil
			})
			if walkErr != nil {
				t.Fatalf("the capture could not be read: %v", walkErr)
			}
			if len(leaked) > 0 {
				names := make([]string, 0, len(leaked))
				for n := range leaked {
					names = append(names, n)
				}
				sort.Strings(names)
				t.Errorf("the capture of a run that %s holds %q: neither the genesis folder nor a file beside the evidence may be retained", c.outcome, names)
			}
			want := make([]string, 0, len(evidence))
			for n := range evidence {
				want = append(want, n)
			}
			sort.Strings(want)
			sort.Strings(copied)
			if !slices.Equal(copied, want) {
				t.Errorf("the capture of a run that %s copied %q, want exactly the named evidence %q", c.outcome, copied, want)
			}
			for name, body := range evidence {
				if raw, err := os.ReadFile(filepath.Join(capture, name)); err != nil || string(raw) != body {
					t.Errorf("the capture's %s is %q (%v), want %q", name, raw, err, body)
				}
			}
		})
	}
}

func TestARunFolderTheCleanupKeepsHoldsNoGenesisFolder(t *testing.T) {
	for _, c := range []struct {
		name                   string
		break_                 func(t *testing.T, path string)
		rc, complete, retained string
		says                   string
		keeps                  string
	}{
		{"a run that failed", nil, "3", "1", "1",
			"the run did not succeed (exit 3)", "tmp/job.1"},
		{"a sweep that did not complete", nil, "0", "0", "1",
			"cleanup incomplete; retained", "tmp/job.1"},
		{"a retention that was not whole", nil, "0", "1", "0",
			"", "tmp/job.1"},
		{"a job folder holding a file", func(t *testing.T, p string) {
			writeFile(t, filepath.Join(p, "tmp/job.2/handed"), "x")
		}, "0", "1", "1", "the scratch folder of job.2 (rest.log) did not go by rmdir", "tmp/job.2/handed"},
		{"tmp holding a file of the reference's", func(t *testing.T, p string) {
			os.Remove(filepath.Join(p, "tmp/job.1"))
			os.Remove(filepath.Join(p, "tmp/job.2"))
			writeFile(t, filepath.Join(p, "tmp/left"), "x")
			writeFile(t, filepath.Join(p, jobLogsName), "reference reference.log\n")
		}, "0", "1", "1", "the scratch folder of tmp (reference.log) did not go by rmdir", "tmp/left"},
		{"a job's scratch folder that is gone", func(t *testing.T, p string) {
			os.Remove(filepath.Join(p, "tmp/job.2"))
		}, "0", "1", "1", "the scratch folder of job.2 (rest.log) is gone", "tmp/job.1"},
		{"a scratch folder no job made", func(t *testing.T, p string) {
			os.Mkdir(filepath.Join(p, "tmp/job.3"), 0o711)
		}, "0", "1", "1", "its tmp holds job.3, which no job it started made", "tmp/job.3"},
		{"a register of jobs cut short", func(t *testing.T, p string) {
			writeFile(t, filepath.Join(p, jobLogsName), "1 0.log\n2 rest")
		}, "0", "1", "1", "its register of jobs is cut short", "tmp/job.1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, id := made(t)
			plantGenesis(t, path)
			if c.break_ != nil {
				c.break_(t, path)
			}
			rc, msg := runCleanup(path, id, c.rc, c.complete, c.retained)
			if rc != 1 || !strings.Contains(msg, c.says) {
				t.Fatalf("cleanup: %d %q, want 1 saying %q", rc, msg, c.says)
			}
			there(t, filepath.Join(path, c.keeps))
			there(t, filepath.Join(path, "rest.log"))
			there(t, filepath.Join(path, "app-plan/0.log"))
			fi, err := os.Lstat(filepath.Join(path, "genesis"))
			if err == nil {
				t.Fatalf("cleanup kept %s with its genesis folder still in it (%v): the genesis folder goes first on every path that keeps run_dir", path, fi.Mode())
			}
			if !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("whether the kept %s holds its genesis folder could not be read: %v", path, err)
			}
		})
	}
}
