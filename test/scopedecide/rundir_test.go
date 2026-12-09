//go:build unix

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func made(t *testing.T) (path, id string) {
	t.Helper()
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := mkrun([]string{parent}, &out, &errb); rc != 0 {
		t.Fatalf("mkrun: %d %s", rc, errb.String())
	}
	id, path, ok := strings.Cut(strings.TrimSuffix(out.String(), "\n"), "\t")
	if !ok {
		t.Fatalf("mkrun printed %q", out.String())
	}
	for _, d := range []string{"tmp/job.1", "tmp/job.2", "app-plan"} {
		if err := os.Mkdir(filepath.Join(path, d), 0o711); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"app-plan/0.log": "ok\n", "rest.log": "ok\n", jobLogsName: "1 0.log\n2 rest.log\n"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path, id
}

func runCleanup(args ...string) (int, string) {
	var out, errb bytes.Buffer
	rc := cleanup(args, &out, &errb)
	return rc, errb.String()
}

func gone(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s is still there (%v)", p, err)
	}
}

func there(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); err != nil {
		t.Fatalf("%s was removed: %v", p, err)
	}
}

func TestMkrunMakesTheRunFolderOrNothing(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := mkrun([]string{parent}, &out, &errb); rc != 0 {
		t.Fatalf("mkrun: %d %s", rc, errb.String())
	}
	id, path, _ := strings.Cut(strings.TrimSuffix(out.String(), "\n"), "\t")
	if filepath.Dir(path) != parent || !strings.HasPrefix(filepath.Base(path), "tmp.") || len(filepath.Base(path)) != 14 {
		t.Fatalf("mkrun made %q", path)
	}
	for _, c := range []struct {
		name string
		mode os.FileMode
	}{{"", 0o711}, {"tmp", 0o711}} {
		fi, err := os.Lstat(filepath.Join(path, c.name))
		if err != nil || !fi.IsDir() || fi.Mode().Perm() != c.mode {
			t.Fatalf("%s: %v %v, want a folder %o", filepath.Join(path, c.name), fi, err, c.mode)
		}
	}
	if fi, err := os.Lstat(filepath.Join(path, markerName)); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("no marker: %v", err)
	}
	fi, _ := os.Lstat(path)
	if got, _ := devInoOf(fi); got != id {
		t.Fatalf("mkrun printed identity %s, the folder is %s", id, got)
	}
	open, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errb.Reset()
	if rc := mkrun([]string{open}, &out, &errb); rc != 1 || !strings.Contains(errb.String(), "can be written by another account") {
		t.Fatalf("mkrun in a parent anyone can write in: %d %q", rc, errb.String())
	}
	if es, err := os.ReadDir(open); err != nil || len(es) != 0 {
		t.Fatalf("mkrun made %v in a parent it refused (%v)", es, err)
	}
}

func TestMkrunAnswersWholeOrRemovesWhatItMade(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tabbed := filepath.Join(base, "a\tb")
	if err := os.Mkdir(tabbed, 0o700); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := mkrun([]string{tabbed}, &out, &errb); rc != 0 {
		t.Fatalf("mkrun in %q: %d %s", tabbed, rc, errb.String())
	}
	id, path, _ := strings.Cut(strings.TrimSuffix(out.String(), "\n"), "\t")
	if filepath.Dir(path) != tabbed {
		t.Fatalf("mkrun's answer %q reads as %q below %q", out.String(), path, tabbed)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := devInoOf(fi); got != id {
		t.Fatalf("mkrun gave identity %s for %s, which is %s", id, path, got)
	}
	failing := filepath.Join(base, "failing")
	if err := os.Mkdir(failing, 0o700); err != nil {
		t.Fatal(err)
	}
	errb.Reset()
	if rc := mkrun([]string{failing}, failWriter{}, &errb); rc != 1 || !strings.Contains(errb.String(), "could not be written") {
		t.Fatalf("mkrun with a failing writer: %d %q", rc, errb.String())
	}
	if es, err := os.ReadDir(failing); err != nil || len(es) != 0 {
		t.Fatalf("mkrun left %v after its answer failed (%v)", es, err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestCleanupRemovesARunThatSucceeded(t *testing.T) {
	path, id := made(t)
	if rc, msg := runCleanup(path, id, "0", "1", "1"); rc != 0 {
		t.Fatalf("cleanup: %d %s", rc, msg)
	}
	gone(t, path)
}

func TestCleanupKeepsWhatItMayNotRemove(t *testing.T) {
	for _, c := range []struct {
		name   string
		break_ func(t *testing.T, path string)
		args   func(path, id string) []string
		says   string
		keeps  string
	}{
		{"a run that failed", nil, func(p, id string) []string { return []string{p, id, "3", "1", "1"} },
			"the run did not succeed (exit 3)", "tmp/job.1"},
		{"a sweep that did not complete", nil, func(p, id string) []string { return []string{p, id, "0", "0", "1"} },
			"cleanup incomplete; retained", "tmp/job.1"},
		{"a retention that was not whole", nil, func(p, id string) []string { return []string{p, id, "0", "1", "0"} },
			"", "tmp/job.1"},
		{"a marker that is gone", func(t *testing.T, p string) { os.Remove(filepath.Join(p, markerName)) }, nil,
			"its marker is gone", "tmp/job.1"},
		{"a job folder holding a file", func(t *testing.T, p string) {
			os.WriteFile(filepath.Join(p, "tmp/job.2/handed"), []byte("x"), 0o600)
		}, nil, "the scratch folder of job.2 (rest.log) did not go by rmdir", "tmp/job.2/handed"},
		{"tmp holding a file of the reference's", func(t *testing.T, p string) {

			os.Remove(filepath.Join(p, "tmp/job.1"))
			os.Remove(filepath.Join(p, "tmp/job.2"))
			os.WriteFile(filepath.Join(p, "tmp/left"), []byte("x"), 0o600)
			os.WriteFile(filepath.Join(p, jobLogsName), []byte("reference reference.log\n"), 0o600)
		}, nil, "the scratch folder of tmp (reference.log) did not go by rmdir", "tmp/left"},
		{"run_dir replaced by another folder", func(t *testing.T, p string) {
			os.Rename(p, p+".moved")
			os.Mkdir(p, 0o711)
		}, nil, "it is not the folder made for this run (now ", ".moved"},
		{"run_dir moved away", func(t *testing.T, p string) { os.Rename(p, p+".moved") }, nil,
			"it is not the folder made for this run (now unreadable", ".moved"},
		{"a parent another account can write in", func(t *testing.T, p string) { os.Chmod(filepath.Dir(p), 0o777) }, nil,
			"its parent can be written by another account", "tmp/job.1"},
		{"a job's scratch folder that is gone", func(t *testing.T, p string) { os.Remove(filepath.Join(p, "tmp/job.2")) }, nil,
			"the scratch folder of job.2 (rest.log) is gone", markerName},
		{"a scratch folder no job made", func(t *testing.T, p string) { os.Mkdir(filepath.Join(p, "tmp/job.3"), 0o711) }, nil,
			"its tmp holds job.3, which no job it started made", "tmp/job.3"},
		{"a register of jobs that is a named pipe", func(t *testing.T, p string) {
			os.Remove(filepath.Join(p, jobLogsName))
			if err := unix.Mkfifo(filepath.Join(p, jobLogsName), 0o600); err != nil {
				t.Fatal(err)
			}
		}, nil, "its register of jobs is not a regular file", "tmp/job.1"},
		{"a register of jobs cut short", func(t *testing.T, p string) {
			os.WriteFile(filepath.Join(p, jobLogsName), []byte("1 0.log\n2 rest"), 0o600)
		}, nil, "its register of jobs is cut short", "tmp/job.1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path, id := made(t)
			if c.break_ != nil {
				c.break_(t, path)
			}
			args := []string{path, id, "0", "1", "1"}
			if c.args != nil {
				args = c.args(path, id)
			}
			rc, msg := runCleanup(args...)
			if rc != 1 || !strings.Contains(msg, c.says) {
				t.Fatalf("cleanup: %d %q, want 1 saying %q", rc, msg, c.says)
			}
			if c.keeps == ".moved" {
				there(t, filepath.Join(path+".moved", "tmp/job.1"))
				there(t, filepath.Join(path+".moved", "rest.log"))
				return
			}
			there(t, filepath.Join(path, c.keeps))
			there(t, filepath.Join(path, "rest.log"))
		})
	}
}

func TestCleanupRemovesNoReplacementOfItsNameButAnEmptyOne(t *testing.T) {
	for _, holding := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty", true: "holding a file"}[holding], func(t *testing.T) {
			path, id := made(t)
			beforeNameRmdir = func(parent int, name string) {
				if err := os.Rename(path, path+".moved"); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0o711); err != nil {
					t.Fatal(err)
				}
				if holding {
					if err := os.WriteFile(filepath.Join(path, "kept"), []byte("x"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			defer func() { beforeNameRmdir = func(int, string) {} }()
			rc, msg := runCleanup(path, id, "0", "1", "1")
			if es, err := os.ReadDir(path + ".moved"); err != nil || len(es) != 0 {
				t.Fatalf("the folder made was not emptied through its handle: %v (%v)", es, err)
			}
			if !holding {
				if rc != 0 {
					t.Fatalf("an empty replacement: %d %q, want it removed", rc, msg)
				}
				gone(t, path)
				return
			}
			if rc != 1 || !strings.Contains(msg, "its rmdir exited 1") {
				t.Fatalf("a replacement holding a file: %d %q, want it kept, named", rc, msg)
			}
			there(t, filepath.Join(path, "kept"))
		})
	}
}

func TestCleanupEarlyRemovesOnlyWhatMkrunMade(t *testing.T) {
	path, id := made(t)
	if rc, msg := runCleanup("-early", path, id); rc != 1 || !strings.Contains(msg, "which mkrun did not make") {
		t.Fatalf("early removal of a run_dir holding more: %d %q", rc, msg)
	}

	there(t, filepath.Join(path, markerName))
	there(t, filepath.Join(path, "tmp"))

	parent2, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out2, errb2 bytes.Buffer
	if rc := mkrun([]string{parent2}, &out2, &errb2); rc != 0 {
		t.Fatal(errb2.String())
	}
	fullID, full, _ := strings.Cut(strings.TrimSuffix(out2.String(), "\n"), "\t")
	if err := os.WriteFile(filepath.Join(full, "tmp", "left"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc, msg := runCleanup("-early", full, fullID); rc != 1 || !strings.Contains(msg, "its tmp did not go by rmdir") {
		t.Fatalf("early removal with a tmp that is not empty: %d %q", rc, msg)
	}
	there(t, filepath.Join(full, markerName))
	there(t, filepath.Join(full, "tmp", "left"))
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	if rc := mkrun([]string{parent}, &out, &errb); rc != 0 {
		t.Fatal(errb.String())
	}
	freshID, fresh, _ := strings.Cut(strings.TrimSuffix(out.String(), "\n"), "\t")
	if rc, msg := runCleanup("-early", fresh, freshID); rc != 0 {
		t.Fatalf("early removal: %d %q", rc, msg)
	}
	gone(t, fresh)
	if rc, msg := runCleanup("-early", path, "1:1"); rc != 1 || !strings.Contains(msg, "it is not the folder made for this run") {
		t.Fatalf("early removal of another folder: %d %q", rc, msg)
	}
	there(t, path)
}

func TestMkrunRefusesATMPDIRWithALineBreak(t *testing.T) {
	base := t.TempDir()
	broken := filepath.Join(base, "a\nb")
	if err := os.Mkdir(broken, 0o700); err != nil {
		t.Fatal(err)
	}
	if rc, out, msg := call(mkrun, broken); rc != 1 || out != "" || !strings.Contains(msg, "holds a line break") {
		t.Fatalf("mkrun of a TMPDIR with a line break: %d %q %q", rc, out, msg)
	}
	if es, err := os.ReadDir(broken); err != nil || len(es) != 0 {
		t.Fatalf("mkrun made %v below it (%v)", es, err)
	}
	spaced := filepath.Join(base, "build scratch\tx")
	if err := os.Mkdir(spaced, 0o700); err != nil {
		t.Fatal(err)
	}
	if rc, out, msg := call(mkrun, spaced); rc != 0 || !strings.Contains(out, "\t"+spaced+"/tmp.") {
		t.Fatalf("mkrun of a TMPDIR with a space and a tab: %d %q %q", rc, out, msg)
	}
}
