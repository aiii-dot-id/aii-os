//go:build unix

package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const markerName = ".aii-race-scope"

const selfName = ".scopedecide"

const genesisName = "genesis"

var beforeNameRmdir = func(parent int, name string) {}

const jobLogsName = ".job-logs"

type ident struct {
	id   string
	mode uint32
	uid  uint32
}

func fstat(fd int) (ident, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return ident{}, err
	}
	return ident{fmt.Sprintf("%d:%d", st.Dev, st.Ino), uint32(st.Mode), st.Uid}, nil
}

func fstatat(dirfd int, name string) (ident, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return ident{}, err
	}
	return ident{fmt.Sprintf("%d:%d", st.Dev, st.Ino), uint32(st.Mode), st.Uid}, nil
}

func parentHolds(fd int) error {
	st, err := fstat(fd)
	if err != nil {
		return fmt.Errorf("its parent could not be read: %v", err)
	}
	me := uint32(os.Geteuid())
	if st.mode&unix.S_ISVTX != 0 && (st.uid == 0 || st.uid == me) {
		return nil
	}
	if st.uid == me && st.mode&0o022 == 0 {
		return nil
	}
	return fmt.Errorf("its parent can be written by another account (owner %d, mode %o), so its name cannot be held", st.uid, st.mode&0o7777)
}

func openDir(dirfd int, name string) (int, error) {
	return unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

func names(fd int) ([]string, error) {
	d, err := openDir(fd, ".")
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(d), "dir")
	defer f.Close()
	list, err := f.Readdirnames(-1)
	sort.Strings(list)
	return list, err
}

func mkrun(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || args[0] == "" {
		usage(stderr)
		return 2
	}
	parentPath := filepath.Clean(args[0])

	if strings.ContainsAny(parentPath, "\n\r") {
		say(stderr, "TMPDIR %q holds a line break: the run's lists and job rows are read a line at a time", parentPath)
		return 1
	}
	parent, err := unix.Open(parentPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		say(stderr, "TMPDIR %s cannot be opened: %v", parentPath, err)
		return 1
	}
	defer unix.Close(parent)
	if err := parentHolds(parent); err != nil {
		say(stderr, "no run folder is made in %s: %v", parentPath, err)
		return 1
	}
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	for try := 0; try < 16; try++ {
		var b [10]byte
		if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
			say(stderr, "no random name: %v", err)
			return 1
		}
		for i := range b {
			b[i] = letters[int(b[i])%len(letters)]
		}
		name := "tmp." + string(b[:])
		if err := unix.Mkdirat(parent, name, 0o700); err != nil {
			if errors.Is(err, unix.EEXIST) {
				continue
			}
			say(stderr, "no run folder could be made in %s: %v", parentPath, err)
			return 1
		}
		path := filepath.Join(parentPath, name)
		fd, err := openDir(parent, name)
		if err != nil {
			say(stderr, "%s, just made, cannot be opened: %v; it is left as it is", path, err)
			return 1
		}
		defer unix.Close(fd)
		st, err := fstat(fd)
		if err == nil && seamOn("mkrun-ident-unreadable") {
			err = errors.New("planted")
		}
		if err != nil {
			say(stderr, "the identity of %s could not be read: %v; it is left as it is", path, err)
			return 1
		}
		if st.mode&unix.S_IFMT != unix.S_IFDIR || st.uid != uint32(os.Geteuid()) {
			say(stderr, "%s is not a folder of the caller's; it is left as it is", path)
			return 1
		}
		if list, err := names(fd); err != nil || len(list) != 0 {
			say(stderr, "%s, just made, is not known to be empty (%q, %v); it is left as it is", path, list, err)
			return 1
		}

		if err := writeRecord(parent, fd, st.id); err != nil {
			say(stderr, "the marker of %s cannot be made: %v", path, err)
			return 1
		}
		if err := unix.Mkdirat(fd, "tmp", 0o700); err != nil {
			say(stderr, "%s/tmp cannot be made: %v", path, err)
			return 1
		}
		for _, n := range []string{".", "tmp"} {
			if err := unix.Fchmodat(fd, n, 0o711, 0); err != nil {
				say(stderr, "%s cannot be made 711: %v", filepath.Join(path, n), err)
				return 1
			}
		}
		if rc := answer(stdout, "answer for "+path, fmt.Sprintf("%s\t%s\n", st.id, path), stderr); rc != 0 || seamOn("mkrun-write-fails") {

			var kept error
			if e := unix.Unlinkat(fd, "tmp", unix.AT_REMOVEDIR); e != nil {
				kept = e
			} else if e := unix.Unlinkat(fd, markerName, 0); e != nil {
				kept = e
			} else if st2, e := fstatat(parent, name); e != nil || st2.id != st.id {
				kept = fmt.Errorf("its name is no longer the folder made (%v)", e)
			} else if e := unix.Unlinkat(parent, name, unix.AT_REMOVEDIR); e != nil {
				kept = e
			}
			if kept != nil {
				say(stderr, "the answer for %s could not be written; it is kept: %v", path, kept)
			} else {
				say(stderr, "the answer for %s could not be written; it is removed", path)
			}
			return 1
		}
		return 0
	}
	say(stderr, "no fresh run folder could be made in %s", parentPath)
	return 1
}

type runDir struct {
	parent, fd int
	path, name string
	id         string
}

func openRun(path, id string) (*runDir, string) {
	path = filepath.Clean(path)
	parent, err := unix.Open(filepath.Dir(path), unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Sprintf("its parent cannot be opened: %v", err)
	}
	r := &runDir{parent: parent, fd: -1, path: path, name: filepath.Base(path), id: id}
	if kind := seamValue("rundir-swap-early"); kind != "" {
		plantSwap(parent, r.name, kind)
	}
	if why := r.nameHolds("rundir-ident-unreadable"); why != "" {
		r.close()
		return nil, why
	}
	fd, err := openDir(parent, r.name)
	if err != nil {
		r.close()
		return nil, fmt.Sprintf("it cannot be opened: %v", err)
	}
	r.fd = fd
	if st, err := fstat(fd); err != nil || st.id != id {
		r.close()
		return nil, fmt.Sprintf("the folder opened is not the folder made for this run (%v)", err)
	}
	return r, ""
}

func (r *runDir) close() {
	if r.fd >= 0 {
		unix.Close(r.fd)
	}
	unix.Close(r.parent)
}

func (r *runDir) nameHolds(unreadable string) string {
	if err := parentHolds(r.parent); err != nil {
		return err.Error()
	}
	st, err := fstatat(r.parent, r.name)
	if err == nil && seamOn(unreadable) {
		err = errors.New("planted")
	}
	if err != nil {
		return fmt.Sprintf("it is not the folder made for this run (now unreadable, made %s)", r.id)
	}
	if st.mode&unix.S_IFMT != unix.S_IFDIR || st.id != r.id {
		return fmt.Sprintf("it is not the folder made for this run (now %s, made %s)", st.id, r.id)
	}
	return ""
}

func (r *runDir) removeName() string {
	if why := r.nameHolds("rundir-ident-unreadable-late"); why != "" {
		return why
	}
	if kind := seamValue("rundir-swap"); kind != "" {
		plantSwap(r.parent, r.name, kind)
	}
	beforeNameRmdir(r.parent, r.name)
	if err := unix.Unlinkat(r.parent, r.name, unix.AT_REMOVEDIR); err != nil {
		return fmt.Sprintf("its rmdir exited 1 (%v); what is at its name is kept", err)
	}
	return ""
}

func (r *runDir) removeOwn(name string) error {

	root, err := os.OpenRoot(fmt.Sprintf("/dev/fd/%d", r.fd))
	if err != nil {
		return err
	}
	defer root.Close()
	seamLog("removeall " + name)
	return root.RemoveAll(name)
}

func (r *runDir) markerHolds() bool {
	st, err := fstatat(r.fd, markerName)
	return err == nil && st.mode&unix.S_IFMT == unix.S_IFREG && !seamOn("marker-gone")
}

func (r *runDir) dropGenesis() error {
	st, err := fstatat(r.fd, genesisName)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("its genesis folder could not be read: %v", err)
	}
	if st.mode&unix.S_IFMT != unix.S_IFDIR || st.uid != uint32(os.Geteuid()) {
		return fmt.Errorf("what is at the name of its genesis folder is not a folder of the runner's (mode %o, owner %d), so nothing there is removed", st.mode, st.uid)
	}
	if err := r.removeOwn(genesisName); err != nil {
		return fmt.Errorf("its genesis folder could not be removed: %v", err)
	}
	if _, err := fstatat(r.fd, genesisName); err == nil {
		return errors.New("its genesis folder is still there after its removal")
	} else if !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("whether its genesis folder is gone could not be read: %v", err)
	}
	return nil
}

const genesisKept = "kept %s with its genesis cache still on disk: %v; remove %s by hand"

const genesisUnknown = "kept %s: its genesis cache may still be on disk: %s; nothing in it is removed"

func keepWithoutGenesis(path, id string, stderr io.Writer) int {
	r, why := openRun(path, id)
	if r == nil {
		say(stderr, genesisUnknown, path, why)
		return 1
	}
	defer r.close()
	if !r.markerHolds() {
		say(stderr, genesisUnknown, path, "its marker is gone, so it is not known to be this run's directory")
		return 1
	}
	if err := r.dropGenesis(); err != nil {
		say(stderr, genesisKept, path, err, filepath.Join(path, genesisName))
	}
	return 1
}

func (r *runDir) jobLogs() (map[string]string, error) {
	out := map[string]string{}

	fd, err := unix.Openat(r.fd, jobLogsName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), jobLogsName)
	defer f.Close()
	if st, err := fstat(fd); err != nil || st.mode&unix.S_IFMT != unix.S_IFREG {
		return nil, fmt.Errorf("its register of jobs is not a regular file (%v)", err)
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return parseJobLogs(raw)
}

func parseJobLogs(raw []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		return nil, errors.New("its register of jobs is cut short")
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if line == "" {
			continue
		}
		n, log, ok := strings.Cut(line, " ")
		if _, err := strconv.Atoi(n); !ok || log == "" || strings.Contains(log, " ") || (err != nil && n != "reference") {
			return nil, fmt.Errorf("its register of jobs holds %q, not a job and its log", line)
		}
		if _, seen := out[n]; seen {
			return nil, fmt.Errorf("its register of jobs names %s twice", n)
		}
		out[n] = log
	}
	return out, nil
}

func cleanup(args []string, stdout, stderr io.Writer) int {
	if len(args) == 3 && args[0] == "-early" {
		return cleanupEarly(args[1], args[2], stderr)
	}
	if len(args) != 5 {
		usage(stderr)
		return 2
	}
	path, id, rc := args[0], args[1], args[2]
	complete, retained := args[3] == "1", args[4] == "1"
	if _, err := strconv.Atoi(rc); err != nil {
		say(stderr, "kept %s: the run's exit %q is not a number", path, rc)
		return keepWithoutGenesis(path, id, stderr)
	}
	if !complete {
		say(stderr, "cleanup incomplete; retained %s", path)
		return keepWithoutGenesis(path, id, stderr)
	}
	if !retained {

		return keepWithoutGenesis(path, id, stderr)
	}

	r, why := openRun(path, id)
	if r == nil {
		say(stderr, "kept %s: %s; nothing is removed", path, why)
		return 1
	}
	defer r.close()
	if !r.markerHolds() {
		say(stderr, "kept %s: its marker is gone, so it is not known to be this run's directory; root removes nothing recursively in it", path)
		return 1
	}

	if err := r.dropGenesis(); err != nil {
		say(stderr, genesisKept, path, err, filepath.Join(path, genesisName))
		return 1
	}
	if rc != "0" {
		say(stderr, "kept %s: the run did not succeed (exit %s), so a folder a test handed over may be below it; root removes nothing recursively above it", path, rc)
		return 1
	}

	tmp, err := openDir(r.fd, "tmp")
	if err != nil {
		say(stderr, "kept %s: after a run that succeeded, its tmp could not be opened (%v); root removes nothing recursively above a folder a test may have handed over", path, err)
		return 1
	}
	list, err := names(tmp)
	if err != nil {
		unix.Close(tmp)
		say(stderr, "kept %s: after a run that succeeded, its tmp could not be listed (%v); root removes nothing recursively above a folder a test may have handed over", path, err)
		return 1
	}
	logs, err := r.jobLogs()
	if err != nil {
		unix.Close(tmp)
		say(stderr, "kept %s: after a run that succeeded, %v; root removes nothing recursively above a folder a test may have handed over", path, err)
		return 1
	}

	var unknown, lost []string
	for _, n := range list {
		num, isJob := strings.CutPrefix(n, "job.")
		if _, ok := logs[num]; isJob && !ok {
			unknown = append(unknown, n)
		}
	}
	jobs := make([]string, 0, len(logs))
	for num := range logs {
		if num != "reference" {
			jobs = append(jobs, num)
		}
	}
	sort.Slice(jobs, func(i, j int) bool { a, _ := strconv.Atoi(jobs[i]); b, _ := strconv.Atoi(jobs[j]); return a < b })
	for _, num := range jobs {
		if !slices.Contains(list, "job."+num) {
			lost = append(lost, fmt.Sprintf("job.%s (%s)", num, logs[num]))
		}
	}
	if len(unknown) > 0 || len(lost) > 0 {
		unix.Close(tmp)
		var why []string
		if len(lost) > 0 {
			why = append(why, "the scratch folder of "+strings.Join(lost, " ")+" is gone")
		}
		if len(unknown) > 0 {
			why = append(why, "its tmp holds "+strings.Join(unknown, " ")+", which no job it started made")
		}
		say(stderr, "kept %s: after a run that succeeded, %s; root removes nothing recursively above a folder a test may have handed over", path, strings.Join(why, ", and "))
		return 1
	}
	var left []string
	for _, num := range jobs {
		n := "job." + num
		seamLog("rmdir tmp/" + n)
		if err := unix.Unlinkat(tmp, n, unix.AT_REMOVEDIR); err != nil || seamOn("job-rmdir-fails") {
			left = append(left, fmt.Sprintf("%s (%s)", n, logs[num]))
		}
	}
	unix.Close(tmp)
	if len(left) == 0 {
		seamLog("rmdir tmp")
		if err := unix.Unlinkat(r.fd, "tmp", unix.AT_REMOVEDIR); err != nil {
			left = append(left, "tmp")
			if log, ok := logs["reference"]; ok {
				left[len(left)-1] = fmt.Sprintf("tmp (%s)", log)
			}
		}
	}
	if len(left) > 0 {
		say(stderr, "kept %s: after a run that succeeded, the scratch folder of %s did not go by rmdir; root removes nothing recursively above a folder a test may have handed over", path, strings.Join(left, " "))
		return 1
	}

	own, err := names(r.fd)
	if err != nil {
		say(stderr, "kept %s: its own files could not be listed: %v", path, err)
		return 1
	}
	for _, n := range own {
		if err := r.removeOwn(n); err != nil {
			say(stderr, "kept %s: its own %s could not be removed: %v", path, n, err)
			return 1
		}
	}
	if why := r.removeName(); why != "" {
		say(stderr, "kept %s: %s", path, why)
		return 1
	}
	return 0
}

func cleanupEarly(path, id string, stderr io.Writer) int {
	r, why := openRun(path, id)
	if r == nil {
		say(stderr, "kept %s: %s", path, why)
		return 1
	}
	defer r.close()
	list, err := names(r.fd)
	if err != nil {
		say(stderr, "%s could not be removed: %v", path, err)
		return 1
	}

	for _, n := range list {
		if n != markerName && n != selfName && n != "tmp" {
			say(stderr, "%s could not be removed: it holds %q, which mkrun did not make", path, n)
			return 1
		}
	}

	if slices.Contains(list, "tmp") {
		seamLog("rmdir tmp")
		if err := unix.Unlinkat(r.fd, "tmp", unix.AT_REMOVEDIR); err != nil {
			say(stderr, "%s could not be removed: its tmp did not go by rmdir (%v); it is kept with its marker", path, err)
			return 1
		}
	}
	for _, n := range list {
		if n == "tmp" {
			continue
		}
		seamLog("unlink " + n)
		if err := unix.Unlinkat(r.fd, n, 0); err != nil {
			say(stderr, "%s could not be removed: %v", path, err)
			return 1
		}
	}
	if why := r.removeName(); why != "" {
		say(stderr, "%s could not be removed: %s", path, why)
		return 1
	}
	return 0
}
