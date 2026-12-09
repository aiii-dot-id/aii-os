//go:build linux

package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
)

func thisBoot(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		t.Fatalf("the boot id cannot be read here (%d bytes, %v)", len(raw), err)
	}
	return strings.TrimSpace(string(raw))
}

func thisMachine(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("/etc/machine-id")
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		t.Fatalf("the machine id cannot be read here (%d bytes, %v)", len(raw), err)
	}
	return strings.TrimSpace(string(raw))
}

func leftRootsAvailable(t *testing.T) {
	t.Helper()
	var missing []string
	if calls["clear-left"] == nil {
		missing = append(missing, "scopedecide clear-left")
	}
	probe, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rc, out, _ := call(mkrun, probe)
	_, path, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\t")
	record, rerr := os.ReadFile(filepath.Join(path, markerName))
	if rc != 0 || rerr != nil || len(strings.TrimSpace(string(record))) == 0 {
		missing = append(missing, "a record in the marker mkrun makes")
	}
	if len(missing) > 0 {
		t.Fatalf("a run cannot clear the genesis folders its account's ended runs left: missing %q (mkrun answered %d; its marker holds %d bytes, %v)", missing, rc, len(record), rerr)
	}
}

func recordFields(t *testing.T, root string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, markerName))
	if err != nil {
		return []string{"the record cannot be read"}
	}
	var wrong []string
	if !strings.Contains(string(raw), thisBoot(t)) {
		wrong = append(wrong, "the record names no boot, or another")
	}
	if !strings.Contains(string(raw), thisMachine(t)) {
		wrong = append(wrong, "the record does not name this machine")
	}
	return wrong
}

func hostQualified(t *testing.T, dir string) (bool, []string) {
	t.Helper()
	all := true
	var said []string
	cond := func(name string, ok bool) {
		all = all && ok
		said = append(said, fmt.Sprintf("%s: %v", name, ok))
	}
	var proc syscall.Statfs_t
	cond("/proc is a procfs", syscall.Statfs("/proc", &proc) == nil && proc.Type == 0x9fa0)
	alone, over := false, false
	if raw, err := os.ReadFile("/proc/self/mountinfo"); err == nil {
		alone, over = procMounts(string(raw))
	}
	cond("one mount at / and one at /proc, a procfs", alone)
	cond("nothing is mounted over the boot id's path", !over)
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	cond("the boot id can be read and is not empty", err == nil && len(strings.TrimSpace(string(boot))) > 0)
	raw, err := os.ReadFile("/etc/machine-id")
	cond("/etc/machine-id can be read", err == nil && len(strings.TrimSpace(string(raw))) > 0)
	var fsst syscall.Statfs_t
	local := false
	if syscall.Statfs(dir, &fsst) == nil {
		switch uint32(fsst.Type) {
		case 0xef53, 0x58465342, 0x9123683e, 0x01021994:
			local = true
		}
	}
	cond("the test's TMPDIR is on a local filesystem", local)
	return all, said
}

func procMounts(table string) (alone, over bool) {
	roots, procs, procfs := 0, 0, false
	for _, line := range strings.Split(table, "\n") {
		pre, post, ok := strings.Cut(line, " - ")
		fields, after := strings.Fields(pre), strings.Fields(post)
		if !ok || len(fields) < 5 || len(after) < 1 {
			continue
		}
		switch fields[4] {
		case "/":
			roots++
		case "/proc":
			procs++
			procfs = after[0] == "proc"
		case "/proc/sys", "/proc/sys/kernel", "/proc/sys/kernel/random", "/proc/sys/kernel/random/boot_id":
			over = true
		}
	}
	return roots == 1 && procs == 1 && procfs, over
}

func runID(t *testing.T, path string) string {
	t.Helper()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := fi.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino)
}

func sleeper(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("sleep", "120")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	return cmd
}

func end(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	cmd.Process.Kill()
	cmd.Wait()
}

func leftRoot(t *testing.T, tmpdir string) string {
	t.Helper()
	rc, out, msg := call(mkrun, tmpdir)
	if rc != 0 {
		t.Fatalf("mkrun: %d %q", rc, msg)
	}
	_, path, _ := strings.Cut(strings.TrimSuffix(out, "\n"), "\t")
	writeFile(t, filepath.Join(path, "rest.log"), "ok\n")
	if err := os.Mkdir(filepath.Join(path, "tmp", "job.1"), 0o711); err != nil {
		t.Fatal(err)
	}
	plantGenesis(t, path)
	return path
}

func cacheUser(t *testing.T, root string) (read func() (string, error)) {
	t.Helper()
	cache := filepath.Join(root, "genesis", "genesis-live-v1.json")
	inherited, err := os.Open(cache)
	if err != nil {
		t.Fatal(err)
	}
	defer inherited.Close()
	user := exec.Command("sh", "-c", `exec 3<&-; read _; exec cat "$AII_GENESIS_CACHE"`)
	user.Env = append(os.Environ(), "AII_GENESIS_CACHE="+cache)
	user.ExtraFiles = []*os.File{inherited}
	in, err := user.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := user.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := user.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { user.Process.Kill(); user.Wait() })
	return func() (string, error) {
		io.WriteString(in, "now\n")
		in.Close()
		got, _ := io.ReadAll(bufio.NewReader(out))
		return string(got), user.Wait()
	}
}

func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		fi, err := os.Lstat(p)
		if err != nil {
			return err
		}
		st := fi.Sys().(*syscall.Stat_t)
		v := fmt.Sprintf("%v %d:%d", fi.Mode(), st.Uid, st.Gid)
		switch {
		case fi.Mode().IsRegular():
			raw, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			h := sha256.Sum256(raw)
			v += " " + hex.EncodeToString(h[:])
		case fi.Mode()&fs.ModeSymlink != 0:
			to, _ := os.Readlink(p)
			v += " -> " + to
		}
		out[rel] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func unchangedBut(t *testing.T, top string, before, after map[string]string, gone ...string) {
	t.Helper()
	want := map[string]string{}
	drop := map[string]bool{}
	for _, root := range gone {
		r, _ := filepath.Rel(top, root)
		drop[filepath.Join(r, "genesis")] = true
		drop[filepath.Join(r, "genesis", "genesis-live-v1.json")] = true
	}
	for k, v := range before {
		if !drop[k] {
			want[k] = v
		}
	}
	var diff []string
	for k, v := range want {
		if after[k] != v {
			diff = append(diff, fmt.Sprintf("%s: %q, was %q", k, after[k], v))
		}
	}
	for k := range after {
		if _, ok := want[k]; !ok {
			diff = append(diff, fmt.Sprintf("%s: %q, which should be gone", k, after[k]))
		}
	}
	sort.Strings(diff)
	if len(diff) > 0 {
		t.Errorf("clear-left changed more, or less, than the genesis folders of the runs that ended:\n%s", strings.Join(diff, "\n"))
	}
}

func keptAsOneOf(t *testing.T, msg, root string, whys ...string) string {
	t.Helper()
	for _, line := range strings.Split(msg, "\n") {
		if rest, ok := strings.CutPrefix(line, "test scope: kept the genesis folder of "+root+": "); ok {
			for _, why := range whys {
				if strings.Contains(rest, why) {
					return why
				}
			}
			t.Errorf("clear-left kept %s saying %q, want it to say one of %q", root, rest, whys)
			return ""
		}
	}
	t.Errorf("clear-left did not name %s as kept (saying one of %q); its standard error was %q", root, whys, msg)
	return ""
}

func notNamed(t *testing.T, out, msg string, roots ...string) {
	t.Helper()
	for _, root := range roots {
		if root != "" && strings.Contains(out+msg, root) {
			t.Errorf("clear-left named %s, which it should not: %q %q", root, out, msg)
		}
	}
}

func TestARunOnThisHostKeepsTheGenesisOfItsSameBootRunsNamed(t *testing.T) {
	leftRootsAvailable(t)
	tmpdir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	qualified, conditions := hostQualified(t, tmpdir)
	t.Logf("this host qualifies: %v (%s)", qualified, strings.Join(conditions, "; "))
	shell := sleeper(t)
	ended := leftRoot(t, tmpdir)
	end(t, shell)
	live := leftRoot(t, tmpdir)
	read := cacheUser(t, live)
	self := leftRoot(t, tmpdir)
	if err := os.RemoveAll(filepath.Join(self, "genesis")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, tmpdir)
	rc, out, msg := call(calls["clear-left"], tmpdir, self, runID(t, self))
	if rc != 0 {
		t.Fatalf("clear-left: %d %q %q, want 0", rc, out, msg)
	}
	if want := "test scope: genesis folders removed from earlier runs that ended: 0\n"; !strings.Contains(out, want) {
		t.Errorf("clear-left said %q, want %q", out, want)
	}
	const holds = "no proof its run has ended"
	for _, root := range []string{ended, live} {
		if qualified {
			keptAsOneOf(t, msg, root, holds)
			if wrong := recordFields(t, root); len(wrong) > 0 {
				t.Errorf("the record of %s, made on a host that qualifies: %s", root, strings.Join(wrong, "; "))
			}
			continue
		}
		keptAsOneOf(t, msg, root, holds, "names no boot", "the boot id could not be read", "is not this machine's view", "is not on a local filesystem")
	}
	notNamed(t, out, msg, self)
	unchangedBut(t, tmpdir, before, tree(t, tmpdir))
	if got, err := read(); err != nil || got != genesisSentinel {
		t.Errorf("a process of a run that closed its inherited descriptor read %q (%v) by the cache's path after clear-left, want %q", got, err, genesisSentinel)
	}
}
