//go:build unix

package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	_ "embed"

	"golang.org/x/sys/unix"
)

//go:embed main.go
var source []byte

var handing = []string{"wall", "unprivileged", "suite", "scope", "browser"}

func expected(only string) []string {
	switch {
	case only == "":
		return []string{"unprivileged", "scope", "browser", "wall"}
	case slices.Contains(handing, only):
		return []string{only}
	default:
		return nil
	}
}

const (
	ledgerName = ".ledger"
	logName    = "log"
)

var (
	beforeRmdir func(parent *os.File, base string)

	readFirstName = func(f *os.File) ([]string, error) { return f.Readdirnames(1) }

	readLedgerFile = func(r *os.Root) ([]byte, error) { return r.ReadFile(ledgerName) }

	asRoot  = func() bool { return os.Geteuid() == 0 }
	onLinux = func() bool { return runtime.GOOS == "linux" }
)

type refusal struct{ msg string }

func (r refusal) Error() string { return r.msg }

func refuse(format string, a ...any) error { return refusal{fmt.Sprintf(format, a...)} }

type usageError struct{}

func (usageError) Error() string { return "usage" }

type exitError struct {
	code int
	msg  string
}

func (e exitError) Error() string { return e.msg }

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	out, err := run(os.Args[1], os.Args[2:])
	if err != nil {
		var u usageError
		if errors.As(err, &u) {
			usage()
		}
		fmt.Fprintln(os.Stderr, "gate:", err)
		var e exitError
		if errors.As(err, &e) {
			os.Exit(e.code)
		}
		os.Exit(1)
	}
	if out != "" {
		fmt.Println(out)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: gatetmp self MODE EXE | verify-source FILE | make PARENT ONLY | stage-begin ROOT RUN NAME | stage-end ROOT RUN NAME | remove ROOT DEV:INO RUN | name ROOT KIND | file ROOT KIND | dir ROOT KIND | beside PARENT KIND | drop LOG DEV:INO | record DIR NAME | scope ROOT ONLY RECORD -- CMD...")
	os.Exit(2)
}

func run(cmd string, args []string) (string, error) {
	want := map[string]int{"self": 2, "verify-source": 1, "make": 2, "stage-begin": 3, "stage-end": 3, "remove": 3,
		"name": 2, "file": 2, "dir": 2, "beside": 2, "drop": 2, "record": 2}
	if n, ok := want[cmd]; ok && len(args) != n {
		return "", usageError{}
	}
	switch cmd {
	case "make":
		return makeRoot(args[0], args[1])
	case "stage-begin":
		return "", appendLedger(args[0], args[1], args[2], "begin")
	case "stage-end":
		return "", appendLedger(args[0], args[1], args[2], "end")
	case "remove":
		return "", remove(args[0], args[1], args[2])
	case "name", "file", "dir":
		return fresh(cmd, args[0], args[1])
	case "beside":
		return beside(args[0], args[1])
	case "drop":
		return "", drop(args[0], args[1])
	case "record":
		return record(args[0], args[1])
	case "self":
		return self(args[0], args[1])
	case "verify-source":
		return "", verifySource(args[0])
	case "scope":
		return "", scope(args)
	}
	return "", usageError{}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", refuse("no random name could be made: %v", err)
	}
	return hex.EncodeToString(b), nil
}

var tokenShape = regexp.MustCompile(`^[0-9a-f]{32}$`)

func checkToken(run string) error {
	if !tokenShape.MatchString(run) {
		return refuse("%q is not a run token", run)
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

func fstatat(dir *os.File, name string) (statInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return statInfo{}, err
	}
	return statInfo{fmt.Sprintf("%d:%d", st.Dev, st.Ino), uint32(st.Mode), st.Uid}, nil
}

func parentHolds(p *os.File) error {
	st, err := fstat(int(p.Fd()))
	if err != nil {
		return refuse("the parent %s could not be read: %v", p.Name(), err)
	}
	me := uint32(os.Geteuid())
	switch {
	case st.mode&unix.S_ISVTX != 0 && (st.uid == 0 || st.uid == me):
		return nil
	case st.uid == me && st.mode&0o022 == 0:
		return nil
	}
	return refuse("the parent %s can be written by another account (owner %d, mode %o), so a name in it cannot be held", p.Name(), st.uid, st.mode&0o7777)
}

func mkdirHeld(parent *os.File, prefix string) (*os.File, string, statInfo, error) {
	for i := 0; i < 16; i++ {
		suffix, err := randomHex(3)
		if err != nil {
			return nil, "", statInfo{}, err
		}
		name := prefix + suffix
		if err := unix.Mkdirat(int(parent.Fd()), name, 0o700); err != nil {
			if errors.Is(err, unix.EEXIST) {
				continue
			}
			return nil, "", statInfo{}, refuse("no folder could be made in %s: %v", parent.Name(), err)
		}
		fd, err := unix.Openat(int(parent.Fd()), name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, "", statInfo{}, refuse("the folder %s just made cannot be opened: %v; it is left as it is", name, err)
		}
		f := os.NewFile(uintptr(fd), filepath.Join(parent.Name(), name))
		st, err := fstat(fd)
		if err != nil || st.mode&unix.S_IFMT != unix.S_IFDIR || st.uid != uint32(os.Geteuid()) {
			f.Close()
			return nil, "", statInfo{}, refuse("the folder at %s is not the one just made; it is left as it is", f.Name())
		}

		names, err := readFirstName(f)
		if len(names) > 0 || !errors.Is(err, io.EOF) {
			f.Close()
			return nil, "", statInfo{}, refuse("the folder at %s is not known to be empty (%v), so it is not known to be the one just made; it is left as it is", f.Name(), err)
		}
		return f, name, st, nil
	}
	return nil, "", statInfo{}, refuse("no fresh folder could be made in %s", parent.Name())
}

func openParent(dir string) (*os.File, string, error) {
	phys, err := filepath.EvalSymlinks(dir)
	if err == nil {
		phys, err = filepath.Abs(phys)
	}
	if err != nil {
		return nil, "", refuse("%s cannot be resolved: %v", dir, err)
	}
	fd, err := unix.Open(phys, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", refuse("%s cannot be opened: %v", phys, err)
	}
	p := os.NewFile(uintptr(fd), phys)
	if err := parentHolds(p); err != nil {
		p.Close()
		return nil, "", err
	}
	return p, phys, nil
}

func makeRoot(parent, only string) (string, error) {
	p, phys, err := openParent(parent)
	if err != nil {
		return "", err
	}
	defer p.Close()
	d, name, st, err := mkdirHeld(p, "aiig.")
	if err != nil {
		return "", err
	}
	defer d.Close()
	path := filepath.Join(phys, name)
	if strings.ContainsAny(path, "\n\t") {
		return "", refuse("the temporary root %q holds a newline or a tab", path)
	}
	run, err := randomHex(16)
	if err != nil {
		return "", err
	}
	ledger := "run " + run + "\nexpect" + strings.Join(append([]string{""}, expected(only)...), " ") + "\n"
	fd, err := unix.Openat(int(d.Fd()), ledgerName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return "", refuse("the ledger of %s cannot be made: %v", path, err)
	}
	lf := os.NewFile(uintptr(fd), path+"/"+ledgerName)
	if _, err := lf.WriteString(ledger); err != nil {
		lf.Close()
		return "", refuse("the ledger of %s cannot be written: %v", path, err)
	}
	if err := lf.Close(); err != nil {
		return "", refuse("the ledger of %s cannot be written: %v", path, err)
	}
	if err := unix.Fchmod(int(d.Fd()), 0o755); err != nil {
		return "", refuse("%s cannot be made 0755: %v", path, err)
	}
	return path + "\t" + st.id + "\t" + run, nil
}

type ledger struct {
	expect []string
	ended  map[string]bool
	open   []string
}

func readLedger(root *os.Root, path, run string) (ledger, error) {
	raw, err := readLedgerFile(root)
	if err != nil {
		return ledger{}, refuse("the ledger of %s cannot be read: %v", path, err)
	}
	text := string(raw)
	if !strings.HasSuffix(text, "\n") {
		return ledger{}, refuse("the ledger of %s does not end with a whole line", path)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 2 || lines[0] != "run "+run {
		return ledger{}, refuse("the ledger of %s is not this run's", path)
	}
	head := strings.Fields(lines[1])
	if len(head) == 0 || head[0] != "expect" {
		return ledger{}, refuse("the ledger of %s names no expected stages", path)
	}

	l := ledger{expect: head[1:], ended: map[string]bool{}}
	open := map[string]bool{}
	for _, line := range lines[2:] {
		f := strings.Fields(line)
		switch {
		case len(f) == 2 && f[0] == "begin" && slices.Contains(handing, f[1]):
			if open[f[1]] {
				return ledger{}, refuse("the ledger of %s begins %s twice without its end", path, f[1])
			}
			open[f[1]], l.ended[f[1]] = true, false
		case len(f) == 3 && f[0] == "end" && f[2] == "0" && slices.Contains(handing, f[1]):
			if !open[f[1]] {
				return ledger{}, refuse("the ledger of %s ends %s without its begin", path, f[1])
			}
			open[f[1]], l.ended[f[1]] = false, true
		default:
			return ledger{}, refuse("the ledger of %s holds a line it does not know: %q", path, line)
		}
	}
	for _, name := range handing {
		if open[name] {
			l.open = append(l.open, name)
		}
	}
	return l, nil
}

func appendLedger(path, run, name, what string) error {
	if err := checkToken(run); err != nil {
		return err
	}
	if !slices.Contains(handing, name) {
		return nil
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return refuse("the temporary root %s cannot be opened: %v", path, err)
	}
	defer root.Close()
	if _, err := readLedger(root, path, run); err != nil {
		return err
	}
	f, err := root.OpenFile(ledgerName, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return refuse("the ledger of %s cannot be opened: %v", path, err)
	}
	line := "begin " + name + "\n"
	if what == "end" {
		line = "end " + name + " 0\n"
	}
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		return refuse("the ledger of %s cannot be written: %v", path, err)
	}
	if err := f.Close(); err != nil {
		return refuse("the ledger of %s cannot be written: %v", path, err)
	}
	return nil
}

func remove(path, id, run string) error {
	if err := checkToken(run); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return refuse("kept %s: its parent cannot be opened: %v", path, err)
	}
	defer parent.Close()
	base := filepath.Base(path)
	now, err := fstatat(parent, base)
	if err != nil {
		return refuse("kept %s: its identity could not be read: %v; nothing is removed", path, err)
	}
	if now.mode&unix.S_IFMT != unix.S_IFDIR {
		return refuse("%s is no longer a folder; nothing is removed", path)
	}
	if now.id != id {
		return refuse("kept %s: it is not the folder made for this run (now %s, made %s); nothing is removed", path, now.id, id)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return refuse("kept %s: it cannot be opened: %v; nothing is removed", path, err)
	}
	defer root.Close()
	if err := rootIs(root, path, id); err != nil {
		return err
	}
	l, err := readLedger(root, path, run)
	if err != nil {
		return refuse("kept %s: %v, so it is not removed recursively", path, err)
	}
	for _, name := range l.open {
		return refuse("kept %s: the %s stage did not end in success, so a folder it handed over may be in it, and it is not removed recursively", path, name)
	}
	for _, name := range l.expect {
		if !l.ended[name] {
			return refuse("kept %s: the expected %s stage has no end in this run's ledger, so it is not removed recursively", path, name)
		}
	}
	if err := emptyRoot(root, path); err != nil {
		return err
	}
	return rmdirName(parent, base, path, id)
}

func rootIs(root *os.Root, path, id string) error {
	f, err := root.Open(".")
	if err != nil {
		return refuse("kept %s: it cannot be opened: %v; nothing is removed", path, err)
	}
	st, err := fstat(int(f.Fd()))
	f.Close()
	if err != nil || st.id != id {
		return refuse("kept %s: the folder opened is not the folder made for this run (opened %s, made %s); nothing is removed", path, st.id, id)
	}
	return nil
}

func emptyRoot(root *os.Root, path string) error {
	d, err := root.Open(".")
	if err != nil {
		return refuse("kept %s: it cannot be listed: %v", path, err)
	}
	names, err := d.Readdirnames(-1)
	d.Close()
	if err != nil {
		return refuse("kept %s: it cannot be listed: %v", path, err)
	}
	for _, name := range names {
		if err := root.RemoveAll(name); err != nil {
			return refuse("kept %s: %s could not be removed: %v", path, name, err)
		}
	}
	return nil
}

func rmdirName(parent *os.File, base, path, id string) error {
	if err := parentHolds(parent); err != nil {
		return refuse("kept %s: %v", path, err)
	}
	now, err := fstatat(parent, base)
	if err != nil || now.id != id {
		return refuse("kept %s: at its last removal it is not the folder made for this run (now %s, made %s)", path, now.id, id)
	}
	if beforeRmdir != nil {
		beforeRmdir(parent, base)
	}
	if err := unix.Unlinkat(int(parent.Fd()), base, unix.AT_REMOVEDIR); err != nil {
		return refuse("kept %s: its rmdir failed: %v", path, err)
	}
	return nil
}

var kindShape = regexp.MustCompile(`^[a-z][a-z-]*$`)

func fresh(what, root, kind string) (string, error) {
	if !kindShape.MatchString(kind) {
		return "", refuse("%q is not a kind", kind)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return "", refuse("%s cannot be opened: %v", root, err)
	}
	defer r.Close()
	for i := 0; i < 16; i++ {
		suffix, err := randomHex(4)
		if err != nil {
			return "", err
		}
		name := "aiig-" + kind + "." + suffix
		switch what {
		case "name":
			if _, err := r.Lstat(name); errors.Is(err, fs.ErrNotExist) {
				return filepath.Join(root, name), nil
			} else if err != nil {
				return "", refuse("%s cannot be read: %v", filepath.Join(root, name), err)
			}
			continue
		case "dir":
			err = r.Mkdir(name, 0o700)
		default:
			var f *os.File
			f, err = r.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err == nil {
				err = f.Close()
			}
		}
		if err == nil {
			return filepath.Join(root, name), nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", refuse("%s could not be made: %v", filepath.Join(root, name), err)
		}
	}
	return "", refuse("no fresh %s could be made below %s", kind, root)
}

func beside(parent, kind string) (string, error) {
	if !kindShape.MatchString(kind) {
		return "", refuse("%q is not a kind", kind)
	}
	p, phys, err := openParent(parent)
	if err != nil {
		return "", err
	}
	defer p.Close()
	d, name, st, err := mkdirHeld(p, "aiig-"+kind+".")
	if err != nil {
		return "", err
	}
	defer d.Close()
	fd, err := unix.Openat(int(d.Fd()), logName, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return "", refuse("the log in %s cannot be made: %v", filepath.Join(phys, name), err)
	}
	unix.Close(fd)
	logPath := filepath.Join(phys, name, logName)
	if strings.ContainsAny(logPath, "\n\t") {
		return "", refuse("the log %q holds a newline or a tab", logPath)
	}
	return logPath + "\t" + st.id, nil
}

func drop(logPath, id string) error {
	if filepath.Base(logPath) != logName {
		return refuse("%s is not a log made beside the root", logPath)
	}
	dir := filepath.Dir(logPath)
	parent, err := os.Open(filepath.Dir(dir))
	if err != nil {
		return refuse("kept %s: its parent cannot be opened: %v", dir, err)
	}
	defer parent.Close()
	base := filepath.Base(dir)
	fd, err := unix.Openat(int(parent.Fd()), base, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return refuse("kept %s: it cannot be opened: %v", dir, err)
	}
	d := os.NewFile(uintptr(fd), dir)
	defer d.Close()
	st, err := fstat(fd)
	if err != nil || st.id != id || st.uid != uint32(os.Geteuid()) || st.mode&0o077 != 0 {
		return refuse("kept %s: it is not the folder made for this run (now %s, made %s)", dir, st.id, id)
	}
	if err := unix.Unlinkat(fd, logName, 0); err != nil {
		return refuse("kept %s: its log could not be removed: %v", dir, err)
	}
	return rmdirName(parent, base, dir, id)
}

var recordShape = regexp.MustCompile(`^(\S+) (\S+) ([0-9]+)\n$`)

func record(dir, name string) (string, error) {
	if !kindShape.MatchString(name) {
		return "", refuse("%q is not a stage name", name)
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return "", refuse("%s cannot be opened: %v", dir, err)
	}
	defer r.Close()
	raw, err := r.ReadFile(name)
	m := recordShape.FindStringSubmatch(string(raw))
	if err != nil || m == nil {
		now := time.Now().UTC().Format("2006-01-02T15:04:05Z")
		fmt.Printf("stage=%s start=%s end=%s exit=127 log=%s.log\n", name, now, now, name)
		return "", exitError{1, fmt.Sprintf("the %s stage left no whole record", name)}
	}
	line := fmt.Sprintf("stage=%s start=%s end=%s exit=%s log=%s.log", name, m[1], m[2], m[3], name)
	if m[3] != "0" {
		fmt.Println(line)
		return "", exitError{1, fmt.Sprintf("the %s stage exited %s", name, m[3])}
	}
	return line, nil
}

func self(mode, exe string) (string, error) {
	if mode != "checkout" && mode != "prebuilt" {
		return "", refuse("the mode %q is neither checkout nor prebuilt", mode)
	}
	path, err := os.Executable()
	if err != nil {
		return "", refuse("this program's own path cannot be read: %v", err)
	}
	image := path
	if runtime.GOOS == "linux" {
		image = "/proc/self/exe"
	}
	raw, err := os.ReadFile(image)
	if err != nil {
		return "", refuse("this program's own bytes cannot be read: %v", err)
	}
	return fmt.Sprintf("mode=%s exe=%s sha256=%x source=%x path=%s", mode, pct(exe), sha256.Sum256(raw), sha256.Sum256(source), pct(path)), nil
}

func pct(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '/' || c == '-' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func verifySource(file string) error {
	raw, err := os.ReadFile(file)
	if err != nil {
		return refuse("%s cannot be read: %v", file, err)
	}
	if !bytes.Equal(raw, source) {
		return refuse("this tool was built from a source that is not %s (its own %x, the file's %x)", file, sha256.Sum256(source), sha256.Sum256(raw))
	}
	return nil
}

var unprivilegedClose = regexp.MustCompile(`^unprivileged: PASS [0-9]+ top-level tests / [0-9]+ required entries across [0-9]+ packages, 0 skipped$`)

func completed(raw []byte) bool {
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return false
	}
	text := string(raw[:len(raw)-1])
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		text = text[i+1:]
	}
	return unprivilegedClose.MatchString(text)
}

const recordMax = 1 << 20

func readRecord(r *os.Root, rel string) ([]byte, error) {
	f, err := r.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("it is not a regular file (%v)", fi.Mode().Type())
	}
	if li, err := r.Lstat(rel); err != nil || !li.Mode().IsRegular() || !os.SameFile(li, fi) {
		return nil, fmt.Errorf("its name is a link, or no longer the file opened (%v)", err)
	}
	size := fi.Size()
	if size > recordMax {
		return nil, fmt.Errorf("it is %d bytes, more than the %d a record may be", size, recordMax)
	}
	buf := make([]byte, size+1)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return nil, err
	}
	switch {
	case int64(n) > size:
		return nil, errors.New("it grew while it was read")
	case int64(n) < size:
		return nil, fmt.Errorf("it gave %d of its %d bytes", n, size)
	}
	if after, err := f.Stat(); err != nil || after.Size() != size {
		return nil, fmt.Errorf("its size changed while it was read (%v)", err)
	}
	return buf[:n], nil
}

func scope(args []string) error {
	cmd, err := scopeCommand(args)
	if err != nil {
		return err
	}
	bin := cmd[0]
	if !strings.Contains(bin, "/") {
		found, err := lookPath(bin)
		if err != nil {
			return refuse("%s cannot be found: %v", bin, err)
		}
		bin = found
	}
	if err := syscall.Exec(bin, cmd, os.Environ()); err != nil {
		return refuse("%s cannot be started: %v", cmd[0], err)
	}
	return nil
}

func scopeCommand(args []string) ([]string, error) {
	sep := slices.Index(args, "--")
	if sep != 3 || len(args) < 6 {
		return nil, usageError{}
	}
	root, only, rec, cmd := args[0], args[1], args[2], args[4:]
	if only != "" || !onLinux() || !asRoot() {
		return cmd, nil
	}
	if rec == "" {
		return nil, refuse("this full gate as root has no unprivileged record for its scope")
	}
	rel, err := filepath.Rel(root, rec)
	if err != nil || strings.HasPrefix(rel, "..") || strings.Contains(rel, "/") {
		return nil, refuse("the unprivileged record %s is not this gate's", rec)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, refuse("%s cannot be opened: %v", root, err)
	}
	raw, err := readRecord(r, rel)
	r.Close()
	if err != nil {
		return nil, refuse("the unprivileged record %s cannot be read: %v", rec, err)
	}
	if !completed(raw) {
		return nil, refuse("the unprivileged record %s does not end with the stage's closing line", rec)
	}
	last := len(cmd) - 1
	return append(append(append([]string{}, cmd[:last]...), "--answered", rec, fmt.Sprintf("%x", sha256.Sum256(raw))), cmd[last]), nil
}

func lookPath(name string) (string, error) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fs.ErrNotExist
}
