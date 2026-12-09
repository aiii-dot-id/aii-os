//go:build unix

package test

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func nestedScopeTMPDIR(t *testing.T) string {
	t.Helper()
	parent := holdNestedParent(t, "nested-scope-")
	t.Cleanup(func() {
		defer parent.close()
		if t.Failed() {
			t.Logf("the nested runs' folder %s is kept as it is: this test failed, and what its runs kept is the evidence", parent.path)
			return
		}
		if kept := endNestedScopeRuns(parent); len(kept) > 0 {
			t.Errorf("the nested runs' folder %s is kept; nothing here removes a folder recursively:\n%s", parent.path, strings.Join(kept, "\n"))
		}
	})
	return "TMPDIR=" + parent.path
}

const heldDir = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

type nestedParent struct {
	path, base, id string
	dirfd, fd      int
}

func holdNestedParent(t *testing.T, pattern string) *nestedParent {
	t.Helper()
	dir := os.TempDir()
	dirfd, err := unix.Open(dir, heldDir, 0)
	if err != nil {
		t.Fatalf("the TMPDIR %s was not opened as a folder without following a link: %v", dir, err)
	}
	if why := nestedParentHolds(dirfd); why != "" {
		unix.Close(dirfd)
		t.Fatalf("no folder for a nested run is made in %s: %s", dir, why)
	}
	path, err := os.MkdirTemp(dir, pattern)
	if err != nil {
		unix.Close(dirfd)
		t.Fatalf("no folder for a nested run: %v", err)
	}
	p := &nestedParent{path: path, base: filepath.Base(path), dirfd: dirfd, fd: -1}
	if why := p.hold(true); why != "" {
		p.close()
		t.Fatalf("%s: %s", path, why)
	}
	return p
}

func holdNestedFolder(t *testing.T, path string) *nestedParent {
	t.Helper()
	dirfd, err := unix.Open(filepath.Dir(path), heldDir, 0)
	if err != nil {
		t.Fatalf("%s was not opened as a folder without following a link: %v", filepath.Dir(path), err)
	}
	p := &nestedParent{path: path, base: filepath.Base(path), dirfd: dirfd, fd: -1}
	if why := nestedParentHolds(dirfd); why != "" {
		p.close()
		t.Fatalf("%s: %s", path, why)
	}
	if why := p.hold(false); why != "" {
		p.close()
		t.Fatalf("%s: %s", path, why)
	}
	return p
}

func (p *nestedParent) hold(made bool) string {
	fd, err := unix.Openat(p.dirfd, p.base, heldDir, 0)
	if err != nil {
		return fmt.Sprintf("it was not opened as a folder without following a link: %v", err)
	}
	p.fd = fd
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Sprintf("its identity could not be read: %v", err)
	}
	p.id = fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	if made {
		if names, err := heldNames(fd); err != nil || len(names) > 0 || st.Uid != uint32(os.Geteuid()) || st.Mode&0o077 != 0 {
			return fmt.Sprintf("the folder opened is not the one just made (owner %d, mode %o, %d names, %v)", st.Uid, st.Mode&0o7777, len(names), err)
		}
	}
	return p.nameHolds()
}

func nestedParentHolds(fd int) string {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Sprintf("the folder it is in could not be read: %v", err)
	}
	me := uint32(os.Geteuid())
	if st.Mode&unix.S_ISVTX != 0 && (st.Uid == 0 || st.Uid == me) {
		return ""
	}
	if st.Uid == me && st.Mode&0o022 == 0 {
		return ""
	}
	return fmt.Sprintf("the folder it is in can be written by another account (owner %d, mode %o), so its names cannot be held", st.Uid, st.Mode&0o7777)
}

func (p *nestedParent) nameHolds() string {
	if why := nestedParentHolds(p.dirfd); why != "" {
		return why
	}
	var st unix.Stat_t
	if err := unix.Fstatat(p.dirfd, p.base, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return fmt.Sprintf("its name no longer names the folder made (%v, made %s)", err, p.id)
	}
	if now := fmt.Sprintf("%d:%d", st.Dev, st.Ino); st.Mode&unix.S_IFMT != unix.S_IFDIR || now != p.id {
		return fmt.Sprintf("its name no longer names the folder made (now %s, made %s)", now, p.id)
	}
	return ""
}

func (p *nestedParent) close() {
	for _, fd := range []*int{&p.fd, &p.dirfd} {
		if *fd >= 0 {
			unix.Close(*fd)
			*fd = -1
		}
	}
}

func endNestedScopeRuns(p *nestedParent) []string {
	if why := p.nameHolds(); why != "" {
		return []string{p.path + ": " + why + "; what is at the name is left as it is, unlisted"}
	}
	names, err := heldNames(p.fd)
	if err != nil {
		return []string{fmt.Sprintf("%s: it could not be listed: %v", p.path, err)}
	}
	var kept []string
	for _, n := range names {
		kept = append(kept, endNestedScopeRun(p.fd, p.path, n)...)
	}
	if len(kept) > 0 {
		return kept
	}

	if why := p.nameHolds(); why != "" {
		return []string{p.path + ": " + why + "; what is at the name is left as it is"}
	}
	if err := unix.Unlinkat(p.dirfd, p.base, unix.AT_REMOVEDIR); err != nil {
		return []string{fmt.Sprintf("%s: its rmdir failed: %v", p.path, err)}
	}
	return nil
}

func endNestedScopeRun(dirfd int, dirPath, name string) []string {
	path := filepath.Join(dirPath, name)
	fd, id, _, why := openNestedRun(dirfd, name)
	if why != "" {
		return []string{path + ": " + why}
	}
	defer unix.Close(fd)
	var kept []string
	tmp, err := unix.Openat(fd, "tmp", heldDir, 0)
	switch {
	case errors.Is(err, unix.ENOENT):
	case err != nil:
		return []string{fmt.Sprintf("%s/tmp: it was not opened as a folder without following a link (%v); it is left as it is, and nothing it may lead to is listed", path, err)}
	default:
		jobs, err := heldNames(tmp)
		if err != nil {
			unix.Close(tmp)
			return []string{fmt.Sprintf("%s/tmp: it could not be listed: %v", path, err)}
		}
		for _, j := range jobs {
			kept = append(kept, endRunsInScratch(tmp, filepath.Join(path, "tmp"), j)...)
		}
		unix.Close(tmp)
	}
	if len(kept) > 0 {
		return kept
	}

	unowned, why := unownedRunEntries(fd)
	if why != "" {
		return []string{path + ": " + why + "; the run is left as it is"}
	}
	if len(unowned) > 0 {
		for _, n := range unowned {
			kept = append(kept, filepath.Join(path, n)+": an entry that the runner does not own; it stands, and the run is left as it is, with it")
		}
		return kept
	}
	tool := os.Getenv("AII_SCOPEDECIDE")
	if tool == "" {
		return []string{path + ": AII_SCOPEDECIDE names no test/scopedecide to end it with"}
	}

	args := []string{"cleanup", path, id, "0", "1", "1"}
	var st unix.Stat_t
	if err := unix.Fstatat(fd, ".job-logs", &st, unix.AT_SYMLINK_NOFOLLOW); errors.Is(err, unix.ENOENT) {
		args = []string{"cleanup", "-early", path, id}
	}
	cmd := exec.Command(tool, args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "AII_SCOPEDECIDE_SEAM=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return []string{fmt.Sprintf("%s: %v: %s", path, err, strings.TrimSpace(string(out)))}
	}
	return nil
}

func endRunsInScratch(tmpfd int, tmpPath, job string) []string {
	scratch := filepath.Join(tmpPath, job)
	jfd, err := unix.Openat(tmpfd, job, heldDir, 0)
	if err != nil {
		return []string{fmt.Sprintf("%s: it was not opened as a folder without following a link (%v); it is left as it is, and nothing it may lead to is listed", scratch, err)}
	}
	defer unix.Close(jfd)
	names, err := heldNames(jfd)
	if err != nil {
		return []string{fmt.Sprintf("%s: it could not be listed: %v", scratch, err)}
	}
	var kept []string
	for _, n := range names {
		fd, _, marked, why := openNestedRun(jfd, n)
		switch {
		case why == "":
			unix.Close(fd)
			kept = append(kept, endNestedScopeRun(jfd, scratch, n)...)
		case marked:
			kept = append(kept, filepath.Join(scratch, n)+": "+why)
		}
	}
	return kept
}

func openNestedRun(dirfd int, name string) (fd int, id string, marked bool, why string) {
	fd, err := unix.Openat(dirfd, name, heldDir, 0)
	if err != nil {
		return -1, "", false, fmt.Sprintf("not a run folder of the runner's: it was not opened as a folder without following a link (%v); it is left as it is", err)
	}
	var st, m unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return -1, "", false, fmt.Sprintf("not a run folder of the runner's: its identity could not be read (%v)", err)
	}
	if err := unix.Fstatat(fd, ".aii-race-scope", &m, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		unix.Close(fd)
		return -1, "", false, "not a run folder of the runner's: it holds no marker of the runner's; it is left as it is"
	}
	if m.Mode&unix.S_IFMT != unix.S_IFREG {
		unix.Close(fd)
		return -1, "", true, fmt.Sprintf("a marked folder not shown to be a run of the runner's own: its marker is not a regular file (mode %o), and it is not opened; it is left as it is, with what is in it", m.Mode)
	}
	id = fmt.Sprintf("%d:%d", st.Dev, st.Ino)
	if why := nestedRunRecordWhy(fd, st, id); why != "" {
		unix.Close(fd)
		return -1, "", true, "a marked folder not shown to be a run of the runner's own: " + why + "; it is left as it is, with what is in it"
	}
	return fd, id, true, ""
}

func nestedRunRecordWhy(fd int, st unix.Stat_t, id string) string {
	me := uint32(os.Geteuid())
	if st.Uid != me || st.Mode&0o022 != 0 {
		return fmt.Sprintf("its folder is not this account's alone (owner %d, mode %o)", st.Uid, st.Mode&0o7777)
	}
	mfd, err := unix.Openat(fd, ".aii-race-scope", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Sprintf("its marker was not opened without following a link (%v)", err)
	}
	f := os.NewFile(uintptr(mfd), "marker")
	defer f.Close()
	var m unix.Stat_t
	if err := unix.Fstat(mfd, &m); err != nil || m.Mode&unix.S_IFMT != unix.S_IFREG || m.Uid != me || m.Mode&0o022 != 0 {
		return fmt.Sprintf("its marker is not a regular file of this account's alone (owner %d, mode %o, %v)", m.Uid, m.Mode&0o7777, err)
	}
	buf, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil {
		return fmt.Sprintf("its record could not be read (%v)", err)
	}
	if len(buf) > 4096 {
		return "its record is longer than the 4096 bytes its reader takes, so it is not read whole"
	}

	raw := string(buf)
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	whole := strings.HasSuffix(raw, "\n") && len(lines) == 6 && lines[0] == "aii run record 1"
	for i, k := range []string{"folder", "machine", "fs-type", "fs-dev", "boot"} {
		if !whole {
			break
		}
		v, ok := strings.CutPrefix(lines[i+1], k+" ")
		whole = ok && v != "" && !strings.ContainsAny(v, " \t")
	}
	if !whole {
		return "its record is not whole, six lines each in its place, as mkrun writes it"
	}
	if lines[1] != "folder "+id {
		return "its record is not the one mkrun wrote for this folder (it names another folder)"
	}
	return ""
}

var (
	runnerRootFiles = map[string]bool{
		".aii-race-scope": true, ".job-logs": true, ".scope-lists": true, ".scopedecide": true, ".skipreport": true,
		"finder-packages": true, "finder-rows": true, "rest-packages": true, "rest-logs": true,
		"browser-logs": true, "browser-jobs": true, "browser-elsewhere": true, "browser-assigned": true,
	}
	runnerPlanFiles = map[string]bool{
		"listed": true, "listed.list.out": true, "listed.list.out.rc": true, "browser": true, "tests": true,
		"elsewhere": true, "elsewhere-none": true, "elsewhere-manifest": true, "manifest": true, "jobs": true, "scope-logs": true,
	}
	runnerBrowserFiles = map[string]bool{
		"listed": true, "listed.list.out": true, "listed.list.out.rc": true, "tests": true, "elsewhere": true, "elsewhere-manifest": true,
	}
	runnerScopesName = regexp.MustCompile(`^scopes\.[A-Za-z0-9]{6}$`)
	runnerBrowserDir = regexp.MustCompile(`^browser-(0|[1-9][0-9]*)$`)
	runnerShardFile  = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(regex|tests)$`)
	runnerShardLog   = regexp.MustCompile(`^(0|[1-9][0-9]*)\.log$`)
	runnerJobKey     = regexp.MustCompile(`^([0-9]+|reference)$`)
)

const recordLimit = 1 << 20

func unownedRunEntries(fd int) ([]string, string) {
	reg, why := runJobRegister(fd)
	if why != "" {
		return nil, why
	}
	names, err := heldNames(fd)
	if err != nil {
		return nil, fmt.Sprintf("its root could not be listed (%v)", err)
	}
	root := reg[""]
	scopes, why := recordedScopeLists(fd)
	if why != "" {
		return nil, why
	}
	var out []string
	for _, n := range names {
		logs := reg[n]
		switch {
		case n == "tmp" || n == "genesis":
			if !heldKindAt(fd, n, unix.S_IFDIR) {
				out = append(out, n)
			}
		case runnerRootFiles[n] || scopes[n] || root[n] || (strings.HasSuffix(n, ".rc") && root[strings.TrimSuffix(n, ".rc")]):
			if !heldKindAt(fd, n, unix.S_IFREG) {
				out = append(out, n)
			}
		case runnerBrowserDir.MatchString(n) && logs["listed.list.out"]:
			shards := registeredShards(logs)
			var sub map[string]func(string) bool
			if len(shards) > 0 {
				sub = map[string]func(string) bool{"plan": func(m string) bool {
					if g := runnerShardFile.FindStringSubmatch(m); g != nil {
						return shards[g[1]]
					}
					return m == "manifest"
				}}
			}
			out = append(out, unownedIn(fd, n, func(m string) bool {
				return runnerBrowserFiles[m] || logs[m] || (strings.HasSuffix(m, ".rc") && logs[strings.TrimSuffix(m, ".rc")])
			}, sub)...)
		case logs != nil && !runnerBrowserDir.MatchString(n):
			shards := registeredShards(logs)
			out = append(out, unownedIn(fd, n, func(m string) bool {
				if g := runnerShardFile.FindStringSubmatch(m); g != nil {
					return shards[g[1]]
				}
				return runnerPlanFiles[m] || logs[m] || (strings.HasSuffix(m, ".rc") && logs[strings.TrimSuffix(m, ".rc")])
			}, nil)...)
		default:
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out, ""
}

func recordedScopeLists(fd int) (map[string]bool, string) {
	lists := map[string]bool{}
	raw, why := readHeldRecord(fd, ".scope-lists", recordLimit)
	if why != "" || len(raw) == 0 {
		return lists, why
	}
	if !strings.HasSuffix(string(raw), "\n") {
		return nil, "its record of its lists of scopes does not end with a whole line"
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if !runnerScopesName.MatchString(line) || lists[line] {
			return nil, fmt.Sprintf("its record of its lists of scopes holds a line that is not one list's name, once (%q)", line)
		}
		lists[line] = true
	}
	return lists, ""
}

func registeredShards(logs map[string]bool) map[string]bool {
	shards := map[string]bool{}
	for l := range logs {
		if g := runnerShardLog.FindStringSubmatch(l); g != nil {
			shards[g[1]] = true
		}
	}
	return shards
}

func unownedIn(fd int, name string, owned func(string) bool, sub map[string]func(string) bool) []string {
	dfd, err := unix.Openat(fd, name, heldDir, 0)
	if err != nil {
		return []string{name}
	}
	defer unix.Close(dfd)
	names, err := heldNames(dfd)
	if err != nil {
		return []string{name}
	}
	var out []string
	for _, m := range names {
		if rule, ok := sub[m]; ok && heldKindAt(dfd, m, unix.S_IFDIR) {
			for _, e := range unownedIn(dfd, m, rule, nil) {
				out = append(out, name+"/"+e)
			}
			continue
		}
		if !owned(m) || !heldKindAt(dfd, m, unix.S_IFREG) {
			out = append(out, name+"/"+m)
		}
	}
	return out
}

func heldKindAt(fd int, name string, kind uint32) bool {
	var st unix.Stat_t
	return unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && uint32(st.Mode)&unix.S_IFMT == kind
}

func readHeldRecord(fd int, name string, limit int64) ([]byte, string) {
	var st unix.Stat_t
	switch err := unix.Fstatat(fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case errors.Is(err, unix.ENOENT):
		return nil, ""
	case err != nil:
		return nil, fmt.Sprintf("its %s could not be read (%v)", name, err)
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return nil, fmt.Sprintf("its %s is not a regular file", name)
	}
	rfd, err := unix.Openat(fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Sprintf("its %s could not be opened (%v)", name, err)
	}
	f := os.NewFile(uintptr(rfd), name)
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, fmt.Sprintf("its %s could not be read (%v)", name, err)
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Sprintf("its %s is longer than the %d bytes its reader takes, so it is not read whole", name, limit)
	}
	return raw, ""
}

func runJobRegister(fd int) (map[string]map[string]bool, string) {
	reg := map[string]map[string]bool{"": {}}
	raw, why := readHeldRecord(fd, ".job-logs", recordLimit)
	if why != "" || len(raw) == 0 {
		return reg, why
	}
	if !strings.HasSuffix(string(raw), "\n") {
		return nil, "its job list does not end with a whole line"
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		key, log, ok := strings.Cut(line, " ")
		dir, file := filepath.Split(log)
		dir = strings.TrimSuffix(dir, "/")
		if !ok || !runnerJobKey.MatchString(key) || file == "" || filepath.IsAbs(log) || filepath.Clean(log) != log ||
			strings.Contains(dir, "/") || dir == ".." || file == ".." || dir == "." || dir == "tmp" || dir == "genesis" {
			return nil, fmt.Sprintf("its job list holds a line that is not a job and its log (%q)", line)
		}
		if reg[dir] == nil {
			reg[dir] = map[string]bool{}
		}
		reg[dir][file] = true
	}
	return reg, ""
}

func heldNames(fd int) ([]string, error) {
	d, err := unix.Openat(fd, ".", heldDir, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(d), "held")
	defer f.Close()
	return f.Readdirnames(-1)
}

func nestedControlParent(t *testing.T) *nestedParent {
	t.Helper()
	p := holdNestedParent(t, "nested-scope-control-")
	t.Cleanup(func() {
		defer p.close()
		if p.nameHolds() != "" {
			return
		}
		if err := unix.Unlinkat(p.dirfd, p.base, unix.AT_REMOVEDIR); err != nil {
			t.Errorf("the control's folder %s is kept: %v", p.path, err)
		}
	})
	return p
}

func keptNestedRun(t *testing.T, dir string) string {
	t.Helper()
	tool := os.Getenv("AII_SCOPEDECIDE")
	if tool == "" {
		t.Fatal("AII_SCOPEDECIDE names no test/scopedecide (TestMain builds it)")
	}
	out, err := exec.Command(tool, "mkrun", dir).Output()
	if err != nil {
		t.Fatalf("mkrun: %v", err)
	}
	id, path, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\t")
	if !ok {
		t.Fatalf("mkrun printed %q", out)
	}
	if fi, err := os.Lstat(path); err != nil {
		t.Fatal(err)
	} else if got, _ := devIno(fi); got != id {
		t.Fatalf("the identity read here is %q, mkrun made %q", got, id)
	}
	if err := os.Mkdir(filepath.Join(path, "tmp", "job.1"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{".job-logs": "1 rest.log\n", "rest.log": "--- FAIL: TestPlanted\n"} {
		if err := os.WriteFile(filepath.Join(path, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestANestedRunKeptWithItsOwnFilesOnlyEnds(t *testing.T) {
	parent := nestedControlParent(t)
	keptNestedRun(t, parent.path)
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("a run kept with its own files only was kept:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(parent.path); !os.IsNotExist(err) {
		t.Fatalf("the folder made for the run is still there (%v)", err)
	}
}

func TestANestedRunWhoseJobLeftAFileIsKeptAndNamed(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	sentinel := filepath.Join(run, "tmp", "job.1", "handed-over")
	if err := os.WriteFile(sentinel, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], run+": ") || !strings.Contains(kept[0], "job.1 (rest.log)") {
		t.Fatalf("a run whose job left a file was not kept by its path, naming the job:\n%s", strings.Join(kept, "\n"))
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "x" {
		t.Fatalf("the file the job left did not stand (%q, %v)", b, err)
	}

	if err := os.Remove(sentinel); err != nil {
		t.Fatal(err)
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with the file gone the run was still kept:\n%s", strings.Join(kept, "\n"))
	}
}

func TestANestedRunInAJobsScratchFolderEndsFirst(t *testing.T) {
	parent := nestedControlParent(t)
	outer := keptNestedRun(t, parent.path)
	inner := keptNestedRun(t, filepath.Join(outer, "tmp", "job.1"))
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("a run holding a run in its job's scratch folder was kept:\n%s", strings.Join(kept, "\n"))
	}
	for _, p := range []string{inner, outer, parent.path} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Fatalf("%s is still there (%v)", p, err)
		}
	}
}

func TestANestedRunsLinkedJobFolderIsNotFollowed(t *testing.T) {
	parent, elsewhere := nestedControlParent(t), nestedControlParent(t)
	outer := keptNestedRun(t, parent.path)
	target := keptNestedRun(t, elsewhere.path)
	job := filepath.Join(outer, "tmp", "job.1")
	if err := syscall.Rmdir(job); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere.path, job); err != nil {
		t.Fatal(err)
	}
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], job+": it was not opened as a folder without following a link") {
		t.Fatalf("a linked job folder was not kept by its path:\n%s", strings.Join(kept, "\n"))
	}
	if fi, err := os.Lstat(job); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link did not stand (%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(target, ".aii-race-scope")); err != nil {
		t.Fatalf("the run the link leads to was touched: %v", err)
	}

	if err := os.Remove(job); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(job, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*nestedParent{parent, elsewhere} {
		if kept := endNestedScopeRuns(p); len(kept) > 0 {
			t.Fatalf("with the link gone a run in %s was still kept:\n%s", p.path, strings.Join(kept, "\n"))
		}
	}
}

func TestANestedRunsFolderReplacedAtItsNameIsNotTouched(t *testing.T) {
	parent := nestedControlParent(t)
	keptNestedRun(t, parent.path)
	moved := parent.path + ".moved"
	if err := os.Rename(parent.path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(parent.path, 0o700); err != nil {
		t.Fatal(err)
	}
	other := keptNestedRun(t, parent.path)
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], parent.path+": its name no longer names the folder made (now ") {
		t.Fatalf("a folder replaced at the name was not reported as such:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(filepath.Join(other, ".aii-race-scope")); err != nil {
		t.Fatalf("the run in the replacement was touched: %v", err)
	}

	replacement := holdNestedFolder(t, parent.path)
	defer replacement.close()
	if kept := endNestedScopeRuns(replacement); len(kept) > 0 {
		t.Fatalf("the control's replacement did not end:\n%s", strings.Join(kept, "\n"))
	}
	if err := os.Rename(moved, parent.path); err != nil {
		t.Fatal(err)
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("the folder made, back at its name, did not end:\n%s", strings.Join(kept, "\n"))
	}
}

func TestANestedRunsMarkedFolderNotProvenIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	outer := keptNestedRun(t, parent.path)
	copied := filepath.Join(outer, "tmp", "job.1", "tmp.copied")
	if err := os.Mkdir(copied, 0o700); err != nil {
		t.Fatal(err)
	}
	record, err := os.ReadFile(filepath.Join(outer, ".aii-race-scope"))
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(copied, ".aii-race-scope")
	if err := os.WriteFile(marker, record, 0o600); err != nil {
		t.Fatal(err)
	}
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], copied+": a marked folder not shown to be a run of the runner's own: its record is not the one mkrun wrote") {
		t.Fatalf("a marked folder whose record names another folder was not kept by its path:\n%s", strings.Join(kept, "\n"))
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != string(record) {
		t.Fatalf("the marked folder's marker did not stand (%v)", err)
	}
	if _, err := os.Lstat(filepath.Join(outer, ".aii-race-scope")); err != nil {
		t.Fatalf("the run above it was ended: %v", err)
	}

	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Rmdir(copied); err != nil {
		t.Fatal(err)
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with the copy gone the run was still kept:\n%s", strings.Join(kept, "\n"))
	}
}

func TestAFolderBesideTheNestedRunsThatIsNotARunIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	stray := filepath.Join(parent.path, "stray")
	if err := os.Mkdir(stray, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], stray+": not a run folder") {
		t.Fatalf("a folder with no runner's marker was not kept by its path:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(stray); err != nil {
		t.Fatalf("the folder that is not a run did not stand: %v", err)
	}
	if err := syscall.Rmdir(stray); err != nil {
		t.Fatal(err)
	}
}

func TestANestedRunWithAnEntryTheRunnerDidNotNameKeepsIt(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	left := filepath.Join(run, "left-beside-the-runs-files")
	if err := os.WriteFile(left, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], left+": ") {
		t.Fatalf("a run whose root holds an entry the runner did not name was not kept, naming the entry:\n%s", strings.Join(kept, "\n"))
	}
	if b, err := os.ReadFile(left); err != nil || string(b) != "x" {
		t.Fatalf("the entry the runner did not name did not stand (%q, %v)", b, err)
	}
	if _, err := os.Lstat(filepath.Join(run, ".aii-race-scope")); err != nil {
		t.Fatalf("the run was ended: %v", err)
	}

	if err := os.Remove(left); err != nil {
		t.Fatal(err)
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with the entry gone the run was still kept:\n%s", strings.Join(kept, "\n"))
	}
}

func TestANestedRunWithOnlyTheRunnersKnownFilesEnds(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	if err := os.Mkdir(filepath.Join(run, "tmp", "job.2"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"app-plan"} {
		if err := os.Mkdir(filepath.Join(run, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		".job-logs":       "1 rest.log\n2 app-plan/0.log\n",
		"rest.log.rc":     "1 x\n",
		"app-plan/0.log":  "--- FAIL: TestPlanted\n",
		"finder-packages": "./internal/other\n",
	} {
		if err := os.WriteFile(filepath.Join(run, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	keptRunEntry(t, run, "scopes.Ab3dE9", "123\nrest\n"+filepath.Join(run, "rest.log")+"\n")
	keptRunEntry(t, run, ".scope-lists", "scopes.Ab3dE9\n")
	keptRunEntry(t, run, ".skipreport", "a built program\n")
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("a run holding only the runner's known files was kept:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(parent.path); !os.IsNotExist(err) {
		t.Fatalf("the folder made for the run is still there (%v)", err)
	}
}

func keptRunEntry(t *testing.T, run, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(run, name)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func keptAndThenEnds(t *testing.T, parent *nestedParent, run, entry, within string) {
	t.Helper()
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], filepath.Join(run, entry)+": ") {
		t.Fatalf("%s was not kept by its path:\n%s", entry, strings.Join(kept, "\n"))
	}
	file := filepath.Join(run, entry, within)
	if b, err := os.ReadFile(file); err != nil || string(b) != "x" {
		t.Fatalf("what %s held did not stand (%q, %v)", entry, b, err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	for d := filepath.Dir(file); d != filepath.Dir(filepath.Join(run, entry)); d = filepath.Dir(d) {
		if err := syscall.Rmdir(d); err != nil {
			t.Fatal(err)
		}
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with %s gone the run was still kept:\n%s", entry, strings.Join(kept, "\n"))
	}
}

func TestANestedRunsUnregisteredPlanFolderIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	keptRunEntry(t, run, "unrelated-plan/listed", "x")
	keptAndThenEnds(t, parent, run, "unrelated-plan", "listed")
}

func TestANestedRunsFileBesideARegisteredPlanLogIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	if err := os.Mkdir(filepath.Join(run, "tmp", "job.2"), 0o700); err != nil {
		t.Fatal(err)
	}
	keptRunEntry(t, run, ".job-logs", "1 rest.log\n2 app-plan/0.log\n")
	keptRunEntry(t, run, "app-plan/0.log", "--- FAIL: TestPlanted\n")
	keptRunEntry(t, run, "app-plan/left-beside", "x")
	keptAndThenEnds(t, parent, run, "app-plan/left-beside", "")
}

func TestANestedRunsBrowserFolderWithoutItsDiscoveryRecordIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	keptRunEntry(t, run, "finder-rows", "fixture/a a\nfixture/b b\n")
	keptRunEntry(t, run, "browser-1/listed", "x")
	keptAndThenEnds(t, parent, run, "browser-1", "listed")
}

func TestANestedRunsPlanInAnUnselectedBrowserFolderIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	if err := os.Mkdir(filepath.Join(run, "tmp", "job.2"), 0o700); err != nil {
		t.Fatal(err)
	}
	keptRunEntry(t, run, "finder-rows", "fixture/a a\n")
	keptRunEntry(t, run, ".job-logs", "1 rest.log\n2 browser-0/listed.list.out\n")
	for _, n := range []string{"listed", "listed.list.out", "tests"} {
		keptRunEntry(t, run, "browser-0/"+n, "x\n")
	}
	plan := filepath.Join(run, "browser-0", "plan")
	if err := os.Mkdir(plan, 0o700); err != nil {
		t.Fatal(err)
	}
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], plan+": ") {
		t.Fatalf("a plan in an unselected browser folder was not kept by its path:\n%s", strings.Join(kept, "\n"))
	}
	if fi, err := os.Lstat(plan); err != nil || !fi.IsDir() {
		t.Fatalf("the plan folder did not stand (%v)", err)
	}
	if err := syscall.Rmdir(plan); err != nil {
		t.Fatal(err)
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with the plan gone the run was still kept:\n%s", strings.Join(kept, "\n"))
	}
}

func TestANestedRunsJobListLongerThanItsReaderKeepsTheRun(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	keptRunEntry(t, run, ".job-logs", "1 rest.log\n"+strings.Repeat("#", 1<<20)+"\n")
	kept := endNestedScopeRuns(parent)
	if len(kept) != 1 || !strings.HasPrefix(kept[0], run+": ") || !strings.Contains(kept[0], "longer than") {
		t.Fatalf("a job list longer than its reader was not kept, saying so:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(filepath.Join(run, ".aii-race-scope")); err != nil {
		t.Fatalf("the run was ended: %v", err)
	}
	keptRunEntry(t, run, ".job-logs", "1 rest.log\n")
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with its job list whole the run was still kept:\n%s", strings.Join(kept, "\n"))
	}
}

func TestANestedRunsSkipreportFolderIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	keptRunEntry(t, run, ".skipreport/inside", "x")
	keptAndThenEnds(t, parent, run, ".skipreport", "inside")
}

func TestANestedRunWithTheRunnersPlanFilesEnds(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	for _, j := range []string{"job.2", "job.3", "job.4", "job.5"} {
		if err := os.Mkdir(filepath.Join(run, "tmp", j), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(run, "rest.log")); err != nil {
		t.Fatal(err)
	}
	keptRunEntry(t, run, ".job-logs", "1 app-plan/0.log\n2 app-plan/1.log\n3 browser-0/listed.list.out\n4 browser-0/0.log\n5 browser-1/listed.list.out\n")
	for _, n := range []string{"0.log", "0.log.rc", "0.regex", "0.tests", "1.log", "1.regex", "1.tests", "listed", "listed.list.out",
		"listed.list.out.rc", "browser", "tests", "elsewhere", "elsewhere-none", "elsewhere-manifest", "manifest", "jobs", "scope-logs"} {
		keptRunEntry(t, run, "app-plan/"+n, "x\n")
	}
	keptRunEntry(t, run, "finder-rows", "fixture/a a\nfixture/b b\n")
	for _, n := range []string{"listed", "listed.list.out", "listed.list.out.rc", "tests", "elsewhere", "elsewhere-manifest",
		"0.log", "0.log.rc", "plan/0.regex", "plan/0.tests", "plan/manifest"} {
		keptRunEntry(t, run, "browser-0/"+n, "x\n")
	}
	for _, n := range []string{"listed", "listed.list.out", "tests"} {
		keptRunEntry(t, run, "browser-1/"+n, "x\n")
	}
	keptRunEntry(t, run, ".skipreport", "a built program\n")
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("a run holding only the runner's plan files was kept:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(parent.path); !os.IsNotExist(err) {
		t.Fatalf("the folder made for the run is still there (%v)", err)
	}
}

func TestANestedRunWithTheReferenceLaneEnds(t *testing.T) {
	parent := nestedControlParent(t)
	run := keptNestedRun(t, parent.path)
	keptRunEntry(t, run, ".job-logs", "1 rest.log\nreference reference.log\n")
	keptRunEntry(t, run, "reference.log", "--- FAIL: TestPlanted\n")
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("a run with the reference lane registered was kept:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(parent.path); !os.IsNotExist(err) {
		t.Fatalf("the folder made for the run is still there (%v)", err)
	}
}

func scopeListRun(t *testing.T, parent *nestedParent) string {
	t.Helper()
	run := keptNestedRun(t, parent.path)
	keptRunEntry(t, run, "scopes.Gn1n3x", "123\nrest\n"+filepath.Join(run, "rest.log")+"\n")
	keptRunEntry(t, run, ".scope-lists", "scopes.Gn1n3x\n")
	return run
}

func keptByPath(t *testing.T, kept []string, path, body string) {
	t.Helper()
	named := false
	for _, k := range kept {
		named = named || strings.HasPrefix(k, path+": ")
	}
	if !named {
		t.Fatalf("%s was not kept by its path:\n%s", path, strings.Join(kept, "\n"))
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != body {
		t.Fatalf("%s did not stand (%q, %v)", path, b, err)
	}
}

func TestANestedRunsSecondScopesListIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	run := scopeListRun(t, parent)
	second := filepath.Join(run, "scopes.Zz9Yy8")
	keptRunEntry(t, run, "scopes.Zz9Yy8", "x")
	keptByPath(t, endNestedScopeRuns(parent), second, "x")
	if err := os.Remove(second); err != nil {
		t.Fatal(err)
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with the second list gone the run was still kept:\n%s", strings.Join(kept, "\n"))
	}
}

func TestANestedRunsScopesListAtAnUnrecordedNameIsKept(t *testing.T) {
	parent := nestedControlParent(t)
	run := scopeListRun(t, parent)
	body, err := os.ReadFile(filepath.Join(run, "scopes.Gn1n3x"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(run, "scopes.Gn1n3x")); err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(run, "scopes.Qq7Rr6")
	keptRunEntry(t, run, "scopes.Qq7Rr6", string(body))
	keptByPath(t, endNestedScopeRuns(parent), copied, string(body))
	if err := os.Remove(copied); err != nil {
		t.Fatal(err)
	}
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("with the copy gone the run was still kept:\n%s", strings.Join(kept, "\n"))
	}
}

func TestANestedRunWithItsTwoRecordedScopesListsEnds(t *testing.T) {
	parent := nestedControlParent(t)
	run := scopeListRun(t, parent)
	keptRunEntry(t, run, "scopes.Br0wsr", "124\nbrowser\n"+filepath.Join(run, "browser.log")+"\n")
	keptRunEntry(t, run, ".scope-lists", "scopes.Gn1n3x\nscopes.Br0wsr\n")
	if kept := endNestedScopeRuns(parent); len(kept) > 0 {
		t.Fatalf("a run with its two recorded lists was kept:\n%s", strings.Join(kept, "\n"))
	}
	if _, err := os.Lstat(parent.path); !os.IsNotExist(err) {
		t.Fatalf("the folder made for the run is still there (%v)", err)
	}
}
