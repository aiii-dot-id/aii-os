//go:build unix

package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var code int
	switch os.Args[1] {
	case "wall":
		code = wall(os.Args[2:])
	case "unprivileged":
		code = unprivileged(os.Args[2:])
	case "enter":
		code = enter(os.Args[2:])
	case "enter-uid":
		sayAs = "unprivileged"
		code = enterUID(os.Args[2:])
	case "empty":
		code = empty(os.Args[2:])
	default:
		usage()
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: handover wall -go GO -pkg PKG -prefix PREFIX | unprivileged -go GO -manifest FILE -verifier FILE | enter WANT HOMEID HOME -- CMD... | enter-uid WANTUID DIR -- CMD... | empty WANT HOMEID HOME [MODE]")
	os.Exit(2)
}

var sayAs = "wall"

func say(format string, a ...any) { fmt.Fprintf(os.Stderr, sayAs+": "+format+"\n", a...) }

const worker = 65534

var randReader io.Reader = rand.Reader

func want() (string, error) {
	if os.Geteuid() == 0 {
		return idsString(worker, worker, []int{worker}), nil
	}
	groups, err := os.Getgroups()
	if err != nil {
		return "", fmt.Errorf("the caller's groups could not be read: %v", err)
	}
	return idsString(os.Getuid(), os.Getgid(), groups), nil
}

func idsString(uid, gid int, groups []int) string {
	g := slices.Clone(groups)
	if !slices.Contains(g, gid) {
		g = append(g, gid)
	}
	slices.Sort(g)
	g = slices.Compact(g)
	parts := make([]string, len(g))
	for i, n := range g {
		parts[i] = strconv.Itoa(n)
	}
	return fmt.Sprintf("%d:%d:%s", uid, gid, strings.Join(parts, ","))
}

type procIDs struct {
	uid, euid, gid, egid int
	groups               []int
}

func readIDs() (procIDs, error) {
	groups, err := os.Getgroups()
	return procIDs{os.Getuid(), os.Geteuid(), os.Getgid(), os.Getegid(), groups}, err
}

func checkIDs(want string, p procIDs) error {
	got := idsString(p.uid, p.gid, p.groups)
	if p.euid != p.uid || p.egid != p.gid {
		return fmt.Errorf("%s with effective uid %d and gid %d (want %s)", got, p.euid, p.egid, want)
	}
	if got != want {
		return fmt.Errorf("%s (want %s)", got, want)
	}
	return nil
}

type statInfo struct {
	id   string
	mode uint32
	uid  uint32
}

func fstat(fd int) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return statInfo{}, err
	}
	return statInfo{fmt.Sprintf("%d:%d", st.Dev, st.Ino), uint32(st.Mode), st.Uid}, nil
}

func fstatat(dirfd int, name string) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return statInfo{}, err
	}
	return statInfo{fmt.Sprintf("%d:%d", st.Dev, st.Ino), uint32(st.Mode), st.Uid}, nil
}

func parentHolds(fd int, name string) error {
	st, err := fstat(fd)
	if err != nil {
		return fmt.Errorf("the parent %s could not be read: %v", name, err)
	}
	me := uint32(os.Geteuid())
	if st.mode&unix.S_ISVTX != 0 && (st.uid == 0 || st.uid == me) {
		return nil
	}
	if st.uid == me && st.mode&0o022 == 0 {
		return nil
	}
	return fmt.Errorf("the parent %s can be written by another account (owner %d, mode %o), so a name in it cannot be held", name, st.uid, st.mode&0o7777)
}

type stage struct {
	parent     int
	parentPath string
	name       string
	fd         int
	path       string
	id         string
	handed     bool
	homeFd     int
	homeID     string
	files      []string
	dirs       []string
}

func makeStage(prefix string) (*stage, error) {
	parentPath, err := filepath.EvalSymlinks(os.TempDir())
	if err == nil {
		parentPath, err = filepath.Abs(parentPath)
	}
	if err != nil {
		return nil, fmt.Errorf("TMPDIR %s cannot be resolved: %v", os.TempDir(), err)
	}
	parent, err := unix.Open(parentPath, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("TMPDIR %s cannot be opened: %v", parentPath, err)
	}
	if err := parentHolds(parent, parentPath); err != nil {
		unix.Close(parent)
		return nil, err
	}
	for i := 0; i < 16; i++ {
		var b [6]byte
		if _, err := io.ReadFull(randReader, b[:]); err != nil {
			unix.Close(parent)
			return nil, fmt.Errorf("no random name: %v", err)
		}
		name := fmt.Sprintf("%s.%x", prefix, b)
		if err := unix.Mkdirat(parent, name, 0o700); err != nil {
			if errors.Is(err, unix.EEXIST) {
				continue
			}
			unix.Close(parent)
			return nil, fmt.Errorf("no folder could be made in %s: %v", parentPath, err)
		}
		path := filepath.Join(parentPath, name)
		if seamOn("stage-not-empty") {
			plantEntry(parent, name)
		}
		fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			unix.Close(parent)
			return nil, fmt.Errorf("%s, just made, cannot be opened: %v; it is left as it is", path, err)
		}
		st, err := fstat(fd)
		if err == nil && seamOn("owner-read-fails") {
			err = errors.New("planted")
		}
		if err != nil {
			unix.Close(fd)
			unix.Close(parent)
			return nil, fmt.Errorf("the owner of %s could not be read: %v; it is left as it is", path, err)
		}
		if st.mode&unix.S_IFMT != unix.S_IFDIR || st.uid != uint32(os.Geteuid()) {
			unix.Close(fd)
			unix.Close(parent)
			return nil, fmt.Errorf("%s is not a folder of the caller's; it is left as it is", path)
		}
		if err := emptyListing(fd); err != nil {
			unix.Close(fd)
			unix.Close(parent)
			return nil, fmt.Errorf("%s, just made, is not known to be empty (%v); it is left as it is", path, err)
		}

		if err := seamRecord("stage " + st.id); err != nil {
			unix.Close(fd)
			unix.Close(parent)
			return nil, fmt.Errorf("the seam register could not be written: %v; %s is left as it is", err, path)
		}
		return &stage{parent: parent, parentPath: parentPath, name: name, fd: fd, path: path, id: st.id, homeFd: -1}, nil
	}
	unix.Close(parent)
	return nil, fmt.Errorf("no fresh folder could be made in %s", parentPath)
}

func listing(fd int) (*os.File, error) {
	d, err := unix.Openat(fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(d), "stage"), nil
}

func emptyListing(fd int) error {
	f, err := listing(fd)
	if err != nil {
		return err
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	if len(names) > 0 {
		return fmt.Errorf("it holds %q", names[0])
	}
	if !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

func (s *stage) writeFile(name string, data []byte, mode uint32) error {
	fd, err := unix.Openat(s.fd, name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return fmt.Errorf("%s cannot be made: %v", filepath.Join(s.path, name), err)
	}
	s.files = append(s.files, name)
	f := os.NewFile(uintptr(fd), name)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("%s cannot be written: %v", filepath.Join(s.path, name), err)
	}
	if err := unix.Fchmod(fd, mode); err != nil {
		f.Close()
		return fmt.Errorf("%s cannot be made %o: %v", filepath.Join(s.path, name), mode, err)
	}
	return f.Close()
}

func (s *stage) makeHome() error {
	if err := unix.Mkdirat(s.fd, "home", 0o700); err != nil {
		return fmt.Errorf("home cannot be made in %s: %v", s.path, err)
	}
	fd, err := unix.Openat(s.fd, "home", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("home, just made, cannot be opened: %v", err)
	}
	st, err := fstat(fd)
	if err != nil {
		unix.Close(fd)
		return fmt.Errorf("home's identity could not be read: %v", err)
	}
	s.homeFd, s.homeID = fd, st.id
	if err := seamRecord("home " + st.id); err != nil {
		return fmt.Errorf("the seam register could not be written: %v", err)
	}
	return nil
}

func (s *stage) open() error {
	if err := unix.Fchmod(s.fd, 0o711); err != nil {
		return fmt.Errorf("%s cannot be made 0711: %v", s.path, err)
	}
	st, err := fstat(s.fd)
	if err != nil || st.mode&0o777 != 0o711 {
		return fmt.Errorf("%s is not 0711 (%o, %v)", s.path, st.mode&0o777, err)
	}
	return nil
}

func (s *stage) hand() error {
	defer func() { unix.Close(s.homeFd); s.homeFd = -1 }()
	s.handed = true
	if os.Geteuid() == 0 {
		if err := unix.Fchown(s.homeFd, worker, worker); err != nil {
			return fmt.Errorf("home could not be handed to %d: %v", worker, err)
		}
	}
	if seamOn("chown-changes-then-fails") {
		plantInHome(s.homeFd)
		return errors.New("home could not be handed over (planted, after a change)")
	}
	if seamOn("home-holds-a-file") {
		plantInHome(s.homeFd)
	}
	return nil
}

func asWorker(env []string, cmd ...string) *exec.Cmd {
	args := append([]string{"env", "-i", "PATH=" + os.Getenv("PATH")}, env...)
	args = append(args, seamEnv()...)
	args = append(args, cmd...)
	if os.Geteuid() == 0 {
		args = append([]string{"setpriv", "--reuid=65534", "--regid=65534", "--clear-groups"}, args...)
	}
	c := exec.Command(args[0], args[1:]...)
	c.Stdin = nil
	return c
}

func (s *stage) mkdir(name string, mode uint32) error {
	if err := unix.Mkdirat(s.fd, name, mode); err != nil {
		return fmt.Errorf("%s cannot be made: %v", filepath.Join(s.path, name), err)
	}
	s.dirs = append(s.dirs, name)
	if err := unix.Fchmodat(s.fd, name, mode, 0); err != nil {
		return fmt.Errorf("%s cannot be made %o: %v", filepath.Join(s.path, name), mode, err)
	}
	return nil
}

func (s *stage) ownDirsWritable() []string {
	var left []string
	for _, d := range s.dirs {
		st, err := fstatat(s.fd, d)
		if err == nil {
			err = unix.Fchmodat(s.fd, d, (st.mode&0o7777)|0o700, 0)
		}
		if err != nil {
			left = append(left, fmt.Sprintf("chmod u+w of %s exited 1 (%v)", filepath.Join(s.path, d), err))
		}
	}
	return left
}

func (s *stage) finish(self, ids string) bool {
	defer unix.Close(s.parent)
	defer unix.Close(s.fd)
	if s.homeFd >= 0 {
		unix.Close(s.homeFd)
		s.homeFd = -1
	}

	if kind := seamValue("stage-swap-early"); kind != "" {
		plantSwap(s.parent, s.name, kind)
	}
	if !s.nameHolds("stage-ident-unreadable-early") {
		return false
	}
	if !s.handed {
		s.ownDirsWritable()
		if err := removeAllBelow(s.fd); err != nil {
			say("%s, root's alone, could not be emptied: %v", s.path, err)
			return false
		}
		return s.removeName()
	}
	var left []string
	c := asWorker([]string{"HOME=" + filepath.Join(s.path, "home")}, self, "empty", ids, s.homeID, filepath.Join(s.path, "home"), sayAs)
	c.Stdout, c.Stderr = os.Stderr, os.Stderr
	if err := c.Run(); err != nil {
		left = append(left, fmt.Sprintf("the worker's emptying step exited %s", exitOf(err)))
	}
	st, err := fstatat(s.fd, "home")
	if err == nil && seamOn("home-ident-unreadable") {
		err = errors.New("planted")
	}
	switch {
	case err != nil:
		say("%s:%s home's identity could not be read: %v; all of %s is kept, and nothing is removed", s.path, joined(left), err, s.path)
		return false
	case st.mode&unix.S_IFMT != unix.S_IFDIR:
		say("%s:%s home is no longer a folder; all of %s is kept, and nothing is removed", s.path, joined(left), s.path)
		return false
	case st.id != s.homeID:
		say("%s:%s home is not the folder handed over (now %s, handed %s); all of %s is kept, and nothing is removed", s.path, joined(left), st.id, s.homeID, s.path)
		return false
	}
	if err := s.rmdir("home"); err != nil {
		left = append(left, fmt.Sprintf("rmdir of home exited 1 (%v)", err))
	}

	left = append(left, s.ownDirsWritable()...)
	for _, f := range s.files {
		if err := s.unlink(f); err != nil {
			left = append(left, fmt.Sprintf("rm -f of %s exited 1 (%v)", filepath.Join(s.path, f), err))
		}
	}
	for i := len(s.dirs) - 1; i >= 0; i-- {
		if err := s.rmdir(s.dirs[i]); err != nil {
			left = append(left, fmt.Sprintf("rmdir of %s exited 1 (%v)", filepath.Join(s.path, s.dirs[i]), err))
		}
	}
	if len(left) > 0 {

		if s.removeName() {
			say("%s:%s nothing of it is left, and the stage fails", s.path, joined(left))
			return false
		}
		say("%s:%s what is left of it is kept, and root removes nothing recursively after the hand-over", s.path, joined(left))
		return false
	}
	return s.removeName()
}

func (s *stage) nameHolds(unreadable string) bool {
	if err := parentHolds(s.parent, s.parentPath); err != nil {
		say("kept %s: %v", s.path, err)
		return false
	}
	st, err := fstatat(s.parent, s.name)
	if err == nil && seamOn(unreadable) {
		err = errors.New("planted")
	}
	if err != nil {
		say("the identity of %s could not be read: %v; it is kept, and nothing is removed", s.path, err)
		return false
	}
	if st.mode&unix.S_IFMT != unix.S_IFDIR || st.id != s.id {
		say("%s is not the folder made for this run (now %s, made %s); it is kept, and nothing is removed", s.path, st.id, s.id)
		return false
	}
	return true
}

func (s *stage) removeName() bool {
	if !s.nameHolds("stage-ident-unreadable") {
		return false
	}

	if kind := seamValue("stage-swap"); kind != "" {
		plantSwap(s.parent, s.name, kind)
	}
	seamLog("rmdir " + s.path)
	if err := unix.Unlinkat(s.parent, s.name, unix.AT_REMOVEDIR); err != nil {
		say("rmdir of %s exited 1 (%v); what is at the name is kept", s.path, err)
		return false
	}
	return true
}

func joined(left []string) string {
	if len(left) == 0 {
		return ""
	}
	return " " + strings.Join(left, "; ") + ";"
}

func (s *stage) rmdir(name string) error {
	if name == "home" && seamOn("rmdir-home-fails") {
		return errors.New("planted")
	}
	seamLog("rmdir " + name)
	if !strings.Contains(name, "/") {
		return unix.Unlinkat(s.fd, name, unix.AT_REMOVEDIR)
	}
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(name)
}

func (s *stage) unlink(name string) error {
	if seamOn("unlink-fails") {
		return errors.New("planted")
	}
	seamLog("unlink " + name)
	var err error
	if !strings.Contains(name, "/") {
		err = unix.Unlinkat(s.fd, name, 0)
	} else {
		var root *os.Root
		if root, err = s.openRoot(); err == nil {
			err = root.Remove(name)
			root.Close()
		}
	}
	if errors.Is(err, unix.ENOENT) || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *stage) openRoot() (*os.Root, error) {
	return os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", s.fd))
}

func removeAllBelow(fd int) error {
	f, err := listing(fd)
	if err != nil {
		return err
	}
	names, err := f.Readdirnames(-1)
	f.Close()
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range names {
		seamLog("removeall " + name)
		if err := root.RemoveAll(name); err != nil {
			return err
		}
	}
	return nil
}

func exitOf(err error) string {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return strconv.Itoa(ee.ExitCode())
	}
	return err.Error()
}

func (s *stage) selfCopy() (string, error) {
	if err := s.writeFile("handover", program.raw, 0o755); err != nil {
		return "", err
	}

	staged, err := s.readBack("handover")
	if err != nil {
		return "", err
	}
	if err := seamRecord(fmt.Sprintf("selfcopy %x", sha256.Sum256(staged))); err != nil {
		return "", fmt.Errorf("the seam register could not be written: %v", err)
	}
	return filepath.Join(s.path, "handover"), nil
}

func (s *stage) readBack(name string) ([]byte, error) {
	fd, err := unix.Openat(s.fd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read back: %v", filepath.Join(s.path, name), err)
	}
	f := os.NewFile(uintptr(fd), filepath.Join(s.path, name))
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("%s cannot be read back: %v", filepath.Join(s.path, name), err)
	}
	return raw, nil
}

var program struct {
	path string
	raw  []byte
}

func readSelf() error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("this program's own path cannot be read: %v", err)
	}
	image := exe
	if runtime.GOOS == "linux" {
		image = "/proc/self/exe"
	}
	f, err := os.Open(image)
	if err != nil {
		return fmt.Errorf("this program's own bytes cannot be read: %v", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err == nil && seamOn("self-read-fails") {
		err = errors.New("planted")
	}
	if err != nil {
		return fmt.Errorf("this program's own bytes cannot be read: %v", err)
	}
	program.path, program.raw = exe, raw
	return nil
}

func wall(args []string) int {
	fs := flag.NewFlagSet("wall", flag.ContinueOnError)
	g := fs.String("go", "go", "the toolchain the gate resolved")
	pkg := fs.String("pkg", "./internal/tools", "the package of the wall's tests")
	prefix := fs.String("prefix", "TestOnLinux", "the prefix of the wall's tests")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *g == "" || *pkg == "" || *prefix == "" {
		usage()
	}
	if runtime.GOOS != "linux" {
		fmt.Println("wall: the Linux wall's stage runs on Linux only; nothing here to prove")
		return 0
	}
	if err := readSelf(); err != nil {
		say("%v", err)
		return 1
	}
	ids, err := want()
	if err != nil {
		say("%v", err)
		return 1
	}
	s, err := makeStage("aiiw")
	if err != nil {
		say("%v", err)
		return 1
	}
	rc, ok := s.wallRun(*g, *pkg, *prefix, ids)
	if !s.finish(filepath.Join(s.path, "handover"), ids) {
		return 1
	}
	if !ok && rc == 0 {
		return 1
	}
	return rc
}

func (s *stage) wallRun(g, pkg, prefix, ids string) (int, bool) {
	build := exec.Command(g, "test", "-c", "-o", filepath.Join(s.path, "tools.test"), pkg)
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	s.files = append(s.files, "tools.test")
	if err := build.Run(); err != nil {
		say("the build of %s failed: %s", pkg, exitOf(err))
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() > 0 {
			return ee.ExitCode(), false
		}
		return 1, false
	}
	if err := unix.Fchmodat(s.fd, "tools.test", 0o755, 0); err != nil {
		say("%s cannot be made 0755: %v", filepath.Join(s.path, "tools.test"), err)
		return 1, false
	}
	self, err := s.selfCopy()
	if err != nil {
		say("%v", err)
		return 1, false
	}
	if err := s.makeHome(); err != nil {
		say("%v", err)
		return 1, false
	}
	if err := s.open(); err != nil {
		say("%v", err)
		return 1, false
	}
	if err := s.hand(); err != nil {
		say("%v", err)
		return 1, false
	}
	home := filepath.Join(s.path, "home")
	env := []string{"HOME=" + home, "TMPDIR=" + home}
	tests := filepath.Join(s.path, "tools.test")
	var listing bytes.Buffer
	list := asWorker(env, self, "enter", ids, s.homeID, home, "--", tests, "-test.list", "^"+prefix)
	list.Stdout, list.Stderr = &listing, &listing
	listErr := list.Run()
	if err := s.writeFile("bin-list.txt", listing.Bytes(), 0o644); err != nil {
		say("%v", err)
		return 1, false
	}
	if listErr != nil {
		os.Stdout.Write(listing.Bytes())
		return 1, false
	}
	var expected bytes.Buffer
	sel := exec.Command(g, "run", "./test/testselect", "-go", g, "-mode", "wall-list", "-list-file", filepath.Join(s.path, "bin-list.txt"), "-pkg", pkg, "-prefix", prefix)
	sel.Stdout, sel.Stderr = &expected, os.Stderr
	if err := sel.Run(); err != nil {
		return 1, false
	}
	if err := s.writeFile("expected.txt", expected.Bytes(), 0o644); err != nil {
		say("%v", err)
		return 1, false
	}
	names := strings.Fields(expected.String())
	if len(names) == 0 {
		say("%s names no test", filepath.Join(s.path, "expected.txt"))
		return 1, false
	}
	var out bytes.Buffer
	runEnv := append(slices.Clone(env), "AII_REQUIRE_SHELL_WALL=1")
	r := asWorker(runEnv, self, "enter", ids, s.homeID, home, "--", tests, "-test.run", "^("+strings.Join(names, "|")+")$", "-test.count=1", "-test.v=test2json")
	r.Stdout, r.Stderr = &out, &out
	runErr := r.Run()
	rc := 0
	if runErr != nil {
		var ee *exec.ExitError
		if !errors.As(runErr, &ee) {
			say("the wall's run could not be started: %v", runErr)
			return 1, false
		}
		rc = ee.ExitCode()
	}
	if err := s.writeFile("wall.out", out.Bytes(), 0o644); err != nil {
		say("%v", err)
		return 1, false
	}
	os.Stdout.Write(bytes.ReplaceAll(out.Bytes(), []byte{0x16}, nil))
	rec := exec.Command(g, "run", "./test/testselect", "-go", g, "-mode", "reconcile", "-expected", filepath.Join(s.path, "expected.txt"), "-exit", strconv.Itoa(rc))
	rec.Stdin = bytes.NewReader(out.Bytes())
	rec.Stdout, rec.Stderr = os.Stdout, os.Stderr
	if err := rec.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode(), true
		}
		return 1, false
	}
	return 0, true
}

var allowedEnv = []string{"PATH", "HOME", "TMPDIR", "AII_REQUIRE_SHELL_WALL", "PWD", "OLDPWD", "SHLVL", "_"}

func enter(args []string) int {
	sep := slices.Index(args, "--")
	if sep != 3 || len(args) < 5 {
		usage()
	}
	wantIDs, homeID, home, cmd := args[0], args[1], args[2], args[4:]
	ids, err := readIDs()
	if err == nil && seamOn("enter-groups-unreadable") {
		err = errors.New("planted")
	}
	if err != nil {
		say("the worker could not read its groups: %v", err)
		return 97
	}
	if v := seamValue("enter-uid"); v != "" {
		ids.uid, _ = strconv.Atoi(v)
		ids.euid = ids.uid
	}
	if v := seamValue("enter-euid"); v != "" {
		ids.euid, _ = strconv.Atoi(v)
	}
	if extra := seamValue("enter-group"); extra != "" {
		n, _ := strconv.Atoi(extra)
		ids.groups = append(ids.groups, n)
	}
	if err := checkIDs(wantIDs, ids); err != nil {
		say("refused to run as %v", err)
		return 97
	}
	if err := os.Chdir(home); err != nil {
		say("the worker could not enter %s: %v", home, err)
		return 97
	}
	here, err := os.Open(".")
	if err != nil {
		say("the worker could not read the identity of its working folder: %v", err)
		return 97
	}
	st, err := fstat(int(here.Fd()))
	here.Close()
	if err == nil && seamOn("enter-cwd-unreadable") {
		err = errors.New("planted")
	}
	if err != nil {
		say("the worker could not read the identity of its working folder: %v", err)
		return 97
	}
	if seamOn("enter-cwd-other") {
		st.id = "1:1"
	}
	if st.id != homeID {
		say("the worker works in %s, not the home handed over (%s)", st.id, homeID)
		return 97
	}
	if os.Getenv("HOME") != home {
		say("the worker HOME is %s, not %s", os.Getenv("HOME"), home)
		return 97
	}
	var extra []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if !slices.Contains(allowedEnv, name) && !slices.Contains(seamNames(), name) {
			extra = append(extra, name)
		}
	}
	if len(extra) > 0 {
		say("the worker environment holds more than it was given: %s", strings.Join(extra, " "))
		return 97
	}
	bin, err := exec.LookPath(cmd[0])
	if err != nil {
		say("%s cannot be found: %v", cmd[0], err)
		return 97
	}
	if err := syscall.Exec(bin, cmd, os.Environ()); err != nil {
		say("%s cannot be started: %v", cmd[0], err)
		return 97
	}
	return 0
}

func empty(args []string) int {
	if len(args) == 4 && (args[3] == "wall" || args[3] == "unprivileged") {
		sayAs, args = args[3], args[:3]
	}
	if len(args) != 3 {
		usage()
	}
	wantIDs, homeID, home := args[0], args[1], args[2]
	ids, err := readIDs()
	if err != nil {
		say("the worker could not read its groups: %v", err)
		return 97
	}
	if v := seamValue("empty-euid"); v != "" {
		ids.euid, _ = strconv.Atoi(v)
	}
	if err := checkIDs(wantIDs, ids); err != nil {
		say("the worker refused to empty %s as %v", home, err)
		return 97
	}
	fd, err := unix.Open(home, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		say("the worker cannot open %s: %v", home, err)
		return 1
	}
	defer unix.Close(fd)
	st, err := fstat(fd)
	if err != nil || st.id != homeID {
		say("the worker's %s is not the home handed over (%s, %v)", home, st.id, err)
		return 1
	}
	if seamOn("home-left-full") {
		return 0
	}
	root, err := os.OpenRoot(fmt.Sprintf("/proc/self/fd/%d", fd))
	if err != nil {
		say("the worker cannot hold %s: %v", home, err)
		return 1
	}
	defer root.Close()
	rc := 0
	err = writableBelow(root, ".")
	if err == nil && seamOn("empty-chmod-fails") {
		err = errors.New("planted")
	}
	if err != nil {
		say("the worker could not make %s writable: %v", home, err)
		rc = 1
	}
	d, err := root.Open(".")
	if err != nil {
		say("the worker cannot list %s: %v", home, err)
		return 1
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		say("the worker cannot list %s: %v", home, err)
		return 1
	}
	for _, name := range names {
		if err := root.RemoveAll(name); err != nil {
			say("the worker could not remove %s: %v", filepath.Join(home, name), err)
			rc = 1
		}
	}
	if seamOn("empty-fails-after") {
		return 1
	}
	return rc
}

func writableBelow(root *os.Root, name string) error {
	d, err := root.Open(name)
	if err != nil {
		return err
	}
	entries, err := d.ReadDir(-1)
	d.Close()
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		p := filepath.Join(name, e.Name())
		fi, err := root.Lstat(p)
		if err != nil {
			return err
		}
		if err := root.Chmod(p, fi.Mode().Perm()|0o700); err != nil {
			return err
		}
		if err := writableBelow(root, p); err != nil {
			return err
		}
	}
	return nil
}
